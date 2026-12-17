package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"qdpanel/internal/auth"
	"qdpanel/internal/httpx"
)

func aiPreview(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}

func aiEmitContentDeltas(content string, fire func(string, any)) {
	if content == "" || fire == nil {
		return
	}
	r := []rune(content)
	const chunk = 48
	for i := 0; i < len(r); i += chunk {
		end := i + chunk
		if end > len(r) {
			end = len(r)
		}
		fire("delta", map[string]any{"text": string(r[i:end])})
	}
}

func aiRetryableProviderError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "context canceled") || strings.Contains(s, "context deadline") {
		return false
	}
	for _, k := range []string{"http 429", "http 502", "http 503", "http 504", "timeout", "timed out", "connection reset", "temporarily unavailable", "connection refused", "eof"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// aiCallProviderRetry retries transient provider failures (429/5xx/network)
// twice with short backoff; authentication and validation errors are not retried.
func (c *Core) aiCallProviderRetry(ctx context.Context, p *aiProvider, model string, msgs []aiChatMessage, tools []aiToolDef, sys string, onRetry func(int, error)) (aiChatResult, error) {
	var res aiChatResult
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		res, err = c.aiCallProvider(ctx, p, model, msgs, tools, sys)
		if err == nil || !aiRetryableProviderError(err) {
			return res, err
		}
		if attempt < 2 {
			if onRetry != nil {
				onRetry(attempt+1, err)
			}
			select {
			case <-time.After(time.Duration(attempt+1) * 350 * time.Millisecond):
			case <-ctx.Done():
				return res, ctx.Err()
			}
		}
	}
	return res, err
}

func (c *Core) aiSSEPrepare(sessionID, message, providerID, model, approvalMode string) (string, int, string) {
	message = strings.TrimSpace(message)
	if message == "" {
		return "", http.StatusBadRequest, "消息不能为空"
	}
	if len(message) > 16000 {
		return "", http.StatusBadRequest, "单条消息最多 16000 字节"
	}
	c.aiMu.Lock()
	defer c.aiMu.Unlock()
	s := c.findAISessionLocked(sessionID)
	if s == nil {
		if len(c.ai.Sessions) >= aiMaxSessions {
			return "", http.StatusBadRequest, fmt.Sprintf("最多保留 %d 个会话", aiMaxSessions)
		}
		now := time.Now().Unix()
		title := message
		if r := []rune(title); len(r) > 28 {
			title = string(r[:28]) + "…"
		}
		title = strings.ReplaceAll(title, "\n", " ")
		c.ai.Sessions = append(c.ai.Sessions, aiSession{
			ID: "sess-" + auth.RandomToken(8), Title: title, Status: "active",
			ApprovalMode: c.ai.Settings.ApprovalMode, CreatedAt: now, UpdatedAt: now,
		})
		s = &c.ai.Sessions[len(c.ai.Sessions)-1]
	}
	if providerID != "" && model != "" {
		if _, _, err := c.aiResolveModelLocked(providerID, model, ""); err != nil {
			return "", http.StatusBadRequest, err.Error()
		}
		s.ProviderID, s.Model = providerID, model
	}
	if approvalMode == "manual" || approvalMode == "auto" {
		s.ApprovalMode = approvalMode
	}
	if c.aiHasPendingLocked(s) {
		return "", http.StatusConflict, "当前会话有待审批的工具调用，请先批准或拒绝"
	}
	if s.Title == "" || s.Title == "新会话" {
		title := message
		if r := []rune(title); len(r) > 28 {
			title = string(r[:28]) + "…"
		}
		s.Title = strings.ReplaceAll(title, "\n", " ")
	}
	c.aiAppendMessageLocked(s, aiMessage{Role: "user", Content: message})
	s.UpdatedAt = time.Now().Unix()
	c.ai.Version++
	_ = c.persistAILocked()
	return s.ID, 0, ""
}

func (c *Core) handleAIChatStream(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		SessionID    string `json:"sessionId"`
		Message      string `json:"message"`
		ProviderID   string `json:"providerId"`
		Model        string `json:"model"`
		ApprovalMode string `json:"approvalMode"`
	}
	if err := httpx.Decode(r, 65536, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	sessionID, status, msg := c.aiSSEPrepare(req.SessionID, req.Message, req.ProviderID, req.Model, req.ApprovalMode)
	if status != 0 {
		httpx.WriteJSON(w, status, httpx.Envelope{Code: status, Message: msg})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		httpx.Err(w, http.StatusInternalServerError, "streaming is not supported by this server")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	send := func(event string, data any) {
		b, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		flusher.Flush()
	}
	send("status", map[string]any{"phase": "starting", "sessionId": sessionID})
	runErr := c.aiRunLoopEvents(r.Context(), sessionID, send)
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		send("error", map[string]any{"message": runErr.Error()})
	}
	if errors.Is(r.Context().Err(), context.Canceled) {
		send("cancelled", map[string]any{"message": "已停止生成"})
	}
	c.aiMu.Lock()
	s := c.findAISessionLocked(sessionID)
	cp := aiSession{}
	if s != nil {
		cp = *s
		cp.Messages = append([]aiMessage(nil), s.Messages...)
		cp.Approvals = append([]aiApproval(nil), s.Approvals...)
	}
	ver := c.ai.Version
	c.aiMu.Unlock()
	send("done", map[string]any{"session": cp, "resourceVersion": ver})
}
