package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"qdpanel/internal/auth"
	"qdpanel/internal/httpx"
)

type aiGatewayAlias struct {
	Name   string `json:"name"`
	Target string `json:"target"` // providerId/modelId
	Note   string `json:"note,omitempty"`
}

type aiGatewaySettings struct {
	Disabled        bool             `json:"disabled,omitempty"`
	RequireAPIKey   bool             `json:"requireApiKey,omitempty"`
	RateLimitPerMin int              `json:"rateLimitPerMin"`
	Aliases         []aiGatewayAlias `json:"aliases,omitempty"`
}

type aiRateWindow struct {
	Start int64
	Count int
}

var gatewayAliasPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var gatewayToolPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func estimateTokens(s string) int {
	n := utf8.RuneCountInString(strings.TrimSpace(s))
	if n == 0 {
		return 0
	}
	return n/3 + 1
}

func (c *Core) gatewayAuthenticateBearer(token string) (*authContext, bool) {
	id, secret, ok := strings.Cut(strings.TrimSpace(token), ":")
	if !ok || id == "" || secret == "" || len(secret) > 512 {
		return nil, false
	}
	c.mu.RLock()
	keys := append([]APIKey(nil), c.apiKeys...)
	c.mu.RUnlock()
	for _, k := range keys {
		if !k.Enabled || k.ID != id {
			continue
		}
		stored, err := auth.DecryptSecret(c.master, k.SecretEnc)
		if err != nil {
			continue
		}
		if !auth.ConstantTimeEqual(stored, secret) {
			continue
		}
		c.mu.Lock()
		for i := range c.apiKeys {
			if c.apiKeys[i].ID == k.ID {
				c.apiKeys[i].LastUsedAt = time.Now().Unix()
			}
		}
		_ = c.store.Set(apiKeysKey, c.apiKeys)
		c.mu.Unlock()
		return &authContext{User: "apikey:" + k.Name, Role: "ADMIN", IsAPIKey: true}, true
	}
	return nil, false
}

func (c *Core) gatewayPreflight(w http.ResponseWriter, actx *authContext) bool {
	c.aiMu.Lock()
	gs := c.ai.Gateway
	c.aiMu.Unlock()
	if gs.Disabled {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, httpx.Envelope{Code: http.StatusServiceUnavailable, Message: "AI gateway is disabled"})
		return false
	}
	if gs.RequireAPIKey && !actx.IsAPIKey {
		httpx.WriteJSON(w, http.StatusUnauthorized, httpx.Envelope{Code: http.StatusUnauthorized, Message: "此网关要求 API Key：Authorization: Bearer <keyId>:<secret> 或 CPanel-* 签名头"})
		return false
	}
	if gs.RateLimitPerMin > 0 {
		key := actx.User
		if key == "" {
			key = "anonymous"
		}
		now := time.Now().Unix()
		c.aiRateMu.Lock()
		if c.aiRate == nil {
			c.aiRate = map[string]aiRateWindow{}
		}
		win := c.aiRate[key]
		if win.Start == 0 || now-win.Start >= 60 {
			win = aiRateWindow{Start: now}
		}
		if win.Count >= gs.RateLimitPerMin {
			retry := 60 - int(now-win.Start)
			if retry < 1 {
				retry = 1
			}
			c.aiRateMu.Unlock()
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			httpx.WriteJSON(w, http.StatusTooManyRequests, httpx.Envelope{Code: http.StatusTooManyRequests, Message: fmt.Sprintf("rate limit exceeded: %d requests/minute", gs.RateLimitPerMin)})
			return false
		}
		win.Count++
		c.aiRate[key] = win
		c.aiRateMu.Unlock()
	}
	return true
}

// gatewayHandler authenticates via Bearer keyId:secret, signed API key headers or session.
func (c *Core) gatewayHandler(next handlerWithAuth) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var actx *authContext
		if h := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(h), "bearer ") {
			var ok bool
			actx, ok = c.gatewayAuthenticateBearer(strings.TrimSpace(h[len("bearer "):]))
			if !ok {
				httpx.WriteJSON(w, http.StatusUnauthorized, httpx.Envelope{Code: http.StatusUnauthorized, Message: "invalid gateway bearer key (expected Bearer <keyId>:<secret>)"})
				return
			}
		} else {
			var code int
			var msg string
			actx, code, msg = c.authenticate(r)
			if actx == nil {
				status := code
				if status == 0 {
					status = http.StatusUnauthorized
				}
				httpx.WriteJSON(w, status, httpx.Envelope{Code: status, Message: msg})
				return
			}
		}
		if !c.gatewayPreflight(w, actx) {
			return
		}
		rw := &recorderWriter{ResponseWriter: w, status: http.StatusOK}
		next(rw, r, actx)
		c.recordAudit(r, actx, rw.status)
	}
}

