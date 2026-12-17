package core

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"qdpanel/internal/auth"
	"qdpanel/internal/config"
	"qdpanel/internal/store"
)

type apiResponse struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func newTestCore(t *testing.T) (*Core, string) {
	t.Helper()
	cfg := &config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0", FileRoots: "/"}
	cfg.SocketPath = filepath.Join(cfg.DataDir, "agent.sock")
	st, err := store.Open(filepath.Join(cfg.DataDir, "core.json"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	pw := c.InitialPassword()
	if pw == "" {
		t.Fatal("expected generated initial password")
	}
	return c, pw
}

func doJSON(t *testing.T, client *http.Client, method, url string, body any, headers map[string]string) (int, apiResponse) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out apiResponse
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestCoreAuthFlow(t *testing.T) {
	c, password := newTestCore(t)
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	status, res := doJSON(t, client, "GET", srv.URL+"/api/v2/core/auth/settings", nil, nil)
	if status != 200 || res.Code != 200 {
		t.Fatalf("auth settings: %d %+v", status, res)
	}

	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/auth/login", map[string]string{"name": "admin", "password": "wrong-password"}, nil)
	if status != 401 {
		t.Fatalf("wrong password status = %d (%+v)", status, res)
	}

	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/auth/login", map[string]string{"name": "admin", "password": password}, nil)
	if status != 200 || res.Code != 200 {
		t.Fatalf("login failed: %d %+v", status, res)
	}
	var loginData struct {
		User      map[string]string `json:"user"`
		CSRFToken string            `json:"csrfToken"`
	}
	if err := json.Unmarshal(res.Data, &loginData); err != nil {
		t.Fatal(err)
	}
	if loginData.User["name"] != "admin" || len(loginData.CSRFToken) < 16 {
		t.Fatalf("login data = %+v", loginData)
	}

	// current works with the session cookie
	status, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/auth/current", nil, nil)
	if status != 200 || res.Code != 200 {
		t.Fatalf("current: %d %+v", status, res)
	}

	// mutating request without CSRF header is refused
	status, _ = doJSON(t, client, "POST", srv.URL+"/api/v2/core/settings", map[string]any{
		"panelName": "MyPanel", "sessionTimeoutMin": 60, "operationLogKeep": 500,
	}, nil)
	if status != 403 {
		t.Fatalf("missing CSRF status = %d, want 403", status)
	}

	// with CSRF header it succeeds
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/settings", map[string]any{
		"panelName": "MyPanel", "sessionTimeoutMin": 60, "operationLogKeep": 500,
	}, map[string]string{"X-CSRF-Token": loginData.CSRFToken})
	if status != 200 || res.Code != 200 {
		t.Fatalf("update settings: %d %+v", status, res)
	}
	if c.settings.PanelName != "MyPanel" {
		t.Fatalf("panel name = %q", c.settings.PanelName)
	}

	// API key creation and signature authentication without a session
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/api-keys/create", map[string]string{"name": "ci"}, map[string]string{"X-CSRF-Token": loginData.CSRFToken})
	if status != 200 || res.Code != 200 {
		t.Fatalf("create key: %d %+v", status, res)
	}
	var keyData struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(res.Data, &keyData); err != nil {
		t.Fatal(err)
	}
	anon := &http.Client{}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	status, res = doJSON(t, anon, "GET", srv.URL+"/api/v2/core/auth/current", nil, map[string]string{
		auth.HeaderToken:     auth.SignHMAC(keyData.Secret, ts),
		auth.HeaderTimestamp: ts,
		auth.HeaderKeyID:     keyData.ID,
	})
	if status != 200 || res.Code != 200 {
		t.Fatalf("api key auth: %d %+v", status, res)
	}
	var current map[string]any
	_ = json.Unmarshal(res.Data, &current)
	if current["apiKey"] != true {
		t.Fatalf("expected apiKey=true, got %v", current)
	}

	// MCP gateway exposes the panel tools only (no game-server tools).
	mcpTS := strconv.FormatInt(time.Now().Unix(), 10)
	mcpBody, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	mcpReq, _ := http.NewRequest("POST", srv.URL+"/mcp", bytes.NewReader(mcpBody))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpReq.Header.Set(auth.HeaderToken, auth.SignHMAC(keyData.Secret, mcpTS))
	mcpReq.Header.Set(auth.HeaderTimestamp, mcpTS)
	mcpReq.Header.Set(auth.HeaderKeyID, keyData.ID)
	mcpResp, err := anon.Do(mcpReq)
	if err != nil {
		t.Fatal(err)
	}
	var mcpOut struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	_ = json.NewDecoder(mcpResp.Body).Decode(&mcpOut)
	mcpResp.Body.Close()
	if len(mcpOut.Result.Tools) != 9 {
		t.Fatalf("mcp tools = %d, want 9", len(mcpOut.Result.Tools))
	}
	for _, tool := range mcpOut.Result.Tools {
		if strings.Contains(tool.Name, "minecraft") {
			t.Fatalf("unexpected game-server tool %q", tool.Name)
		}
	}

	// bad signature rejected
	status, _ = doJSON(t, anon, "GET", srv.URL+"/api/v2/core/auth/current", nil, map[string]string{
		auth.HeaderToken:     "deadbeef",
		auth.HeaderTimestamp: ts,
		auth.HeaderKeyID:     keyData.ID,
	})
	if status != 401 {
		t.Fatalf("bad signature status = %d", status)
	}

	// operation log recorded the mutating calls
	status, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/logs/operations", nil, nil)
	if status != 200 || res.Code != 200 {
		t.Fatalf("operation logs: %d %+v", status, res)
	}
}

