package core

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"qdpanel/internal/auth"
)

func gatewayCall(t *testing.T, method, url, bearer, body string) (int, http.Header, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, url, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

func TestAIGatewayFullFeatures(t *testing.T) {
	c, password, _, _ := newAITestCore(t)
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()
	client, csrf := loginTestSession(t, srv.URL, password)
	csrfHeader := map[string]string{"X-CSRF-Token": csrf}
	providerSrv := newFakeAIProvider(t)

	status, res := doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/create", map[string]any{
		"name": "FakeAI", "type": "openai_compatible", "baseUrl": providerSrv.URL, "apiKey": "test-secret-key-123", "local": true,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("create provider: %d %+v", status, res)
	}
	p := decodeAIProvider(t, res)
	if status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/sync", map[string]any{"id": p.ID}, csrfHeader); status != 200 || res.Code != 200 {
		t.Fatalf("sync: %+v", res)
	}
	modelKey := p.ID + "/fake-model"

	// Gateway settings: alias validation and save.
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/gateway/settings", map[string]any{
		"aliases": []map[string]any{{"name": "fast", "target": modelKey, "note": "测试别名"}}, "rateLimitPerMin": 100,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("save gateway settings: %d %+v", status, res)
	}
	for _, bad := range []map[string]any{
		{"aliases": []map[string]any{{"name": "fake-model", "target": modelKey}}},
		{"aliases": []map[string]any{{"name": "x", "target": "missing/model"}}},
		{"aliases": []map[string]any{{"name": "bad name", "target": modelKey}}},
		{"aliases": []map[string]any{{"name": "dup", "target": modelKey}, {"name": "dup", "target": modelKey}}},
		{"rateLimitPerMin": -1},
	} {
		_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/gateway/settings", bad, csrfHeader)
		if res.Code == 200 {
			t.Fatalf("invalid gateway settings accepted: %v", bad)
		}
	}
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/gateway/settings", map[string]any{
		"aliases": []map[string]any{{"name": "fast", "target": modelKey}}, "rateLimitPerMin": 100,
	}, csrfHeader)

	// Create API key for Bearer auth.
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/api-keys/create", map[string]any{"name": "gw"}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("create api key: %d %+v", status, res)
	}
	var keyOut struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(res.Data, &keyOut)
	bearer := keyOut.ID + ":" + keyOut.Secret

	// Models list includes alias, with Bearer auth.
	st, _, body := gatewayCall(t, "GET", srv.URL+"/api/v2/ai/gateway/v1/models", bearer, "")
	if st != 200 || !strings.Contains(body, `"id":"fast"`) || !strings.Contains(body, modelKey) {
		t.Fatalf("models via bearer: %d %s", st, body)
	}
	if st, _, _ = gatewayCall(t, "GET", srv.URL+"/api/v2/ai/gateway/v1/models", "bad:token", ""); st != 401 {
		t.Fatalf("bad bearer status = %d, want 401", st)
	}

	// Chat completion via alias + usage.
	st, _, body = gatewayCall(t, "POST", srv.URL+"/api/v2/ai/gateway/v1/chat/completions", bearer,
		`{"model":"fast","messages":[{"role":"user","content":"你好"}]}`)
	if st != 200 || !strings.Contains(body, "你好，我是测试模型") {
		t.Fatalf("chat alias: %d %s", st, body)
	}
	var chatResp struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					Function struct {
						Name string `json:"name"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal([]byte(body), &chatResp)
	if chatResp.Model != modelKey || chatResp.Usage.PromptTokens <= 0 || chatResp.Usage.CompletionTokens <= 0 || chatResp.Usage.TotalTokens != chatResp.Usage.PromptTokens+chatResp.Usage.CompletionTokens {
		t.Fatalf("chat response = %s", body)
	}

	// Tool calling passthrough.
	st, _, body = gatewayCall(t, "POST", srv.URL+"/api/v2/ai/gateway/v1/chat/completions", bearer,
		`{"model":"fast","messages":[{"role":"user","content":"use tools"}],"tools":[{"type":"function","function":{"name":"my_tool","description":"d","parameters":{"type":"object","properties":{}}}}]}`)
	if st != 200 || !strings.Contains(body, `"tool_calls"`) || !strings.Contains(body, `"finish_reason":"tool_calls"`) {
		t.Fatalf("chat tools: %d %s", st, body)
	}
	st, _, body = gatewayCall(t, "POST", srv.URL+"/api/v2/ai/gateway/v1/chat/completions", bearer,
		`{"model":"fast","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"bad tool","parameters":{}}}]}`)
	if st != 200 || !strings.Contains(body, `"code":400`) {
		t.Fatalf("invalid tool should be rejected with envelope: %d %s", st, body)
	}

	// Responses API non-stream and stream.
	st, _, body = gatewayCall(t, "POST", srv.URL+"/api/v2/ai/gateway/v1/responses", bearer,
		`{"model":"fast","input":"hello","instructions":"be brief"}`)
	if st != 200 || !strings.Contains(body, `"object":"response"`) || !strings.Contains(body, `"status":"completed"`) || !strings.Contains(body, "你好，我是测试模型") || !strings.Contains(body, `"input_tokens"`) {
		t.Fatalf("responses non-stream: %d %s", st, body)
	}
	st, _, body = gatewayCall(t, "POST", srv.URL+"/api/v2/ai/gateway/v1/responses", bearer,
		`{"model":"fast","input":[{"role":"user","content":[{"type":"input_text","text":"hello"}]}],"stream":true}`)
	if st != 200 || !strings.Contains(body, "event: response.created") || !strings.Contains(body, "response.output_text.delta") || !strings.Contains(body, "response.completed") {
		t.Fatalf("responses stream: %d %s", st, body)
	}

	// Require API key rejects session, allows Bearer.
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/gateway/settings", map[string]any{
		"aliases": []map[string]any{{"name": "fast", "target": modelKey}}, "rateLimitPerMin": 100, "requireApiKey": true,
	}, csrfHeader)
	if res.Code != 200 {
		t.Fatalf("requireApiKey save: %+v", res)
	}
	st, _, body = gatewayCall(t, "POST", srv.URL+"/api/v2/ai/gateway/v1/chat/completions", bearer, `{"model":"fast","messages":[{"role":"user","content":"hi"}]}`)
	if st != 200 {
		t.Fatalf("bearer with requireApiKey: %d %s", st, body)
	}
	// Session-authenticated POST with CSRF should be rejected by requireApiKey.
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/ai/gateway/v1/chat/completions", map[string]any{"model": "fast", "messages": []map[string]any{{"role": "user", "content": "hi"}}}, csrfHeader)
	if status != 401 || res.Code != 401 {
		t.Fatalf("session with requireApiKey = %d %+v", status, res)
	}

	// Rate limit per API key (fresh key, limit 2/min).
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/api-keys/create", map[string]any{"name": "gw-rl"}, csrfHeader)
	_ = json.Unmarshal(res.Data, &keyOut)
	bearer2 := keyOut.ID + ":" + keyOut.Secret
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/gateway/settings", map[string]any{
		"aliases": []map[string]any{{"name": "fast", "target": modelKey}}, "rateLimitPerMin": 2,
	}, csrfHeader)
	for i := 0; i < 2; i++ {
		if st, _, body = gatewayCall(t, "POST", srv.URL+"/api/v2/ai/gateway/v1/chat/completions", bearer2, `{"model":"fast","messages":[{"role":"user","content":"hi"}]}`); st != 200 {
			t.Fatalf("rate call %d: %d %s", i, st, body)
		}
	}
	st, hdr, body := gatewayCall(t, "POST", srv.URL+"/api/v2/ai/gateway/v1/chat/completions", bearer2, `{"model":"fast","messages":[{"role":"user","content":"hi"}]}`)
	if st != 429 || hdr.Get("Retry-After") == "" || !strings.Contains(body, `"code":429`) {
		t.Fatalf("rate limit third call = %d hdr=%v body=%s", st, hdr, body)
	}

	// Stats and settings endpoint.
	status, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/ai/gateway", nil, nil)
	if status != 200 || res.Code != 200 || !strings.Contains(string(res.Data), `"total"`) || !strings.Contains(string(res.Data), `"fast"`) || !strings.Contains(string(res.Data), `"inputTokens"`) {
		t.Fatalf("gateway settings/stats = %d %s", status, res.Data)
	}

	// Disabled gateway rejects requests.
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/gateway/settings", map[string]any{"disabled": true}, csrfHeader)
	if res.Code != 200 {
		t.Fatalf("disable save: %+v", res)
	}
	if st, _, _ = gatewayCall(t, "GET", srv.URL+"/api/v2/ai/gateway/v1/models", bearer, ""); st != 503 {
		t.Fatalf("disabled gateway status = %d, want 503", st)
	}
	_ = strconv.Itoa
	_ = time.Now
	_ = auth.HeaderToken
}