func (c *Core) gatewayResolveModelLocked(model string) (*aiProvider, aiModel, string, error) {
	model = strings.TrimSpace(model)
	aliasName := ""
	for _, a := range c.ai.Gateway.Aliases {
		if a.Name == model {
			aliasName = a.Name
			model = a.Target
			break
		}
	}
	if model == "" {
		p, m, err := c.aiResolveModelLocked("", "", "")
		if err != nil {
			return nil, aiModel{}, "", err
		}
		return p, m, p.ID + "/" + m.ID, nil
	}
	if pid, mid, ok := strings.Cut(model, "/"); ok {
		p, m, err := c.aiResolveModelLocked(pid, mid, "")
		if err != nil {
			return nil, aiModel{}, "", err
		}
		return p, m, p.ID + "/" + m.ID, nil
	}
	var foundP *aiProvider
	var foundM aiModel
	count := 0
	for i := range c.ai.Providers {
		p := &c.ai.Providers[i]
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if m.Enabled && m.ID == model {
				count++
				if count > 1 {
					return nil, aiModel{}, "", errors.New("模型名在多个服务中重复，请使用 providerId/modelId 或配置别名")
				}
				cp := *p
				cp.Models = nil
				foundP, foundM = &cp, m
			}
		}
	}
	if count == 0 {
		if aliasName != "" {
			return nil, aiModel{}, "", errors.New("别名目标模型不可用: " + aliasName)
		}
		return nil, aiModel{}, "", errors.New("模型不存在或未启用: " + model)
	}
	return foundP, foundM, foundP.ID + "/" + foundM.ID, nil
}

func (c *Core) handleAIGatewayModelsV2(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.aiMu.Lock()
	data := make([]map[string]any, 0)
	for _, p := range c.ai.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if !m.Enabled {
				continue
			}
			data = append(data, map[string]any{
				"id": p.ID + "/" + m.ID, "object": "model", "owned_by": p.Name, "provider": p.Type,
				"reasoning": m.Reasoning, "vision": m.Vision, "context_window": m.ContextWindow,
			})
		}
	}
	for _, a := range c.ai.Gateway.Aliases {
		data = append(data, map[string]any{
			"id": a.Name, "object": "model", "owned_by": "alias", "provider": "alias", "target": a.Target,
		})
	}
	c.aiMu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

type gatewayToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type gatewayTool struct {
	Type        string               `json:"type"`
	Function    *gatewayToolFunction `json:"function,omitempty"`
	Name        string               `json:"name,omitempty"`
	Description string               `json:"description,omitempty"`
	Parameters  map[string]any       `json:"parameters,omitempty"`
}

func gatewayToolsFromRequest(in []gatewayTool) ([]aiToolDef, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > 64 {
		return nil, errors.New("最多允许 64 个工具定义")
	}
	out := make([]aiToolDef, 0, len(in))
	for _, t := range in {
		typ := strings.ToLower(strings.TrimSpace(t.Type))
		if typ != "" && typ != "function" {
			return nil, fmt.Errorf("不支持的工具类型: %s", t.Type)
		}
		name, desc, params := t.Name, t.Description, t.Parameters
		if t.Function != nil {
			name, desc, params = t.Function.Name, t.Function.Description, t.Function.Parameters
		}
		name = strings.TrimSpace(name)
		if !gatewayToolPattern.MatchString(name) {
			return nil, errors.New("工具名无效（字母/数字/_/-，最多 64 字节）")
		}
		if len(desc) > 2048 {
			return nil, errors.New("工具描述过长")
		}
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, aiToolDef{Name: name, Description: desc, Schema: params})
	}
	return out, nil
}

