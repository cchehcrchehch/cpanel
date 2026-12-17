package core

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cpanel/internal/auth"
	"cpanel/internal/config"
	"cpanel/internal/httpx"
	"cpanel/internal/store"
)

type User struct {
	Name            string `json:"name"`
	PasswordHash    string `json:"passwordHash"`
	Role            string `json:"role"`
	AccountPrompted bool   `json:"accountPrompted,omitempty"`
	UpdatedAt       int64  `json:"updatedAt"`
}

type PanelSettings struct {
	PanelName         string   `json:"panelName"`
	SessionTimeoutMin int      `json:"sessionTimeoutMin"`
	Entrance          string   `json:"entrance"`
	Language          string   `json:"language"`
	Theme             string   `json:"theme"`
	AllowIPs          []string `json:"allowIPs"`
	OperationLogKeep  int      `json:"operationLogKeep"`
}

type APIKey struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	SecretEnc  string `json:"secretEnc"`
	Enabled    bool   `json:"enabled"`
	CreatedAt  int64  `json:"createdAt"`
	LastUsedAt int64  `json:"lastUsedAt"`
}

type AuditEntry struct {
	Time   string `json:"time"`
	User   string `json:"user"`
	IP     string `json:"ip"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Status int    `json:"status"`
}

type LoginLog struct {
	Time    string `json:"time"`
	Name    string `json:"name"`
	IP      string `json:"ip"`
	Success bool   `json:"success"`
	Reason  string `json:"reason,omitempty"`
}

type authContext struct {
	User     string
	Role     string
	IsAPIKey bool
	Session  string
	CSRF     string
}

const (
	usersKey    = "core.users"
	settingsKey = "core.settings"
	apiKeysKey  = "core.api_keys"
	masterKey   = "core.master_key"
	auditKey    = "core.audit"
	loginKey    = "core.login_logs"
)

type Core struct {
	cfg      *config.Config
	store    *store.Store
	sessions *SessionManager
	tracker  *IPTracker

	mu             sync.RWMutex
	users          []User
	settings       PanelSettings
	apiKeys        []APIKey
	master         []byte
	initialPass    string
	audits         []AuditEntry
	loginLogs      []LoginLog
	agentTransport *http.Transport
	proxy          *httputil.ReverseProxy

	nodeID       string
	clusterMu    sync.Mutex
	cluster      clusterState
	clusterCode  clusterCode
	clusterLast  map[string]ClusterHost
	clusterCache clusterCache
	clusterTrack *IPTracker

	aiMu     sync.Mutex
	aiRunMu  sync.Mutex
	ai       aiState
	aiRateMu sync.Mutex
	aiRate   map[string]aiRateWindow
}

func defaultSettings() PanelSettings {
	return PanelSettings{
		PanelName:         "cPanel",
		SessionTimeoutMin: 120,
		Language:          "zh-CN",
		Theme:             "light",
		OperationLogKeep:  1000,
	}
}

func New(cfg *config.Config, st *store.Store) (*Core, error) {
	c := &Core{
		cfg:          cfg,
		store:        st,
		sessions:     NewSessionManager(2 * time.Hour),
		tracker:      NewIPTracker(),
		settings:     defaultSettings(),
		clusterTrack: NewIPTracker(),
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	c.sessions.SetTTL(time.Duration(c.settings.SessionTimeoutMin) * time.Minute)
	c.setupProxy()
	return c, nil
}

func (c *Core) load() error {
	if err := c.store.Get(settingsKey, &c.settings); err == nil {
		c.settings = mergeSettings(defaultSettings(), c.settings)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_ = c.store.Get(usersKey, &c.users)
	_ = c.store.Get(apiKeysKey, &c.apiKeys)
	_ = c.store.Get(auditKey, &c.audits)
	_ = c.store.Get(loginKey, &c.loginLogs)

	var masterHex string
	if err := c.store.Get(masterKey, &masterHex); err != nil || len(masterHex) < 64 {
		masterHex = auth.RandomToken(32)
		if err := c.store.Set(masterKey, masterHex); err != nil {
			return err
		}
	}
	key, err := decodeHex(masterHex)
	if err != nil || len(key) != 32 {
		return errors.New("invalid panel master key")
	}
	c.master = key

	if err := c.store.Get(clusterNodeIDKey, &c.nodeID); err != nil || c.nodeID == "" {
		c.nodeID = auth.RandomToken(8)
		if err := c.store.Set(clusterNodeIDKey, c.nodeID); err != nil {
			return err
		}
	}
	if err := c.loadClusterState(); err != nil {
		return err
	}
	if err := c.store.Get(aiStateKey, &c.ai); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	c.normalizeAIStateLocked()

	if len(c.users) == 0 {
		const defaultPassword = "password"
		password := os.Getenv("CPANEL_PASSWORD")
		generated := false
		if password == "" {
			password = os.Getenv("CPANEL_DEFAULT_PASSWORD")
			if password == "" {
				password = defaultPassword
			}
			generated = true
		}
		if password != defaultPassword {
			if err := auth.CheckPasswordPolicy(password); err != nil {
				password = auth.RandomPassword()
				generated = true
			}
		}
		hash, err := auth.HashPassword(password)
		if err != nil {
			return err
		}
		c.users = []User{{Name: "admin", PasswordHash: hash, Role: "ADMIN", UpdatedAt: time.Now().Unix()}}
		if err := c.store.Set(usersKey, c.users); err != nil {
			return err
		}
		if generated {
			c.initialPass = password
			_ = os.WriteFile(c.initialPasswordPath(), []byte("admin "+password+"\n"), 0600)
		}
	}
	return nil
}

func mergeSettings(def, cur PanelSettings) PanelSettings {
	if cur.PanelName == "" {
		cur.PanelName = def.PanelName
	}
	if cur.SessionTimeoutMin <= 0 {
		cur.SessionTimeoutMin = def.SessionTimeoutMin
	}
	if cur.Language == "" {
		cur.Language = def.Language
	}
	if cur.Theme == "" {
		cur.Theme = def.Theme
	}
	if cur.OperationLogKeep <= 0 {
		cur.OperationLogKeep = def.OperationLogKeep
	}
	return cur
}

func decodeHex(s string) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, errors.New("odd hex length")
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		var b byte
		for j := 0; j < 2; j++ {
			ch := s[i*2+j]
			var v byte
			switch {
			case ch >= '0' && ch <= '9':
				v = ch - '0'
			case ch >= 'a' && ch <= 'f':
				v = ch - 'a' + 10
			case ch >= 'A' && ch <= 'F':
				v = ch - 'A' + 10
			default:
				return nil, errors.New("invalid hex")
			}
			b = b<<4 | v
		}
		out[i] = b
	}
	return out, nil
}

func (c *Core) initialPasswordPath() string {
	return filepath.Join(c.cfg.DataDir, "initial-password.txt")
}

// InitialPassword returns the generated first-run password while it has not
// been changed yet.
func (c *Core) InitialPassword() string {
	if c.initialPass != "" {
		return c.initialPass
	}
	b, err := os.ReadFile(c.initialPasswordPath())
	if err != nil {
		return ""
	}
	parts := strings.SplitN(strings.TrimSpace(string(b)), " ", 2)
	if len(parts) == 2 {
		return parts[1]
	}
	return ""
}

func (c *Core) AdminName() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, u := range c.users {
		if u.Role == "ADMIN" {
			return u.Name
		}
	}
	return "admin"
}

func (c *Core) ResetPassword(name, password string) error {
	return c.resetPassword(name, password, false)
}

// ResetPasswordForce resets the password without enforcing the password policy.
func (c *Core) ResetPasswordForce(name, password string) error {
	return c.resetPassword(name, password, true)
}

func (c *Core) resetPassword(name, password string, force bool) error {
	if !force {
		if err := auth.CheckPasswordPolicy(password); err != nil {
			return err
		}
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	found := false
	for i := range c.users {
		if c.users[i].Name == name {
			c.users[i].PasswordHash = hash
			c.users[i].UpdatedAt = time.Now().Unix()
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("user %q not found", name)
	}
	if err := c.store.Set(usersKey, c.users); err != nil {
		return err
	}
	c.sessions.DeleteByUser(name)
	_ = os.Remove(c.initialPasswordPath())
	c.initialPass = ""
	return nil
}

func (c *Core) setupProxy() {
	c.agentTransport = &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			d := &net.Dialer{Timeout: 5 * time.Second}
			return d.DialContext(ctx, "unix", c.cfg.SocketPath)
		},
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     30 * time.Second,
	}
	c.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = "agent"
			pr.Out.Host = "agent"
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del(auth.HeaderToken)
			pr.Out.Header.Del(auth.HeaderTimestamp)
			pr.Out.Header.Del(auth.HeaderKeyID)
		},
		Transport: c.agentTransport,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("agent proxy error %s %s: %v", r.Method, r.URL.Path, err)
			httpx.WriteJSON(w, http.StatusOK, httpx.Envelope{Code: http.StatusBadGateway, Message: "agent unreachable: " + err.Error()})
		},
	}
}

func (c *Core) ipAllowed(ipStr string) bool {
	c.mu.RLock()
	allow := append([]string(nil), c.settings.AllowIPs...)
	c.mu.RUnlock()
	if len(allow) == 0 {
		return true
	}
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	for _, rule := range allow {
		rule = strings.TrimSpace(rule)
		if rule == "" {
			continue
		}
		if strings.Contains(rule, "/") {
			if _, cidr, err := net.ParseCIDR(rule); err == nil && cidr.Contains(ip) {
				return true
			}
		} else if p := net.ParseIP(rule); p != nil && p.Equal(ip) {
			return true
		}
	}
	return false
}

func (c *Core) entrance() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.settings.Entrance
}

func (c *Core) InitialEntrance() string { return c.entrance() }

func (c *Core) verifyEntrance(r *http.Request) bool {
	entrance := c.entrance()
	if entrance == "" {
		return true
	}
	if raw := r.Header.Get("EntranceCode"); raw != "" {
		if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil && string(decoded) == entrance {
			return true
		}
		if raw == entrance {
			return true
		}
	}
	if cookie, err := r.Cookie("cp_entrance"); err == nil && cookie.Value == entrance {
		return true
	}
	return false
}

func (c *Core) authenticate(r *http.Request) (*authContext, int, string) {
	if !c.ipAllowed(httpx.ClientIP(r)) {
		return nil, http.StatusForbidden, "your IP address is not allowed"
	}
	if r.Header.Get(auth.HeaderToken) != "" {
		ctx, code, msg := c.authenticateAPIKey(r)
		return ctx, code, msg
	}
	cookie, err := r.Cookie("cpanel_session")
	if err != nil || cookie.Value == "" {
		return nil, http.StatusUnauthorized, "not logged in"
	}
	sess, ok := c.sessions.Get(cookie.Value)
	if !ok {
		return nil, http.StatusUnauthorized, "not logged in"
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions && r.Method != http.MethodTrace {
		if !auth.ConstantTimeEqual(r.Header.Get("X-CSRF-Token"), sess.CSRF) {
			return nil, http.StatusForbidden, "CSRF token invalid"
		}
	}
	return &authContext{User: sess.UserName, Role: sess.Role, Session: sess.ID, CSRF: sess.CSRF}, 0, ""
}

func (c *Core) authenticateAPIKey(r *http.Request) (*authContext, int, string) {
	token := r.Header.Get(auth.HeaderToken)
	timestamp := r.Header.Get(auth.HeaderTimestamp)
	keyID := r.Header.Get(auth.HeaderKeyID)
	sigVer := r.Header.Get(auth.HeaderSigVer)
	c.mu.RLock()
	keys := append([]APIKey(nil), c.apiKeys...)
	c.mu.RUnlock()
	for _, k := range keys {
		if !k.Enabled {
			continue
		}
		if keyID != "" && k.ID != keyID {
			continue
		}
		secret, err := auth.DecryptSecret(c.master, k.SecretEnc)
		if err != nil {
			continue
		}
		if auth.VerifyAPISignature(secret, timestamp, token, sigVer, time.Now(), auth.APISignSkew) {
			c.mu.Lock()
			for i := range c.apiKeys {
				if c.apiKeys[i].ID == k.ID {
					c.apiKeys[i].LastUsedAt = time.Now().Unix()
				}
			}
			_ = c.store.Set(apiKeysKey, c.apiKeys)
			c.mu.Unlock()
			return &authContext{User: "apikey:" + k.Name, Role: "ADMIN", IsAPIKey: true}, 0, ""
		}
	}
	return nil, http.StatusUnauthorized, "invalid API key signature or headers"
}

type recorderWriter struct {
	http.ResponseWriter
	status   int
	hijacked bool
}

func (w *recorderWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *recorderWriter) Write(b []byte) (int, error) { return w.ResponseWriter.Write(b) }

func (w *recorderWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *recorderWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	w.hijacked = true
	return h.Hijack()
}

func (c *Core) recordAudit(r *http.Request, actx *authContext, status int) {
	if strings.HasPrefix(r.URL.Path, "/api/v2/core/logs") && r.Method == http.MethodGet {
		return
	}
	entry := AuditEntry{
		Time:   time.Now().Format("2006-01-02 15:04:05"),
		User:   actx.User,
		IP:     httpx.ClientIP(r),
		Method: r.Method,
		Path:   r.URL.Path,
		Status: status,
	}
	c.mu.Lock()
	c.audits = append(c.audits, entry)
	if keep := c.settings.OperationLogKeep; keep > 0 && len(c.audits) > keep {
		c.audits = c.audits[len(c.audits)-keep:]
	}
	_ = c.store.Set(auditKey, c.audits)
	c.mu.Unlock()
}

func (c *Core) addLoginLog(name, ip string, success bool, reason string) {
	entry := LoginLog{Time: time.Now().Format("2006-01-02 15:04:05"), Name: name, IP: ip, Success: success, Reason: reason}
	c.mu.Lock()
	c.loginLogs = append(c.loginLogs, entry)
	if len(c.loginLogs) > 500 {
		c.loginLogs = c.loginLogs[len(c.loginLogs)-500:]
	}
	_ = c.store.Set(loginKey, c.loginLogs)
	c.mu.Unlock()
}

func (c *Core) findUser(name string) (User, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, u := range c.users {
		if u.Name == name {
			return u, true
		}
	}
	return User{}, false
}

func (c *Core) agentCall(method, path string, body any) (json.RawMessage, error) {
	var reader *strings.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = strings.NewReader(string(b))
	} else {
		reader = strings.NewReader("")
	}
	req, err := http.NewRequest(method, "http://agent"+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Transport: c.agentTransport, Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, err
	}
	if env.Code != http.StatusOK {
		return nil, errors.New(env.Message)
	}
	return env.Data, nil
}
