package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func streamCall(t *testing.T, client *http.Client, url, csrf, body string) string {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("stream status %d body=%s", resp.StatusCode, b)
	}
	return string(b)
}

func TestAIChatStreamEventsAndApproval(t *testing.T) {
	c, password, _, _ := newAITestCore(t)
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()
	client, csrf := loginTestSession(t, srv.URL, password)
	csrfHeader := map[string]string{"X-CSRF-Token": csrf}
	providerSrv := newFakeAIProvider(t)
	_, res := doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/create", map[string]any{
		"name": "FakeAI", "type": "openai_compatible", "baseUrl": providerSrv.URL, "apiKey": "test-secret-key-123", "local": true,
	}, csrfHeader)
	p := decodeAIProvider(t, res)
	doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/sync", map[string]any{"id": p.ID}, csrfHeader)
	doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/models/update", map[string]any{"providerId": p.ID, "modelId": "fake-model", "default": true}, csrfHeader)

	body := streamCall(t, client, srv.URL+"/api/v2/core/ai/chat/stream", csrf, `{"message":"你好"}`)
	for _, ev := range []string{"event: status", "event: delta", "event: message", "event: done", "你好，我是测试模型"} {
		if !strings.Contains(body, ev) {
			t.Fatalf("stream missing %q:\n%s", ev, body)
		}
	}
	var sessionID string
	for _, block := range strings.Split(body, "\n\n") {
		if !strings.Contains(block, "event: done") {
			continue
		}
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(line, "data: ") {
				var done struct {
					Session aiSession `json:"session"`
				}
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &done)
				sessionID = done.Session.ID
			}
		}
	}
	if sessionID == "" {
		t.Fatalf("stream done missing session: %s", body)
	}
	body = streamCall(t, client, srv.URL+"/api/v2/core/ai/chat/stream", csrf, fmt.Sprintf(`{"sessionId":%q,"message":"use tools"}`, sessionID))
	for _, ev := range []string{"event: tool_call", "event: tool_result", "process_list", "工具结果已收到"} {
		if !strings.Contains(body, ev) {
			t.Fatalf("tool stream missing %q:\n%s", ev, body)
		}
	}
	body = streamCall(t, client, srv.URL+"/api/v2/core/ai/chat/stream", csrf, fmt.Sprintf(`{"sessionId":%q,"message":"please kill"}`, sessionID))
	if !strings.Contains(body, "event: approval") || !strings.Contains(body, "process_kill") {
		t.Fatalf("approval stream missing approval event:\n%s", body)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/v2/core/ai/chat/stream", strings.NewReader(fmt.Sprintf(`{"sessionId":%q,"message":"another"}`, sessionID)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 409 || !strings.Contains(string(b), `"code":409`) {
		t.Fatalf("pending approval stream guard = %d %s", resp.StatusCode, b)
	}
}

func TestAIChatStreamRetryOnTransient(t *testing.T) {
	c, password, _, _ := newAITestCore(t)
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()
	client, csrf := loginTestSession(t, srv.URL, password)
	csrfHeader := map[string]string{"X-CSRF-Token": csrf}
	var attempts atomic.Int32
	providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "retry-model"}}})
		case "/v1/chat/completions":
			if attempts.Add(1) == 1 {
				http.Error(w, `{"error":"temporarily unavailable"}`, http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "retry ok"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer providerSrv.Close()
	_, res := doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/create", map[string]any{
		"name": "RetryAI", "type": "openai_compatible", "baseUrl": providerSrv.URL, "apiKey": "k", "local": true,
	}, csrfHeader)
	p := decodeAIProvider(t, res)
	doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/sync", map[string]any{"id": p.ID}, csrfHeader)
	doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/models/update", map[string]any{"providerId": p.ID, "modelId": "retry-model", "default": true}, csrfHeader)
	body := streamCall(t, client, srv.URL+"/api/v2/core/ai/chat/stream", csrf, `{"message":"hi"}`)
	if !strings.Contains(body, "event: retry") || !strings.Contains(body, "retry ok") || attempts.Load() != 2 {
		t.Fatalf("retry stream attempts=%d body=%s", attempts.Load(), body)
	}
}

func TestAIContextCompressionByTurns(t *testing.T) {
	c, _, _, _ := newAITestCore(t)
	s := aiSession{}
	for i := 0; i < 12; i++ {
		s.Messages = append(s.Messages,
			aiMessage{Role: "user", Content: fmt.Sprintf("turn-%d %s", i, strings.Repeat("u", 600))},
			aiMessage{Role: "assistant", Content: "", ToolCalls: []aiToolCall{{ID: fmt.Sprintf("c%d", i), Name: "process_list", Arguments: strings.Repeat("a", 900)}}},
			aiMessage{Role: "tool", Content: strings.Repeat("x", 9000), ToolCallID: fmt.Sprintf("c%d", i), Name: "process_list"},
		)
	}
	out := c.aiSessionMessagesLocked(&s, 60)
	if len(out) == 0 || len(out) >= len(s.Messages) {
		t.Fatalf("older turns were not dropped: in=%d out=%d", len(s.Messages), len(out))
	}
	if out[0].Role != "user" || !strings.HasPrefix(out[0].Content, "turn-") {
		t.Fatalf("compressed context must start with a complete user turn: %+v", out[0])
	}
	foundTrunc := false
	for _, m := range out {
		if m.Role == "tool" && strings.Contains(m.Content, "上下文已压缩") {
			foundTrunc = true
			if len([]rune(m.Content)) > 3600 {
				t.Fatalf("tool content too large after compression: %d", len([]rune(m.Content)))
			}
		}
		if m.Role == "assistant" && len(m.ToolCalls) > 0 && len(m.ToolCalls[0].Arguments) > 620 {
			t.Fatalf("tool arguments not compacted: %d", len(m.ToolCalls[0].Arguments))
		}
	}
	if !foundTrunc {
		t.Fatalf("tool content was not marked as compressed: %+v", out)
	}
	callIDs := map[string]bool{}
	for _, m := range out {
		if m.Role == "assistant" {
			for _, tc := range m.ToolCalls {
				callIDs[tc.ID] = true
			}
		}
		if m.Role == "tool" && !callIDs[m.ToolCallID] {
			t.Fatalf("orphan tool result in compressed context: %s", m.ToolCallID)
		}
	}
}