func (c *Core) handleAIGatewayChatV2(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		Model       string           `json:"model"`
		Messages    []gatewayMessage `json:"messages"`
		Stream      bool             `json:"stream"`
		Temperature *float64         `json:"temperature"`
		MaxTokens   int              `json:"max_tokens"`
		Tools       []gatewayTool    `json:"tools"`
	}
	if err := httpx.Decode(r, 1<<20, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if len(req.Messages) == 0 {
		httpx.Err(w, http.StatusBadRequest, "messages 不能为空")
		return
	}
	tools, err := gatewayToolsFromRequest(req.Tools)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	var msgs []aiChatMessage
	var sysParts []string
	for _, m := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		content := gatewayContentText(m.Content)
		switch role {
		case "system", "developer":
			if content != "" {
				sysParts = append(sysParts, content)
			}
		case "user", "assistant":
			msgs = append(msgs, aiChatMessage{Role: role, Content: content})
		case "tool":
			msgs = append(msgs, aiChatMessage{Role: "user", Content: "[tool] " + content})
		default:
			msgs = append(msgs, aiChatMessage{Role: "user", Content: "[" + role + "] " + content})
		}
	}
	sys := strings.Join(sysParts, "\n\n")

	c.aiMu.Lock()
	p, m, canonical, err := c.gatewayResolveModelLocked(req.Model)
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	inTokens := estimateTokens(sys)
	for _, msg := range msgs {
		inTokens += estimateTokens(msg.Content)
	}

	start := time.Now()
	result, callErr := c.aiCallProvider(r.Context(), p, m.ID, msgs, tools, sys)
	dur := time.Since(start).Milliseconds()
	if callErr != nil {
		c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "gateway", Model: canonical, Status: "error", DurationMs: dur, InputTokens: inTokens, Detail: "chat/completions: " + callErr.Error()})
		httpx.Err(w, http.StatusBadGateway, callErr.Error())
		return
	}
	key, _ := c.aiProviderSecret(p)
	content := aiScrub(result.Content, key)
	outTokens := estimateTokens(content)
	for _, tc := range result.ToolCalls {
		outTokens += estimateTokens(tc.Name + tc.Arguments)
	}
	c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "gateway", Model: canonical, Status: "ok", DurationMs: dur, InputTokens: inTokens, OutputTokens: outTokens, Detail: "chat/completions"})
	id := "chatcmpl-" + auth.RandomToken(8)
	created := time.Now().Unix()
	usage := map[string]any{"prompt_tokens": inTokens, "completion_tokens": outTokens, "total_tokens": inTokens + outTokens}
	finish := "stop"
	msgOut := map[string]any{"role": "assistant", "content": content}
	var toolCallsOut []map[string]any
	for i, tc := range result.ToolCalls {
		args := aiScrub(tc.Arguments, key)
		callID := tc.ID
		if callID == "" {
			callID = "call-" + auth.RandomToken(4)
		}
		toolCallsOut = append(toolCallsOut, map[string]any{
			"id": callID, "type": "function", "index": i,
			"function": map[string]any{"name": tc.Name, "arguments": args},
		})
	}
	if len(toolCallsOut) > 0 {
		finish = "tool_calls"
		msgOut["tool_calls"] = toolCallsOut
		if content == "" {
			msgOut["content"] = nil
		}
	}
	if req.Stream {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		flusher, _ := w.(http.Flusher)
		send := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = w.Write([]byte("data: " + string(b) + "\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
		}
		delta := map[string]any{"role": "assistant"}
		if content != "" {
			delta["content"] = content
		}
		if len(toolCallsOut) > 0 {
			delta["tool_calls"] = toolCallsOut
		}
		send(map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": canonical,
			"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": nil}}})
		send(map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": canonical,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": finish}}, "usage": usage})
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": id, "object": "chat.completion", "created": created, "model": canonical,
		"choices": []map[string]any{{"index": 0, "message": msgOut, "finish_reason": finish}},
		"usage":   usage,
	})
}

type gatewayResponseInputItem struct {
	Role    string          `json:"role"`
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
	Text    string          `json:"text"`
}

