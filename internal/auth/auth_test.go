package auth

import (
	"strings"
	"testing"
	"time"
)

func TestPasswordHashAndVerify(t *testing.T) {
	if err := CheckPasswordPolicy("short"); err == nil {
		t.Fatal("expected short password to be rejected")
	}
	if err := CheckPasswordPolicy("password"); err == nil {
		t.Fatal("expected common password to be rejected")
	}
	pw := "correct-horse-battery"
	hash, err := HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "pbkdf2-sha256$") || strings.Contains(hash, pw) {
		t.Fatalf("unexpected hash format: %q", hash)
	}
	if !VerifyPassword(hash, pw) {
		t.Fatal("verify failed for the right password")
	}
	if VerifyPassword(hash, "wrong-password") {
		t.Fatal("verify succeeded for a wrong password")
	}
	if VerifyPassword("garbage", pw) {
		t.Fatal("verify succeeded for malformed hash")
	}
}

func TestAPIKeySignature(t *testing.T) {
	id, secret := NewAPIKey()
	if !strings.HasPrefix(id, "cpk_") || !strings.HasPrefix(secret, "cps_") {
		t.Fatalf("unexpected key format: %s %s", id, secret)
	}
	now := time.Unix(1700000000, 0)
	ts := "1700000000"
	if !VerifyAPISignature(secret, ts, SignHMAC(secret, ts), "hmac-sha256", now, APISignSkew) {
		t.Fatal("HMAC signature should verify")
	}
	if !VerifyAPISignature(secret, ts, SignMD5(secret, ts), "md5", now, APISignSkew) {
		t.Fatal("MD5 signature should verify")
	}
	if VerifyAPISignature(secret, ts, SignHMAC(secret, ts), "md5", now, APISignSkew) {
		t.Fatal("HMAC token must not verify as md5")
	}
	if VerifyAPISignature(secret+"x", ts, SignHMAC(secret, ts), "", now, APISignSkew) {
		t.Fatal("wrong secret must not verify")
	}
	stale := "1699990000"
	if VerifyAPISignature(secret, stale, SignHMAC(secret, stale), "", now, APISignSkew) {
		t.Fatal("stale timestamp must not verify")
	}
}

func TestSecretEncryption(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	enc, err := EncryptSecret(key, "super-secret-value")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enc, "super-secret") {
		t.Fatal("ciphertext leaks plaintext")
	}
	got, err := DecryptSecret(key, enc)
	if err != nil || got != "super-secret-value" {
		t.Fatalf("decrypt = %q, %v", got, err)
	}
	key[0] ^= 1
	if _, err := DecryptSecret(key, enc); err == nil {
		t.Fatal("decrypt should fail with a different key")
	}
}

func TestConstantTimeEqual(t *testing.T) {
	if !ConstantTimeEqual("abc", "abc") || ConstantTimeEqual("abc", "abd") || ConstantTimeEqual("abc", "ab") {
		t.Fatal("ConstantTimeEqual misbehaved")
	}
}
