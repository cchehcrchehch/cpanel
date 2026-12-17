package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"qdpanel/internal/auth"
	"qdpanel/internal/config"
	"qdpanel/internal/httpx"
	"qdpanel/internal/store"
)

func newAITestCore(t *testing.T) (*Core, string, *atomic.Bool, *atomic.Int32) {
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
	var killCalled atomic.Bool
	var serviceCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v2/hosts/monitor", func(w http.ResponseWriter, r *http.Request) {
		httpx.OK(w, map[string]any{"hostname": "fake-ai-node", "os": "TestOS", "kernel": "6.1", "arch": "arm64", "cpuCores": 4, "cpuPercent": 10.5, "uptimeSec": 100})
	})
	mux.HandleFunc("GET /api/v2/processes", func(w http.ResponseWriter, r *http.Request) {
		httpx.OK(w, map[string]any{"items": []map[string]any{{"pid": 999, "name": "fake-proc", "user": "root", "state": "S", "rssKb": 1024, "cpuTimeSec": 1.5, "command": "fake --run"}}, "total": 1})
	})
	mux.HandleFunc("POST /api/v2/processes/kill", func(w http.ResponseWriter, r *http.Request) {
		killCalled.Store(true)
		httpx.OK(w, map[string]any{"pid": 999})
	})
	mux.HandleFunc("GET /api/v2/services", func(w http.ResponseWriter, r *http.Request) {
		httpx.OK(w, map[string]any{"items": []map[string]any{{"name": "nginx.service", "active": "active", "description": "Nginx"}}, "available": true})
	})
	mux.HandleFunc("POST /api/v2/services/action", func(w http.ResponseWriter, r *http.Request) {
		serviceCalls.Add(1)
		httpx.OK(w, map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /api/v2/firewall/ports", func(w http.ResponseWriter, r *http.Request) {
		httpx.OK(w, map[string]any{"items": []map[string]any{{"port": 19999, "protocol": "tcp", "address": "0100007F"}}, "backend": "iptables"})
	})
	mux.HandleFunc("GET /api/v2/files/list", func(w http.ResponseWriter, r *http.Request) {
		httpx.OK(w, map[string]any{"path": r.URL.Query().Get("path"), "parent": "/", "entries": []map[string]any{{"name": "a.txt", "path": "/a.txt", "size": 10, "isDir": false}}})
	})
	ln, err := net.Listen("unix", cfg.SocketPath)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return c, c.InitialPassword(), &killCalled, &serviceCalls
}

func newFakeAIProvider(t *testing.T) *httptest.Server {
	t.Helper()
	var callSeq atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-secret-key-123" {
			http.Error(w, `{"error":"bad key"}`, http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "fake-model"}, {"id": "fake-model-2"}}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content any    `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			lastRole := ""
			lastText := ""
			if len(req.Messages) > 0 {
				m := req.Messages[len(req.Messages)-1]
				lastRole = m.Role
				if s, ok := m.Content.(string); ok {
					lastText = s
				}
			}
			if lastRole == "tool" {
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "工具结果已收到"}}}})
				return
			}
			switch {
			case strings.Contains(lastText, "kill"):
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{
					"role": "assistant", "content": "",
					"tool_calls": []map[string]any{{"id": fmt.Sprintf("call-kill-%d", callSeq.Add(1)), "type": "function", "function": map[string]any{"name": "process_kill", "arguments": `{"pid":999,"signal":"TERM"}`}}},
				}}}})
			case strings.Contains(lastText, "tools"):
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{
					"role": "assistant", "content": "",
					"tool_calls": []map[string]any{{"id": "call-proc", "type": "function", "function": map[string]any{"name": "process_list", "arguments": "{}"}}},
				}}}})
			case strings.Contains(lastText, "leak"):
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "key=test-secret-key-123"}}}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "你好，我是测试模型"}}}})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func decodeAIProvider(t *testing.T, res apiResponse) aiProviderView {
	t.Helper()
	var out struct {
		Provider aiProviderView `json:"provider"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("decode provider: %v (%s)", err, res.Data)
	}
	return out.Provider
}