func (c *Core) handleAIGatewayResponses(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		Model           string          `json:"model"`
		Input           json.RawMessage `json:"input"`
		Instructions    string          `json:"instructions"`
		Stream          bool            `json:"stream"`
		MaxOutputTokens int             `json:"max_output_tokens"`
		Temperature     *float64        `json:"temperature"`
	}
	if err := httpx.Decode(r, 1<<20, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Instructions) != "" {
		utf8Count := utf8.RuneCountInString(req.Instructions)
		if utf8Count > 16000 {
			httpx.Err(w, http.StatusBadRequest, "instructions 过长")
			return
		}
	}
	var msgs []aiChatMessage
	var sysParts []string
	if strings.TrimSpace(req.Instructions) != "" {
		sysParts = append(sysParts, strings.TrimSpace(req.Instructions))
	}
	raw := strings.TrimSpace(string(req.Input))
	if raw == "" || raw == "null" {
		httpx.Err(w, http.StatusBadRequest, "input 不能为空")
		return
	}
	if strings.HasPrefix(raw, `"`) {
		var s string
		if err := json.Unmarshal(req.Input, &s); err != nil {
			httpx.Err(w, http.StatusBadRequest, "input 格式无效")
			return
		}
		msgs = append(msgs, aiChatMessage{Role: "user", Content: s})
	} else if strings.HasPrefix(raw, "[") {
		var items []gatewayResponseInputItem
		if err := json.Unmarshal(req.Input, &items); err != nil {
			httpx.Err(w, http.StatusBadRequest, "input 格式无效")
			return
		}
		for _, it := range items {
			role := strings.ToLower(strings.TrimSpace(it.Role))
			if role == "" {
				role = "user"
			}
			content := gatewayContentText(it.Content)
			if content == "" {
				content = it.Text
			}
			switch role {
			case "system", "developer":
				if content != "" {
					sysParts = append(sysParts, content)
				}
			case "assistant":
				msgs = append(msgs, aiChatMessage{Role: "assistant", Content: content})
			default:
				msgs = append(msgs, aiChatMessage{Role: "user", Content: content})
			}
		}
	} else {
		httpx.Err(w, http.StatusBadRequest, "input 必须是字符串或消息数组")
		return
	}
	if len(msgs) == 0 {
		httpx.Err(w, http.StatusBadRequest, "input 中没有可用消息")
		return
	}
	sys := strings.Join(sysParts, "\n\n")

	c.aiMu.Lock()
	p, m, canonical, err := c.gatewayResolveModelLocked(req.Model)
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	inTokens := estimateTokens(sys)
	for _, msg := range msgs {
		inTokens += estimateTokens(msg.Content)
	}
	start := time.Now()
	result, callErr := c.aiCallProvider(r.Context(), p, m.ID, msgs, nil, sys)
	dur := time.Since(start).Milliseconds()
	if callErr != nil {
		c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "gateway", Model: canonical, Status: "error", DurationMs: dur, InputTokens: inTokens, Detail: "responses: " + callErr.Error()})
		httpx.Err(w, http.StatusBadGateway, callErr.Error())
		return
	}
	key, _ := c.aiProviderSecret(p)
	content := aiScrub(result.Content, key)
	outTokens := estimateTokens(content)
	c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "gateway", Model: canonical, Status: "ok", DurationMs: dur, InputTokens: inTokens, OutputTokens: outTokens, Detail: "responses"})
	respID := "resp_" + auth.RandomToken(10)
	msgID := "msg_" + auth.RandomToken(10)
	created := time.Now().Unix()
	usage := map[string]any{"input_tokens": inTokens, "output_tokens": outTokens, "total_tokens": inTokens + outTokens}
	messageItem := map[string]any{
		"id": msgID, "type": "message", "status": "completed", "role": "assistant",
		"content": []map[string]any{{"type": "output_text", "text": content, "annotations": []any{}}},
	}
	response := map[string]any{
		"id": respID, "object": "response", "created_at": created, "status": "completed", "model": canonical,
		"output": []map[string]any{messageItem}, "output_text": content, "usage": usage,
	}
	if req.Stream {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		flusher, _ := w.(http.Flusher)
		seq := 0
		send := func(event string, v any) {
			b, _ := json.Marshal(v)
			_, _ = w.Write([]byte("event: " + event + "\ndata: " + string(b) + "\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
		}
		createdResp := map[string]any{"id": respID, "object": "response", "created_at": created, "status": "in_progress", "model": canonical, "output": []any{}}
		send("response.created", map[string]any{"type": "response.created", "sequence_number": seq, "response": createdResp})
		seq++
		send("response.output_item.added", map[string]any{"type": "response.output_item.added", "sequence_number": seq, "output_index": 0,
			"item": map[string]any{"id": msgID, "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}}})
		seq++
		send("response.output_text.delta", map[string]any{"type": "response.output_text.delta", "sequence_number": seq, "item_id": msgID, "output_index": 0, "content_index": 0, "delta": content})
		seq++
		send("response.output_text.done", map[string]any{"type": "response.output_text.done", "sequence_number": seq, "item_id": msgID, "output_index": 0, "content_index": 0, "text": content})
		seq++
		send("response.output_item.done", map[string]any{"type": "response.output_item.done", "sequence_number": seq, "output_index": 0, "item": messageItem})
		seq++
		send("response.completed", map[string]any{"type": "response.completed", "sequence_number": seq, "response": response})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(response)
}

func (c *Core) aiGatewayStats() map[string]any {
	c.aiMu.Lock()
	items := append([]aiInvocation(nil), c.ai.Invocations...)
	c.aiMu.Unlock()
	total, ok, failed, inTok, outTok := 0, 0, 0, 0, 0
	var durSum int64
	byModel := map[string]int{}
	for _, inv := range items {
		if inv.Kind != "gateway" {
			continue
		}
		total++
		if inv.Status == "ok" {
			ok++
		} else {
			failed++
		}
		durSum += inv.DurationMs
		inTok += inv.InputTokens
		outTok += inv.OutputTokens
		if inv.Model != "" {
			byModel[inv.Model]++
		}
	}
	avg := int64(0)
	if total > 0 {
		avg = durSum / int64(total)
	}
	return map[string]any{
		"total": total, "succeeded": ok, "failed": failed, "avgDurationMs": avg,
		"inputTokens": inTok, "outputTokens": outTok, "byModel": byModel,
	}
}

func (c *Core) handleAIGatewayGetSettings(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.aiMu.Lock()
	gs := c.ai.Gateway
	ver := c.ai.Version
	c.aiMu.Unlock()
	httpx.OK(w, map[string]any{
		"settings": gs, "stats": c.aiGatewayStats(), "resourceVersion": ver,
		"auth": map[string]any{
			"bearer":    "Authorization: Bearer <keyId>:<secret>",
			"signature": "CPanel-Token=hex(HMAC-SHA256(secret,'cpanel:'+timestamp)) + CPanel-Timestamp + CPanel-Key-ID",
			"session":   "登录会话 + X-CSRF-Token",
		},
	})
}

func (c *Core) handleAIGatewaySaveSettings(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		Disabled        bool             `json:"disabled"`
		RequireAPIKey   bool             `json:"requireApiKey"`
		RateLimitPerMin int              `json:"rateLimitPerMin"`
		Aliases         []aiGatewayAlias `json:"aliases"`
	}
	if err := httpx.Decode(r, 65536, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if req.RateLimitPerMin < 0 || req.RateLimitPerMin > 100000 {
		httpx.Err(w, http.StatusBadRequest, "限流值需在 0-100000 之间（0 表示不限）")
		return
	}
	if len(req.Aliases) > 64 {
		httpx.Err(w, http.StatusBadRequest, "最多配置 64 个别名")
		return
	}
	c.aiMu.Lock()
	seen := map[string]bool{}
	aliases := make([]aiGatewayAlias, 0, len(req.Aliases))
	for _, a := range req.Aliases {
		name := strings.TrimSpace(a.Name)
		target := strings.TrimSpace(a.Target)
		note := strings.TrimSpace(a.Note)
		if !gatewayAliasPattern.MatchString(name) {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, "别名无效（字母/数字/._-，最多 64 字节）: "+a.Name)
			return
		}
		if seen[name] {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, "别名重复: "+name)
			return
		}
		seen[name] = true
		if !c.aiModelKeyValidLocked(target) {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, "别名目标必须是 providerId/modelId 且存在于模型池: "+target)
			return
		}
		// Reject aliases that shadow existing model identifiers.
		for _, p := range c.ai.Providers {
			if p.ID == name || p.ID+"/"+name == name {
				c.aiMu.Unlock()
				httpx.Err(w, http.StatusBadRequest, "别名不能与服务 ID 冲突: "+name)
				return
			}
			for _, m := range p.Models {
				if m.ID == name || p.ID+"/"+m.ID == name {
					c.aiMu.Unlock()
					httpx.Err(w, http.StatusBadRequest, "别名不能与已有模型标识冲突: "+name)
					return
				}
			}
		}
		if len(note) > 100 || strings.ContainsAny(note, "\r\n\x00") {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, "别名备注最多 100 字符")
			return
		}
		aliases = append(aliases, aiGatewayAlias{Name: name, Target: target, Note: note})
	}
	c.ai.Gateway = aiGatewaySettings{Disabled: req.Disabled, RequireAPIKey: req.RequireAPIKey, RateLimitPerMin: req.RateLimitPerMin, Aliases: aliases}
	c.ai.Version++
	err := c.persistAILocked()
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"settings": c.ai.Gateway, "resourceVersion": ver})
}