func TestCoreEntranceAndLockout(t *testing.T) {
	c, password := newTestCore(t)
	c.mu.Lock()
	c.settings.Entrance = "secret-door"
	c.mu.Unlock()
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()
	client := &http.Client{}

	// root is hidden while an entrance is configured
	resp, err := client.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("root status = %d, want 404", resp.StatusCode)
	}
	resp, err = client.Get(srv.URL + "/secret-door")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("entrance page status = %d, want 200", resp.StatusCode)
	}

	// login without entrance code is refused
	status, _ := doJSON(t, client, "POST", srv.URL+"/api/v2/core/auth/login", map[string]string{"name": "admin", "password": password}, nil)
	if status != 403 {
		t.Fatalf("missing entrance status = %d, want 403", status)
	}
	headers := map[string]string{"EntranceCode": base64.StdEncoding.EncodeToString([]byte("secret-door"))}
	status, res := doJSON(t, client, "POST", srv.URL+"/api/v2/core/auth/login", map[string]string{"name": "admin", "password": password}, headers)
	if status != 200 || res.Code != 200 {
		t.Fatalf("login with entrance: %d %+v", status, res)
	}

	// 5 wrong passwords lock the IP
	for i := 0; i < 5; i++ {
		doJSON(t, client, "POST", srv.URL+"/api/v2/core/auth/login", map[string]string{"name": "admin", "password": "bad"}, headers)
	}
	status, _ = doJSON(t, client, "POST", srv.URL+"/api/v2/core/auth/login", map[string]string{"name": "admin", "password": password}, headers)
	if status != 429 {
		t.Fatalf("locked status = %d, want 429", status)
	}
}

func TestIPTracker(t *testing.T) {
	tr := NewIPTracker()
	for i := 0; i < ipFreeFailures; i++ {
		if tr.Locked("1.2.3.4") {
			t.Fatalf("locked too early at %d", i)
		}
		tr.RecordFailure("1.2.3.4")
	}
	if !tr.Locked("1.2.3.4") {
		t.Fatal("should be locked after failures")
	}
	if tr.Locked("5.6.7.8") {
		t.Fatal("other IP should not be locked")
	}
	tr.Reset("1.2.3.4")
	if tr.Locked("1.2.3.4") {
		t.Fatal("reset should clear lock")
	}
}
