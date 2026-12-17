package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

const (
	HeaderToken     = "CPanel-Token"
	HeaderTimestamp = "CPanel-Timestamp"
	HeaderKeyID     = "CPanel-Key-ID"
	HeaderSigVer    = "CPanel-Signature-Version"
	APISignSkew     = 300 * time.Second
)

// NewAPIKey returns (keyID, secret). The secret is only shown once at creation.
func NewAPIKey() (string, string) {
	return "cpk_" + RandomToken(8), "cps_" + RandomToken(24)
}

func encryptGCM(key, plaintext []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := gcm.Seal(nonce, nonce, plaintext, nil)
	return base64.RawStdEncoding.EncodeToString(out), nil
}

func decryptGCM(key []byte, encoded string) ([]byte, error) {
	raw, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ct, nil)
}

func EncryptSecret(masterKey []byte, secret string) (string, error) {
	return encryptGCM(masterKey, []byte(secret))
}

func DecryptSecret(masterKey []byte, encoded string) (string, error) {
	b, err := decryptGCM(masterKey, encoded)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func SignHMAC(secret, timestamp string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("cpanel:" + timestamp))
	return hex.EncodeToString(mac.Sum(nil))
}

func SignMD5(secret, timestamp string) string {
	sum := md5.Sum([]byte("cpanel" + secret + timestamp))
	return hex.EncodeToString(sum[:])
}

// VerifyAPISignature validates a signed request against the stored API key.
// version may be empty (either algorithm accepted), "hmac-sha256", "v1" or "md5".
func VerifyAPISignature(secret, timestamp, token, version string, now time.Time, skew time.Duration) bool {
	if secret == "" || token == "" || timestamp == "" {
		return false
	}
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}
	diff := now.Unix() - ts
	if diff < 0 {
		diff = -diff
	}
	if skew <= 0 {
		skew = APISignSkew
	}
	if time.Duration(diff)*time.Second > skew {
		return false
	}
	version = strings.ToLower(strings.TrimSpace(version))
	switch version {
	case "", "hmac-sha256", "v1":
		if subtle.ConstantTimeCompare([]byte(token), []byte(SignHMAC(secret, timestamp))) == 1 {
			return true
		}
		if version != "" && version != "hmac-sha256" && version != "v1" {
			return false
		}
	}
	if version == "" || version == "md5" {
		return subtle.ConstantTimeCompare([]byte(token), []byte(SignMD5(secret, timestamp))) == 1
	}
	return false
}