func TestAIProviderLifecycleChatToolsGateway(t *testing.T) {
	c, password, killCalled, serviceCalls := newAITestCore(t)
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()
	client, csrf := loginTestSession(t, srv.URL, password)
	csrfHeader := map[string]string{"X-CSRF-Token": csrf}
	providerSrv := newFakeAIProvider(t)

	// Invalid public HTTP provider must be rejected.
	status, res := doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/create", map[string]any{
		"name": "bad", "type": "openai_compatible", "baseUrl": "http://example.com", "apiKey": "x",
	}, csrfHeader)
	if res.Code != 400 {
		t.Fatalf("public http provider accepted: %d %+v", status, res)
	}

	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/create", map[string]any{
		"name": "FakeAI", "type": "openai_compatible", "baseUrl": providerSrv.URL, "apiKey": "test-secret-key-123", "local": true,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("create provider: %d %+v", status, res)
	}
	if strings.Contains(string(res.Data), "test-secret-key-123") {
		t.Fatalf("provider create leaked api key: %s", res.Data)
	}
	p := decodeAIProvider(t, res)
	if !p.APIKeySet || p.APIKeyHint != "••••-123" || p.Type != "openai_compatible" || p.APIMode != "chat_completions" {
		t.Fatalf("provider view = %+v", p)
	}
	c.aiMu.Lock()
	rawEnc := c.ai.Providers[0].APIKeyEnc
	c.aiMu.Unlock()
	if rawEnc == "" || strings.Contains(rawEnc, "test-secret-key-123") {
		t.Fatalf("api key not encrypted at rest: %q", rawEnc)
	}

	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/test", map[string]any{"id": p.ID}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("test provider: %d %+v", status, res)
	}
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/sync", map[string]any{"id": p.ID}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("sync provider: %d %+v", status, res)
	}
	status, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/ai/models", nil, nil)
	var modelsResp struct {
		Items []struct {
			ProviderID string `json:"providerId"`
			ID         string `json:"id"`
			Key        string `json:"key"`
			Enabled    bool   `json:"enabled"`
		} `json:"items"`
	}
	_ = json.Unmarshal(res.Data, &modelsResp)
	if status != 200 || len(modelsResp.Items) != 2 {
		t.Fatalf("models list = %+v", modelsResp)
	}

	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/models/update", map[string]any{
		"providerId": p.ID, "modelId": "fake-model", "default": true,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("set default model: %d %+v", status, res)
	}
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/settings", map[string]any{
		"defaultModel": p.ID + "/fake-model", "approvalMode": "manual", "systemPrompt": "测试系统提示", "maxSteps": 6,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("update settings: %d %+v", status, res)
	}

	// Basic chat.
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/chat", map[string]any{"message": "你好"}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("chat: %d %+v", status, res)
	}
	var chatOut struct {
		Session aiSession `json:"session"`
	}
	_ = json.Unmarshal(res.Data, &chatOut)
	sessID := chatOut.Session.ID
	if sessID == "" || chatOut.Session.Title != "你好" || len(chatOut.Session.Messages) != 2 || chatOut.Session.Messages[1].Content != "你好，我是测试模型" {
		t.Fatalf("basic chat session = %+v", chatOut.Session)
	}

	// API key redaction.
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/chat", map[string]any{"sessionId": sessID, "message": "leak please"}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("leak chat: %d %+v", status, res)
	}
	_ = json.Unmarshal(res.Data, &chatOut)
	last := chatOut.Session.Messages[len(chatOut.Session.Messages)-1]
	if strings.Contains(last.Content, "test-secret-key-123") || !strings.Contains(last.Content, "[REDACTED]") {
		t.Fatalf("api key not redacted: %q", last.Content)
	}

	// Read-only tool call executes automatically and loops back to the model.
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/chat", map[string]any{"sessionId": sessID, "message": "use tools"}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("tool chat: %d %+v", status, res)
	}
	_ = json.Unmarshal(res.Data, &chatOut)
	msgs := chatOut.Session.Messages
	foundTool := false
	for _, m := range msgs {
		if m.Role == "tool" && m.Name == "process_list" && strings.Contains(m.Content, "fake-proc") {
			foundTool = true
		}
	}
	if !foundTool || msgs[len(msgs)-1].Content != "工具结果已收到" {
		t.Fatalf("read tool flow failed: %+v", msgs)
	}

	// Write tool requires approval.
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/chat", map[string]any{"sessionId": sessID, "message": "please kill"}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("approval chat: %d %+v", status, res)
	}
	_ = json.Unmarshal(res.Data, &chatOut)
	if killCalled.Load() {
		t.Fatal("write tool executed without approval")
	}
	var pending *aiApproval
	for i := range chatOut.Session.Approvals {
		if chatOut.Session.Approvals[i].Status == "pending" {
			pending = &chatOut.Session.Approvals[i]
		}
	}
	if pending == nil || pending.Name != "process_kill" {
		t.Fatalf("pending approval missing: %+v", chatOut.Session.Approvals)
	}
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/approvals/action", map[string]any{
		"sessionId": sessID, "callId": pending.CallID, "approve": true,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("approve: %d %+v", status, res)
	}
	_ = json.Unmarshal(res.Data, &chatOut)
	if !killCalled.Load() {
		t.Fatal("approved write tool not executed")
	}
	if chatOut.Session.Messages[len(chatOut.Session.Messages)-1].Content != "工具结果已收到" {
		t.Fatalf("post-approval loop missing: %+v", chatOut.Session.Messages[len(chatOut.Session.Messages)-1])
	}
	for _, a := range chatOut.Session.Approvals {
		if a.CallID == pending.CallID && a.Status != "approved" {
			t.Fatalf("approval status = %s", a.Status)
		}
	}

	// Reject path.
	killCalled.Store(false)
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/chat", map[string]any{"sessionId": sessID, "message": "kill again"}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("second approval chat: %d %+v", status, res)
	}
	_ = json.Unmarshal(res.Data, &chatOut)
	pending = nil
	for i := range chatOut.Session.Approvals {
		if chatOut.Session.Approvals[i].Status == "pending" {
			pending = &chatOut.Session.Approvals[i]
		}
	}
	if pending == nil {
		t.Fatalf("second pending approval missing")
	}
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/approvals/action", map[string]any{
		"sessionId": sessID, "callId": pending.CallID, "approve": false,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("reject: %d %+v", status, res)
	}
	if killCalled.Load() {
		t.Fatal("rejected write tool was executed")
	}

	// Session listing/search/archive/delete.
	status, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/ai/sessions", nil, nil)
	if status != 200 || !strings.Contains(string(res.Data), sessID) {
		t.Fatalf("sessions list: %d %s", status, res.Data)
	}
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/sessions/update", map[string]any{"id": sessID, "status": "archived", "pinned": true}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("archive session: %d %+v", status, res)
	}
	status, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/ai/sessions", nil, nil)
	if strings.Contains(string(res.Data), sessID) {
		t.Fatalf("archived session still in active list")
	}

	// Gateway with API key signature.
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/api-keys/create", map[string]any{"name": "gw"}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("create api key: %d %+v", status, res)
	}
	var keyOut struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(res.Data, &keyOut)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sigHeaders := map[string]string{
		auth.HeaderKeyID:     keyOut.ID,
		auth.HeaderTimestamp: ts,
		auth.HeaderToken:     auth.SignHMAC(keyOut.Secret, ts),
	}
	anon := &http.Client{}
	req, _ := http.NewRequest("GET", srv.URL+"/api/v2/ai/gateway/v1/models", nil)
	for k, v := range sigHeaders {
		req.Header.Set(k, v)
	}
	resp, err := anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := readAllHTTP(resp)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(body, p.ID+"/fake-model") {
		t.Fatalf("gateway models with api key: %d %s", resp.StatusCode, body)
	}
	req, _ = http.NewRequest("POST", srv.URL+"/api/v2/ai/gateway/v1/chat/completions", strings.NewReader(`{"model":"`+p.ID+`/fake-model","messages":[{"role":"user","content":"hi gateway"}]}`))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range sigHeaders {
		req.Header.Set(k, v)
	}
	resp, err = anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = readAllHTTP(resp)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(body, "你好，我是测试模型") || !strings.Contains(body, `"object":"chat.completion"`) {
		t.Fatalf("gateway chat: %d %s", resp.StatusCode, body)
	}

	// Streaming gateway synthesizes SSE chunks.
	req, _ = http.NewRequest("POST", srv.URL+"/api/v2/ai/gateway/v1/chat/completions", strings.NewReader(`{"model":"fake-model","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range sigHeaders {
		req.Header.Set(k, v)
	}
	resp, err = anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = readAllHTTP(resp)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(body, "chat.completion.chunk") || !strings.Contains(body, "[DONE]") {
		t.Fatalf("gateway stream: %d %s", resp.StatusCode, body)
	}

	// Invocations recorded, MCP includes new host tools.
	status, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/ai/invocations", nil, nil)
	if status != 200 || !strings.Contains(string(res.Data), `"gateway"`) || !strings.Contains(string(res.Data), `"tool"`) {
		t.Fatalf("invocations = %s", res.Data)
	}
	status, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/ai/overview", nil, nil)
	if status != 200 || !strings.Contains(string(res.Data), "/api/v2/ai/gateway/v1") || !strings.Contains(string(res.Data), "process_kill") {
		t.Fatalf("overview = %s", res.Data)
	}
	_ = serviceCalls

	// Anthropic / Gemini / Responses protocol translations (direct provider calls).
	testResponsesAndOthers(t, c, providerSrv.URL)
}

func readAllHTTP(resp *http.Response) (string, error) {
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func testResponsesAndOthers(t *testing.T, c *Core, base string) {
	t.Helper()

	// OpenAI Responses mode.
	respSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "bad", 401)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"output": []map[string]any{
			{"type": "message", "content": []map[string]any{{"type": "output_text", "text": "responses text"}}},
			{"type": "function_call", "call_id": "call-r1", "name": "host_status", "arguments": "{}"},
		}})
	}))
	defer respSrv.Close()
	enc, _ := auth.EncryptSecret(c.master, "k")
	p := &aiProvider{ID: "prv-r", Name: "R", Type: "openai_compatible", APIMode: "responses", BaseURL: respSrv.URL, Local: true, Enabled: true, APIKeyEnc: enc}
	res, err := c.aiCallProvider(context.Background(), p, "m", []aiChatMessage{{Role: "user", Content: "hi"}}, nil, "sys")
	if err != nil || res.Content != "responses text" || len(res.ToolCalls) != 1 || res.ToolCalls[0].Name != "host_status" || res.ToolCalls[0].ID != "call-r1" {
		t.Fatalf("responses call = %+v err=%v", res, err)
	}

	// Anthropic.
	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "ak" || r.Header.Get("anthropic-version") == "" {
			http.Error(w, "bad", 401)
			return
		}
		var req struct {
			System   string `json:"system"`
			Messages []any  `json:"messages"`
			Tools    []any  `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.System != "sys" || len(req.Tools) != 1 || len(req.Messages) == 0 {
			http.Error(w, "shape", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"content": []map[string]any{
			{"type": "text", "text": "anthropic text"},
			{"type": "tool_use", "id": "tu1", "name": "process_list", "input": map[string]any{}},
		}})
	}))
	defer anthSrv.Close()
	enc, _ = auth.EncryptSecret(c.master, "ak")
	ap := &aiProvider{ID: "prv-a", Name: "A", Type: "anthropic", BaseURL: anthSrv.URL, Local: true, Enabled: true, APIKeyEnc: enc}
	ares, err := c.aiCallProvider(context.Background(), ap, "claude-x", []aiChatMessage{{Role: "user", Content: "hi"}}, []aiToolDef{{Name: "process_list", Description: "d", Schema: map[string]any{"type": "object"}}}, "sys")
	if err != nil || ares.Content != "anthropic text" || len(ares.ToolCalls) != 1 || ares.ToolCalls[0].Name != "process_list" || ares.ToolCalls[0].Arguments != "{}" {
		t.Fatalf("anthropic call = %+v err=%v", ares, err)
	}

	// Gemini.
	gemSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v1beta/models/gemini-x:generateContent") || r.URL.Query().Get("key") != "gk" {
			http.Error(w, "bad", 401)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]any{
			{"text": "gemini text"},
			{"functionCall": map[string]any{"name": "host_status", "args": map[string]any{}}},
		}}}}})
	}))
	defer gemSrv.Close()
	enc, _ = auth.EncryptSecret(c.master, "gk")
	gp := &aiProvider{ID: "prv-g", Name: "G", Type: "gemini", BaseURL: gemSrv.URL, Local: true, Enabled: true, APIKeyEnc: enc}
	gres, err := c.aiCallProvider(context.Background(), gp, "gemini-x", []aiChatMessage{{Role: "user", Content: "hi"}}, []aiToolDef{{Name: "host_status", Description: "d", Schema: map[string]any{"type": "object"}}}, "sys")
	if err != nil || gres.Content != "gemini text" || len(gres.ToolCalls) != 1 || gres.ToolCalls[0].Name != "host_status" {
		t.Fatalf("gemini call = %+v err=%v", gres, err)
	}
	_ = base
}
