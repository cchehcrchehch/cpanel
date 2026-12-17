package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"qdpanel/internal/auth"
	"qdpanel/internal/httpx"
)

const (
	aiStateKey        = "core.ai_state"
	aiMaxProviders    = 32
	aiMaxModels       = 500
	aiMaxSessions     = 200
	aiMaxMessages     = 200
	aiMaxInvocations  = 200
	aiDefaultMaxSteps = 8
	aiDefaultPrompt   = "你是 QdPanel 的 AI 运维助手。只能通过提供的工具读取或修改主机状态；写操作会由管理员确认。回答简洁、使用中文，明确说明关键数据，不要编造未执行的结果。"
)

type aiModel struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	ContextWindow int    `json:"contextWindow,omitempty"`
	Enabled       bool   `json:"enabled"`
	Default       bool   `json:"default,omitempty"`
	Reasoning     bool   `json:"reasoning,omitempty"`
	Vision        bool   `json:"vision,omitempty"`
}

type aiProvider struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Type       string    `json:"type"` // openai_compatible | anthropic | gemini | ollama
	BaseURL    string    `json:"baseUrl"`
	APIMode    string    `json:"apiMode,omitempty"` // chat_completions | responses
	Local      bool      `json:"local,omitempty"`
	Enabled    bool      `json:"enabled"`
	APIKeyEnc  string    `json:"apiKeyEnc,omitempty"`
	APIKeyHint string    `json:"apiKeyHint,omitempty"`
	Models     []aiModel `json:"models,omitempty"`
	CreatedAt  int64     `json:"createdAt"`
	UpdatedAt  int64     `json:"updatedAt"`
}

type aiSettings struct {
	DefaultModel string `json:"defaultModel,omitempty"` // providerId/modelId
	ApprovalMode string `json:"approvalMode,omitempty"` // manual | auto
	SystemPrompt string `json:"systemPrompt,omitempty"`
	MaxSteps     int    `json:"maxSteps,omitempty"`
}

type aiToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type aiApproval struct {
	CallID     string `json:"callId"`
	Name       string `json:"name"`
	Arguments  string `json:"arguments"`
	Status     string `json:"status"` // pending | approved | rejected
	Result     string `json:"result,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	ResolvedAt int64  `json:"resolvedAt,omitempty"`
}

type aiMessage struct {
	ID         string       `json:"id"`
	Role       string       `json:"role"` // user | assistant | tool
	Content    string       `json:"content"`
	ToolCalls  []aiToolCall `json:"toolCalls,omitempty"`
	ToolCallID string       `json:"toolCallId,omitempty"`
	Name       string       `json:"name,omitempty"`
	Model      string       `json:"model,omitempty"`
	CreatedAt  int64        `json:"createdAt"`
	Error      string       `json:"error,omitempty"`
}

type aiSession struct {
	ID           string       `json:"id"`
	Title        string       `json:"title"`
	Status       string       `json:"status"` // active | archived
	Pinned       bool         `json:"pinned,omitempty"`
	ProviderID   string       `json:"providerId,omitempty"`
	Model        string       `json:"model,omitempty"`
	ApprovalMode string       `json:"approvalMode,omitempty"`
	CreatedAt    int64        `json:"createdAt"`
	UpdatedAt    int64        `json:"updatedAt"`
	Messages     []aiMessage  `json:"messages,omitempty"`
	Approvals    []aiApproval `json:"approvals,omitempty"`
}

type aiInvocation struct {
	Time         string `json:"time"`
	Kind         string `json:"kind"` // chat | gateway | tool
	Model        string `json:"model,omitempty"`
	Name         string `json:"name,omitempty"`
	Status       string `json:"status"` // ok | error
	DurationMs   int64  `json:"durationMs"`
	InputTokens  int    `json:"inputTokens,omitempty"`
	OutputTokens int    `json:"outputTokens,omitempty"`
	Detail       string `json:"detail,omitempty"`
}

type aiState struct {
	Version     uint64            `json:"version"`
	Providers   []aiProvider      `json:"providers"`
	Sessions    []aiSession       `json:"sessions"`
	Settings    aiSettings        `json:"settings"`
	Gateway     aiGatewaySettings `json:"gateway,omitempty"`
	Invocations []aiInvocation    `json:"invocations,omitempty"`
}

func (c *Core) normalizeAIStateLocked() {
	if c.ai.Settings.ApprovalMode != "auto" {
		c.ai.Settings.ApprovalMode = "manual"
	}
	if c.ai.Settings.MaxSteps <= 0 || c.ai.Settings.MaxSteps > 16 {
		c.ai.Settings.MaxSteps = aiDefaultMaxSteps
	}
	if strings.TrimSpace(c.ai.Settings.SystemPrompt) == "" {
		c.ai.Settings.SystemPrompt = aiDefaultPrompt
	}
}

func (c *Core) persistAILocked() error {
	return c.store.Set(aiStateKey, c.ai)
}

func aiMaskKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) <= 4 {
		return "[REDACTED]"
	}
	return "••••" + key[len(key)-4:]
}

func aiScrub(text, secret string) string {
	if secret == "" || len(secret) < 8 || text == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[REDACTED]")
}

func aiHasControl(s string) bool {
	return strings.ContainsAny(s, "\x00\r\n")
}

func validateAIProviderInput(name, typ, baseURL, apiMode string, local bool) (string, string, string, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 64 || aiHasControl(name) {
		return "", "", "", "", errors.New("服务名称必填，最多 64 个字符且不能换行")
	}
	typ = strings.ToLower(strings.TrimSpace(typ))
	switch typ {
	case "openai_compatible", "anthropic", "gemini", "ollama":
	default:
		return "", "", "", "", errors.New("不支持的服务类型，可选 openai_compatible / anthropic / gemini / ollama")
	}
	apiMode = strings.ToLower(strings.TrimSpace(apiMode))
	if typ == "openai_compatible" {
		if apiMode == "" {
			apiMode = "chat_completions"
		}
		if apiMode != "chat_completions" && apiMode != "responses" {
			return "", "", "", "", errors.New("OpenAI 兼容服务的 apiMode 只能是 chat_completions 或 responses")
		}
	} else {
		apiMode = ""
	}
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" && typ == "ollama" {
		baseURL = "http://127.0.0.1:11434"
		local = true
	}
	if baseURL == "" {
		return "", "", "", "", errors.New("Base URL 必填")
	}
	if len(baseURL) > 512 {
		return "", "", "", "", errors.New("Base URL 过长")
	}
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", "", "", errors.New("Base URL 格式无效，应为 http(s)://host[:port][/path]")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", "", errors.New("Base URL 不能包含用户信息、查询参数或片段")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	baseURL = u.String()
	if u.Scheme == "http" && !local && !aiIsLoopbackHost(u.Hostname()) {
		return "", "", "", "", errors.New("公网模型服务必须使用 HTTPS；本地或内网服务请勾选“允许内网/HTTP”")
	}
	return name, typ, baseURL, apiMode, nil
}

func aiIsLoopbackHost(host string) bool {
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func aiIsPrivateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

func (c *Core) aiCheckURL(raw string, local bool) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("模型服务地址无效")
	}
	if u.Scheme == "http" && !local && !aiIsLoopbackHost(u.Hostname()) {
		return errors.New("公网模型服务必须使用 HTTPS")
	}
	host := u.Hostname()
	if aiIsLoopbackHost(host) {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if aiIsPrivateIP(ip) && !local {
			return errors.New("模型服务指向内网地址，请勾选“允许内网/HTTP”")
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("无法解析模型服务地址: %v", err)
	}
	for _, addr := range ips {
		if aiIsPrivateIP(addr.IP) && !local {
			return errors.New("模型服务解析到内网地址，请勾选“允许内网/HTTP”")
		}
	}
	return nil
}

func (c *Core) aiHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if len(via) > 0 && req.URL.Host != via[0].URL.Host {
				req.Header.Del("Authorization")
				req.Header.Del("x-api-key")
				req.Header.Del("X-Api-Key")
			}
			return nil
		},
	}
}

func (c *Core) aiJSONRequest(ctx context.Context, local bool, method, target string, headers map[string]string, body any, out any) error {
	if err := c.aiCheckURL(target, local); err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.aiHTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("请求模型服务失败: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(data))
		if len(snippet) > 300 {
			snippet = snippet[:300] + "…"
		}
		return fmt.Errorf("模型服务返回 HTTP %d: %s", resp.StatusCode, snippet)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("解析模型服务响应失败: %v", err)
		}
	}
	return nil
}

func (c *Core) aiProviderSecret(p *aiProvider) (string, error) {
	if p.APIKeyEnc == "" {
		return "", nil
	}
	return auth.DecryptSecret(c.master, p.APIKeyEnc)
}

func aiProviderAPIBase(p *aiProvider) string {
	base := strings.TrimRight(p.BaseURL, "/")
	switch p.Type {
	case "anthropic":
		if strings.HasSuffix(base, "/v1") {
			return base
		}
		return base + "/v1"
	case "gemini":
		if strings.HasSuffix(base, "/v1beta") {
			return base
		}
		return base + "/v1beta"
	default:
		if strings.HasSuffix(base, "/v1") {
			return base
		}
		return base + "/v1"
	}
}

func aiProviderHeaders(p *aiProvider, key string) map[string]string {
	h := map[string]string{}
	switch p.Type {
	case "anthropic":
		if key != "" {
			h["x-api-key"] = key
		}
		h["anthropic-version"] = "2023-06-01"
	case "gemini":
	default:
		if key != "" {
			h["Authorization"] = "Bearer " + key
		}
	}
	return h
}

// aiDiscoverModels lists models exposed by a provider.
func (c *Core) aiDiscoverModels(ctx context.Context, p *aiProvider) ([]aiModel, error) {
	key, err := c.aiProviderSecret(p)
	if err != nil {
		return nil, errors.New("无法解密 API Key")
	}
	headers := aiProviderHeaders(p, key)
	base := aiProviderAPIBase(p)
	var models []aiModel
	switch p.Type {
	case "ollama":
		var out struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		err := c.aiJSONRequest(ctx, p.Local, http.MethodGet, base+"/api/tags", headers, nil, &out)
		if err == nil && len(out.Models) > 0 {
			for _, m := range out.Models {
				models = append(models, makeAIModel(m.Name, ""))
			}
			return models, nil
		}
		var compat struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err2 := c.aiJSONRequest(ctx, p.Local, http.MethodGet, base+"/models", headers, nil, &compat); err2 != nil {
			if err != nil {
				return nil, err
			}
			return nil, err2
		}
		for _, m := range compat.Data {
			models = append(models, makeAIModel(m.ID, ""))
		}
		return models, nil
	case "gemini":
		var out struct {
			Models []struct {
				Name            string `json:"name"`
				DisplayName     string `json:"displayName"`
				InputTokenLimit int    `json:"inputTokenLimit"`
			} `json:"models"`
		}
		target := base + "/models?key=" + url.QueryEscape(key)
		if err := c.aiJSONRequest(ctx, p.Local, http.MethodGet, target, nil, nil, &out); err != nil {
			return nil, err
		}
		for _, m := range out.Models {
			id := strings.TrimPrefix(m.Name, "models/")
			mm := makeAIModel(id, m.DisplayName)
			mm.ContextWindow = m.InputTokenLimit
			models = append(models, mm)
		}
		return models, nil
	case "anthropic":
		var out struct {
			Data []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
			} `json:"data"`
		}
		if err := c.aiJSONRequest(ctx, p.Local, http.MethodGet, base+"/models", headers, nil, &out); err != nil {
			return nil, err
		}
		for _, m := range out.Data {
			models = append(models, makeAIModel(m.ID, m.DisplayName))
		}
		return models, nil
	default:
		if p.APIMode == "responses" {
			// /v1/models is shared by OpenAI-compatible endpoints regardless of API mode.
		}
		var out struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			Models []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := c.aiJSONRequest(ctx, p.Local, http.MethodGet, base+"/models", headers, nil, &out); err != nil {
			return nil, err
		}
		for _, m := range out.Data {
			models = append(models, makeAIModel(m.ID, ""))
		}
		if len(models) == 0 {
			for _, m := range out.Models {
				id := m.ID
				if id == "" {
					id = m.Name
				}
				if id != "" {
					models = append(models, makeAIModel(id, ""))
				}
			}
		}
		return models, nil
	}
}

func makeAIModel(id, name string) aiModel {
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	lower := strings.ToLower(id + " " + name)
	return aiModel{
		ID:        id,
		Name:      name,
		Enabled:   true,
		Reasoning: strings.Contains(lower, "o1") || strings.Contains(lower, "o3") || strings.Contains(lower, "reason") || strings.Contains(lower, "r1") || strings.Contains(lower, "thinking"),
		Vision:    strings.Contains(lower, "gpt-4o") || strings.Contains(lower, "gpt-4.1") || strings.Contains(lower, "claude-3") || strings.Contains(lower, "claude-4") || strings.Contains(lower, "gemini") || strings.Contains(lower, "vision") || strings.Contains(lower, "vl"),
	}
}

// --- provider / model / settings handlers -------------------------------------

type aiProviderView struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Type       string    `json:"type"`
	BaseURL    string    `json:"baseUrl"`
	APIMode    string    `json:"apiMode,omitempty"`
	Local      bool      `json:"local"`
	Enabled    bool      `json:"enabled"`
	APIKeySet  bool      `json:"apiKeySet"`
	APIKeyHint string    `json:"apiKeyHint,omitempty"`
	Models     []aiModel `json:"models,omitempty"`
	CreatedAt  int64     `json:"createdAt"`
	UpdatedAt  int64     `json:"updatedAt"`
}

func aiProviderViewOf(p aiProvider) aiProviderView {
	return aiProviderView{
		ID: p.ID, Name: p.Name, Type: p.Type, BaseURL: p.BaseURL, APIMode: p.APIMode,
		Local: p.Local, Enabled: p.Enabled, APIKeySet: p.APIKeyEnc != "", APIKeyHint: p.APIKeyHint,
		Models: append([]aiModel(nil), p.Models...), CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

func (c *Core) findAIProviderLocked(id string) *aiProvider {
	for i := range c.ai.Providers {
		if c.ai.Providers[i].ID == id {
			return &c.ai.Providers[i]
		}
	}
	return nil
}

func (c *Core) handleAIProviders(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.aiMu.Lock()
	items := make([]aiProviderView, 0, len(c.ai.Providers))
	for _, p := range c.ai.Providers {
		items = append(items, aiProviderViewOf(p))
	}
	ver := c.ai.Version
	c.aiMu.Unlock()
	httpx.OK(w, map[string]any{"items": items, "resourceVersion": ver, "max": aiMaxProviders})
}

type aiProviderReq struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	BaseURL  string `json:"baseUrl"`
	APIMode  string `json:"apiMode"`
	Local    bool   `json:"local"`
	Enabled  *bool  `json:"enabled"`
	APIKey   string `json:"apiKey"`
	ClearKey bool   `json:"clearKey"`
	Address  string `json:"address"`
}

func (c *Core) handleAICreateProvider(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req aiProviderReq
	if err := httpx.Decode(r, 8192, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	name, typ, baseURL, apiMode, err := validateAIProviderInput(req.Name, req.Type, req.BaseURL, req.APIMode, req.Local)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if len(apiKey) > 4096 || aiHasControl(apiKey) {
		httpx.Err(w, http.StatusBadRequest, "API Key 无效")
		return
	}
	enc := ""
	hint := ""
	if apiKey != "" {
		enc, err = auth.EncryptSecret(c.master, apiKey)
		if err != nil {
			httpx.Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		hint = aiMaskKey(apiKey)
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	now := time.Now().Unix()
	p := aiProvider{
		ID: "prv-" + auth.RandomToken(6), Name: name, Type: typ, BaseURL: baseURL, APIMode: apiMode,
		Local: req.Local, Enabled: enabled, APIKeyEnc: enc, APIKeyHint: hint, CreatedAt: now, UpdatedAt: now,
	}
	c.aiMu.Lock()
	if len(c.ai.Providers) >= aiMaxProviders {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusBadRequest, fmt.Sprintf("最多添加 %d 个模型服务", aiMaxProviders))
		return
	}
	c.ai.Providers = append(c.ai.Providers, p)
	c.ai.Version++
	err = c.persistAILocked()
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"provider": aiProviderViewOf(p), "resourceVersion": ver})
}

func (c *Core) handleAIUpdateProvider(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req aiProviderReq
	if err := httpx.Decode(r, 8192, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if req.ID == "" {
		httpx.Err(w, http.StatusBadRequest, "缺少服务 ID")
		return
	}
	name, typ, baseURL, apiMode, err := validateAIProviderInput(req.Name, req.Type, req.BaseURL, req.APIMode, req.Local)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if len(apiKey) > 4096 || aiHasControl(apiKey) {
		httpx.Err(w, http.StatusBadRequest, "API Key 无效")
		return
	}
	var enc string
	if apiKey != "" {
		enc, err = auth.EncryptSecret(c.master, apiKey)
		if err != nil {
			httpx.Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	c.aiMu.Lock()
	p := c.findAIProviderLocked(req.ID)
	if p == nil {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "模型服务不存在")
		return
	}
	p.Name, p.Type, p.BaseURL, p.APIMode, p.Local = name, typ, baseURL, apiMode, req.Local
	if req.Enabled != nil {
		p.Enabled = *req.Enabled
	}
	if enc != "" {
		p.APIKeyEnc = enc
		p.APIKeyHint = aiMaskKey(apiKey)
	} else if req.ClearKey {
		p.APIKeyEnc = ""
		p.APIKeyHint = ""
	}
	p.UpdatedAt = time.Now().Unix()
	if p.Type != typ {
		// Model identifiers are provider-specific; keep them only when the type is unchanged.
		p.Models = nil
	}
	c.ai.Version++
	err = c.persistAILocked()
	view := aiProviderViewOf(*p)
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"provider": view, "resourceVersion": ver})
}

func (c *Core) handleAIDeleteProvider(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ID string `json:"id"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	c.aiMu.Lock()
	idx := -1
	for i, p := range c.ai.Providers {
		if p.ID == req.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "模型服务不存在")
		return
	}
	c.ai.Providers = append(c.ai.Providers[:idx], c.ai.Providers[idx+1:]...)
	if strings.HasPrefix(c.ai.Settings.DefaultModel, req.ID+"/") {
		c.ai.Settings.DefaultModel = ""
	}
	for i := range c.ai.Sessions {
		if c.ai.Sessions[i].ProviderID == req.ID {
			c.ai.Sessions[i].ProviderID = ""
			c.ai.Sessions[i].Model = ""
		}
	}
	c.ai.Version++
	err := c.persistAILocked()
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"message": "deleted", "resourceVersion": ver})
}

func (c *Core) aiTestProvider(ctx context.Context, p *aiProvider) ([]aiModel, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return c.aiDiscoverModels(cctx, p)
}

func (c *Core) handleAITestProvider(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req aiProviderReq
	if err := httpx.Decode(r, 8192, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	p := aiProvider{}
	if req.ID != "" {
		c.aiMu.Lock()
		if existing := c.findAIProviderLocked(req.ID); existing != nil {
			p = *existing
		}
		c.aiMu.Unlock()
		if p.ID == "" {
			httpx.Err(w, http.StatusNotFound, "模型服务不存在")
			return
		}
	}
	if req.Name != "" || req.BaseURL != "" || req.Type != "" {
		name, typ, baseURL, apiMode, err := validateAIProviderInput(req.Name, req.Type, req.BaseURL, req.APIMode, req.Local)
		if err != nil {
			httpx.Err(w, http.StatusBadRequest, err.Error())
			return
		}
		p.Name, p.Type, p.BaseURL, p.APIMode, p.Local = name, typ, baseURL, apiMode, req.Local
	}
	if req.APIKey != "" {
		enc, err := auth.EncryptSecret(c.master, strings.TrimSpace(req.APIKey))
		if err != nil {
			httpx.Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		p.APIKeyEnc = enc
	}
	models, err := c.aiTestProvider(r.Context(), &p)
	if err != nil {
		httpx.Err(w, http.StatusBadGateway, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"ok": true, "models": len(models), "items": models})
}

func (c *Core) handleAISyncModels(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ID string `json:"id"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	c.aiMu.Lock()
	var snapshot aiProvider
	if p := c.findAIProviderLocked(req.ID); p != nil {
		snapshot = *p
		snapshot.Models = append([]aiModel(nil), p.Models...)
	}
	c.aiMu.Unlock()
	if snapshot.ID == "" {
		httpx.Err(w, http.StatusNotFound, "模型服务不存在")
		return
	}
	found, err := c.aiDiscoverModels(r.Context(), &snapshot)
	if err != nil {
		httpx.Err(w, http.StatusBadGateway, err.Error())
		return
	}
	c.aiMu.Lock()
	p := c.findAIProviderLocked(req.ID)
	if p == nil {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "模型服务不存在")
		return
	}
	old := map[string]aiModel{}
	for _, m := range p.Models {
		old[m.ID] = m
	}
	merged := make([]aiModel, 0, len(found))
	totalModels := 0
	for _, other := range c.ai.Providers {
		if other.ID != p.ID {
			totalModels += len(other.Models)
		}
	}
	for _, m := range found {
		if m.ID == "" {
			continue
		}
		if prev, ok := old[m.ID]; ok {
			if prev.Name != "" {
				m.Name = prev.Name
			}
			m.Enabled = prev.Enabled
			m.Default = prev.Default
			m.Reasoning = prev.Reasoning || m.Reasoning
			m.Vision = prev.Vision || m.Vision
			if prev.ContextWindow > 0 {
				m.ContextWindow = prev.ContextWindow
			}
		}
		if totalModels+len(merged) >= aiMaxModels {
			break
		}
		merged = append(merged, m)
	}
	if len(merged) > 0 && len(merged) <= len(found) {
		// keep any default flags unique
		hasDefault := false
		for i := range merged {
			if merged[i].Default {
				if hasDefault {
					merged[i].Default = false
				} else {
					hasDefault = true
				}
			}
		}
	}
	p.Models = merged
	p.UpdatedAt = time.Now().Unix()
	c.ai.Version++
	err = c.persistAILocked()
	view := aiProviderViewOf(*p)
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"provider": view, "count": len(view.Models), "resourceVersion": ver})
}

func (c *Core) handleAIModels(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.aiMu.Lock()
	type item struct {
		ProviderID    string `json:"providerId"`
		ProviderName  string `json:"providerName"`
		ProviderType  string `json:"providerType"`
		ProviderOK    bool   `json:"providerEnabled"`
		ID            string `json:"id"`
		Key           string `json:"key"`
		Name          string `json:"name,omitempty"`
		ContextWindow int    `json:"contextWindow,omitempty"`
		Enabled       bool   `json:"enabled"`
		Default       bool   `json:"default"`
		Reasoning     bool   `json:"reasoning"`
		Vision        bool   `json:"vision"`
	}
	items := make([]item, 0)
	for _, p := range c.ai.Providers {
		for _, m := range p.Models {
			items = append(items, item{p.ID, p.Name, p.Type, p.Enabled, m.ID, p.ID + "/" + m.ID, m.Name, m.ContextWindow, m.Enabled, m.Default, m.Reasoning, m.Vision})
		}
	}
	settings := c.ai.Settings
	ver := c.ai.Version
	c.aiMu.Unlock()
	httpx.OK(w, map[string]any{"items": items, "settings": settings, "resourceVersion": ver})
}

func (c *Core) handleAIUpdateModel(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ProviderID    string  `json:"providerId"`
		ModelID       string  `json:"modelId"`
		Enabled       *bool   `json:"enabled"`
		Default       *bool   `json:"default"`
		Name          *string `json:"name"`
		ContextWindow *int    `json:"contextWindow"`
		Reasoning     *bool   `json:"reasoning"`
		Vision        *bool   `json:"vision"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	c.aiMu.Lock()
	p := c.findAIProviderLocked(req.ProviderID)
	if p == nil {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "模型服务不存在")
		return
	}
	found := -1
	for i := range p.Models {
		if p.Models[i].ID == req.ModelID {
			found = i
			break
		}
	}
	if found < 0 {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "模型不存在")
		return
	}
	m := &p.Models[found]
	if req.Enabled != nil {
		m.Enabled = *req.Enabled
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if utf8.RuneCountInString(name) > 128 || aiHasControl(name) {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, "显示名称无效")
			return
		}
		m.Name = name
	}
	if req.ContextWindow != nil {
		cw := *req.ContextWindow
		if cw < 0 || cw > 10_000_000 {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, "上下文窗口数值无效")
			return
		}
		m.ContextWindow = cw
	}
	if req.Reasoning != nil {
		m.Reasoning = *req.Reasoning
	}
	if req.Vision != nil {
		m.Vision = *req.Vision
	}
	if req.Default != nil {
		if *req.Default {
			for pi := range c.ai.Providers {
				for mi := range c.ai.Providers[pi].Models {
					c.ai.Providers[pi].Models[mi].Default = false
				}
			}
			m.Default = true
			c.ai.Settings.DefaultModel = p.ID + "/" + m.ID
		} else {
			m.Default = false
			if c.ai.Settings.DefaultModel == p.ID+"/"+m.ID {
				c.ai.Settings.DefaultModel = ""
			}
		}
	}
	c.ai.Version++
	err := c.persistAILocked()
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"message": "updated", "resourceVersion": ver})
}

func (c *Core) handleAIDeleteModel(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ProviderID string `json:"providerId"`
		ModelID    string `json:"modelId"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	c.aiMu.Lock()
	p := c.findAIProviderLocked(req.ProviderID)
	if p == nil {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "模型服务不存在")
		return
	}
	idx := -1
	for i := range p.Models {
		if p.Models[i].ID == req.ModelID {
			idx = i
			break
		}
	}
	if idx < 0 {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "模型不存在")
		return
	}
	p.Models = append(p.Models[:idx], p.Models[idx+1:]...)
	if c.ai.Settings.DefaultModel == p.ID+"/"+req.ModelID {
		c.ai.Settings.DefaultModel = ""
	}
	c.ai.Version++
	err := c.persistAILocked()
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"message": "deleted", "resourceVersion": ver})
}

func (c *Core) handleAISettings(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.aiMu.Lock()
	settings := c.ai.Settings
	ver := c.ai.Version
	c.aiMu.Unlock()
	httpx.OK(w, map[string]any{"settings": settings, "resourceVersion": ver})
}

func (c *Core) handleAIUpdateSettings(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		DefaultModel string `json:"defaultModel"`
		ApprovalMode string `json:"approvalMode"`
		SystemPrompt string `json:"systemPrompt"`
		MaxSteps     int    `json:"maxSteps"`
	}
	if err := httpx.Decode(r, 32768, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	req.DefaultModel = strings.TrimSpace(req.DefaultModel)
	req.ApprovalMode = strings.ToLower(strings.TrimSpace(req.ApprovalMode))
	if req.ApprovalMode != "manual" && req.ApprovalMode != "auto" {
		httpx.Err(w, http.StatusBadRequest, "审批模式只能是 manual 或 auto")
		return
	}
	if req.MaxSteps < 1 || req.MaxSteps > 16 {
		httpx.Err(w, http.StatusBadRequest, "最大工具步数需在 1-16 之间")
		return
	}
	if utf8.RuneCountInString(req.SystemPrompt) > 4000 {
		httpx.Err(w, http.StatusBadRequest, "系统提示词最多 4000 个字符")
		return
	}
	c.aiMu.Lock()
	if req.DefaultModel != "" {
		if !c.aiModelKeyValidLocked(req.DefaultModel) {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, "默认模型不存在")
			return
		}
		for pi := range c.ai.Providers {
			for mi := range c.ai.Providers[pi].Models {
				c.ai.Providers[pi].Models[mi].Default = c.ai.Providers[pi].ID+"/"+c.ai.Providers[pi].Models[mi].ID == req.DefaultModel
			}
		}
	}
	c.ai.Settings.DefaultModel = req.DefaultModel
	c.ai.Settings.ApprovalMode = req.ApprovalMode
	if strings.TrimSpace(req.SystemPrompt) == "" {
		req.SystemPrompt = aiDefaultPrompt
	}
	c.ai.Settings.SystemPrompt = req.SystemPrompt
	c.ai.Settings.MaxSteps = req.MaxSteps
	c.ai.Version++
	err := c.persistAILocked()
	settings := c.ai.Settings
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"settings": settings, "resourceVersion": ver})
}

func (c *Core) aiModelKeyValidLocked(key string) bool {
	pid, mid, ok := strings.Cut(key, "/")
	if !ok {
		return false
	}
	p := c.findAIProviderLocked(pid)
	if p == nil {
		return false
	}
	for _, m := range p.Models {
		if m.ID == mid {
			return true
		}
	}
	return false
}

func (c *Core) aiResolveModelLocked(providerID, modelID, key string) (*aiProvider, aiModel, error) {
	if key != "" {
		pid, mid, ok := strings.Cut(key, "/")
		if !ok {
			return nil, aiModel{}, errors.New("模型标识格式应为 providerId/modelId")
		}
		providerID, modelID = pid, mid
	}
	if providerID != "" && modelID != "" {
		p := c.findAIProviderLocked(providerID)
		if p == nil {
			return nil, aiModel{}, errors.New("模型服务不存在")
		}
		if !p.Enabled {
			return nil, aiModel{}, errors.New("模型服务已停用")
		}
		for _, m := range p.Models {
			if m.ID == modelID {
				if !m.Enabled {
					return nil, aiModel{}, errors.New("模型已停用")
				}
				cp := *p
				cp.Models = nil
				return &cp, m, nil
			}
		}
		return nil, aiModel{}, errors.New("模型不存在")
	}
	key = c.ai.Settings.DefaultModel
	if key == "" {
		for _, p := range c.ai.Providers {
			if !p.Enabled {
				continue
			}
			for _, m := range p.Models {
				if m.Enabled && m.Default {
					key = p.ID + "/" + m.ID
				}
			}
		}
	}
	if key == "" {
		for _, p := range c.ai.Providers {
			if !p.Enabled {
				continue
			}
			for _, m := range p.Models {
				if m.Enabled {
					key = p.ID + "/" + m.ID
					break
				}
			}
			if key != "" {
				break
			}
		}
	}
	if key == "" {
		return nil, aiModel{}, errors.New("没有可用模型，请先在 AI 设置中添加服务、同步并启用模型")
	}
	pid, mid, _ := strings.Cut(key, "/")
	p := c.findAIProviderLocked(pid)
	if p == nil {
		return nil, aiModel{}, errors.New("默认模型的服务不存在")
	}
	for _, m := range p.Models {
		if m.ID == mid && m.Enabled {
			cp := *p
			cp.Models = nil
			return &cp, m, nil
		}
	}
	return nil, aiModel{}, errors.New("默认模型不存在或已停用")
}

// --- model calls --------------------------------------------------------------

type aiToolDef struct {
	Name        string
	Description string
	Schema      map[string]any
	Write       bool
}

type aiChatMessage struct {
	Role       string
	Content    string
	ToolCalls  []aiToolCall
	ToolCallID string
	Name       string
}

type aiChatResult struct {
	Content   string
	ToolCalls []aiToolCall
}

func aiToolSchemas(tools []aiToolDef) map[string]aiToolDef {
	out := make(map[string]aiToolDef, len(tools))
	for _, t := range tools {
		out[t.Name] = t
	}
	return out
}

func (c *Core) aiCallProvider(ctx context.Context, p *aiProvider, model string, msgs []aiChatMessage, tools []aiToolDef, sys string) (aiChatResult, error) {
	key, err := c.aiProviderSecret(p)
	if err != nil {
		return aiChatResult{}, errors.New("无法解密 API Key")
	}
	headers := aiProviderHeaders(p, key)
	switch p.Type {
	case "anthropic":
		return c.aiCallAnthropic(ctx, p, model, msgs, tools, sys, headers)
	case "gemini":
		return c.aiCallGemini(ctx, p, model, msgs, tools, sys, key)
	case "openai_compatible", "ollama":
		if p.APIMode == "responses" {
			return c.aiCallResponses(ctx, p, model, msgs, tools, sys, headers)
		}
		return c.aiCallChatCompletions(ctx, p, model, msgs, tools, sys, headers)
	default:
		return aiChatResult{}, errors.New("不支持的模型服务类型")
	}
}

func (c *Core) aiCallChatCompletions(ctx context.Context, p *aiProvider, model string, msgs []aiChatMessage, tools []aiToolDef, sys string, headers map[string]string) (aiChatResult, error) {
	type fnCall struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	type msg struct {
		Role       string   `json:"role"`
		Content    any      `json:"content"`
		ToolCalls  []fnCall `json:"tool_calls,omitempty"`
		ToolCallID string   `json:"tool_call_id,omitempty"`
		Name       string   `json:"name,omitempty"`
	}
	var messages []msg
	if sys != "" {
		messages = append(messages, msg{Role: "system", Content: sys})
	}
	for _, m := range msgs {
		item := msg{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID, Name: m.Name}
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			for _, tc := range m.ToolCalls {
				var fc fnCall
				fc.ID = tc.ID
				fc.Type = "function"
				fc.Function.Name = tc.Name
				fc.Function.Arguments = tc.Arguments
				item.ToolCalls = append(item.ToolCalls, fc)
			}
			if m.Content == "" {
				item.Content = ""
			}
		}
		messages = append(messages, item)
	}
	body := map[string]any{"model": model, "messages": messages}
	if len(tools) > 0 {
		tdefs := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			tdefs = append(tdefs, map[string]any{
				"type":     "function",
				"function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Schema},
			})
		}
		body["tools"] = tdefs
		body["tool_choice"] = "auto"
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content   string   `json:"content"`
				ToolCalls []fnCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	target := aiProviderAPIBase(p) + "/chat/completions"
	if err := c.aiJSONRequest(ctx, p.Local, http.MethodPost, target, headers, body, &out); err != nil {
		return aiChatResult{}, err
	}
	if len(out.Choices) == 0 {
		return aiChatResult{}, errors.New("模型服务未返回结果")
	}
	res := aiChatResult{Content: out.Choices[0].Message.Content}
	for _, tc := range out.Choices[0].Message.ToolCalls {
		id := tc.ID
		if id == "" {
			id = "call-" + auth.RandomToken(4)
		}
		res.ToolCalls = append(res.ToolCalls, aiToolCall{ID: id, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
	}
	return res, nil
}

func (c *Core) aiCallResponses(ctx context.Context, p *aiProvider, model string, msgs []aiChatMessage, tools []aiToolDef, sys string, headers map[string]string) (aiChatResult, error) {
	inputs := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			if m.Content != "" {
				inputs = append(inputs, map[string]any{"role": "assistant", "content": m.Content})
			}
			for _, tc := range m.ToolCalls {
				inputs = append(inputs, map[string]any{"type": "function_call", "call_id": tc.ID, "name": tc.Name, "arguments": tc.Arguments})
			}
		case "tool":
			inputs = append(inputs, map[string]any{"type": "function_call_output", "call_id": m.ToolCallID, "output": m.Content})
		default:
			inputs = append(inputs, map[string]any{"role": "user", "content": m.Content})
		}
	}
	body := map[string]any{"model": model, "input": inputs, "store": false}
	if sys != "" {
		body["instructions"] = sys
	}
	if len(tools) > 0 {
		tdefs := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			tdefs = append(tdefs, map[string]any{"type": "function", "name": t.Name, "description": t.Description, "parameters": t.Schema})
		}
		body["tools"] = tdefs
	}
	var out struct {
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"output"`
		OutputText string `json:"output_text"`
	}
	target := aiProviderAPIBase(p) + "/responses"
	if err := c.aiJSONRequest(ctx, p.Local, http.MethodPost, target, headers, body, &out); err != nil {
		return aiChatResult{}, err
	}
	res := aiChatResult{Content: out.OutputText}
	for _, item := range out.Output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				if part.Type == "output_text" || part.Type == "text" {
					if res.Content == "" {
						res.Content = part.Text
					} else {
						res.Content += part.Text
					}
				}
			}
		case "function_call":
			id := item.CallID
			if id == "" {
				id = "call-" + auth.RandomToken(4)
			}
			res.ToolCalls = append(res.ToolCalls, aiToolCall{ID: id, Name: item.Name, Arguments: item.Arguments})
		}
	}
	return res, nil
}

func (c *Core) aiCallAnthropic(ctx context.Context, p *aiProvider, model string, msgs []aiChatMessage, tools []aiToolDef, sys string, headers map[string]string) (aiChatResult, error) {
	type block = map[string]any
	var converted []map[string]any
	appendMsg := func(role string, content any) {
		if n := len(converted); n > 0 && converted[n-1]["role"] == role {
			prev, ok := converted[n-1]["content"].([]block)
			if !ok {
				prev = []block{{"type": "text", "text": fmt.Sprint(converted[n-1]["content"])}}
			}
			if cur, ok := content.([]block); ok {
				converted[n-1]["content"] = append(prev, cur...)
				return
			}
			if s, ok := content.(string); ok {
				converted[n-1]["content"] = append(prev, block{"type": "text", "text": s})
				return
			}
		}
		if s, ok := content.(string); ok {
			if role == "assistant" {
				converted = append(converted, map[string]any{"role": role, "content": s})
			} else {
				converted = append(converted, map[string]any{"role": role, "content": []block{{"type": "text", "text": s}}})
			}
			return
		}
		converted = append(converted, map[string]any{"role": role, "content": content})
	}
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			var blocks []block
			if m.Content != "" {
				blocks = append(blocks, block{"type": "text", "text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				var input any = map[string]any{}
				_ = json.Unmarshal([]byte(tc.Arguments), &input)
				blocks = append(blocks, block{"type": "tool_use", "id": tc.ID, "name": tc.Name, "input": input})
			}
			if len(blocks) == 0 {
				blocks = append(blocks, block{"type": "text", "text": ""})
			}
			appendMsg("assistant", blocks)
		case "tool":
			appendMsg("user", []block{{"type": "tool_result", "tool_use_id": m.ToolCallID, "content": m.Content}})
		default:
			appendMsg("user", m.Content)
		}
	}
	body := map[string]any{"model": model, "max_tokens": 4096, "messages": converted}
	if sys != "" {
		body["system"] = sys
	}
	if len(tools) > 0 {
		tdefs := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			tdefs = append(tdefs, map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Schema})
		}
		body["tools"] = tdefs
	}
	var out struct {
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	}
	target := aiProviderAPIBase(p) + "/messages"
	if err := c.aiJSONRequest(ctx, p.Local, http.MethodPost, target, headers, body, &out); err != nil {
		return aiChatResult{}, err
	}
	res := aiChatResult{}
	for _, b := range out.Content {
		switch b.Type {
		case "text":
			res.Content += b.Text
		case "tool_use":
			id := b.ID
			if id == "" {
				id = "call-" + auth.RandomToken(4)
			}
			args := string(b.Input)
			if args == "" {
				args = "{}"
			}
			res.ToolCalls = append(res.ToolCalls, aiToolCall{ID: id, Name: b.Name, Arguments: args})
		}
	}
	return res, nil
}

func (c *Core) aiCallGemini(ctx context.Context, p *aiProvider, model string, msgs []aiChatMessage, tools []aiToolDef, sys string, key string) (aiChatResult, error) {
	var contents []map[string]any
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			parts := make([]map[string]any, 0, 1+len(m.ToolCalls))
			if m.Content != "" {
				parts = append(parts, map[string]any{"text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				var args any = map[string]any{}
				_ = json.Unmarshal([]byte(tc.Arguments), &args)
				parts = append(parts, map[string]any{"functionCall": map[string]any{"name": tc.Name, "args": args}})
			}
			if len(parts) > 0 {
				contents = append(contents, map[string]any{"role": "model", "parts": parts})
			}
		case "tool":
			contents = append(contents, map[string]any{"role": "user", "parts": []map[string]any{{
				"functionResponse": map[string]any{"name": m.Name, "response": map[string]any{"result": m.Content}},
			}}})
		default:
			contents = append(contents, map[string]any{"role": "user", "parts": []map[string]any{{"text": m.Content}}})
		}
	}
	body := map[string]any{"contents": contents}
	if sys != "" {
		body["systemInstruction"] = map[string]any{"parts": []map[string]any{{"text": sys}}}
	}
	if len(tools) > 0 {
		defs := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			defs = append(defs, map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Schema})
		}
		body["tools"] = []map[string]any{{"functionDeclarations": defs}}
	}
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text         string `json:"text"`
					FunctionCall *struct {
						Name string          `json:"name"`
						Args json.RawMessage `json:"args"`
					} `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	target := aiProviderAPIBase(p) + "/models/" + url.PathEscape(model) + ":generateContent?key=" + url.QueryEscape(key)
	if err := c.aiJSONRequest(ctx, p.Local, http.MethodPost, target, nil, body, &out); err != nil {
		return aiChatResult{}, err
	}
	res := aiChatResult{}
	for _, cand := range out.Candidates {
		for _, part := range cand.Content.Parts {
			if part.Text != "" {
				res.Content += part.Text
			}
			if part.FunctionCall != nil {
				args := string(part.FunctionCall.Args)
				if args == "" {
					args = "{}"
				}
				res.ToolCalls = append(res.ToolCalls, aiToolCall{ID: "gm-" + auth.RandomToken(6), Name: part.FunctionCall.Name, Arguments: args})
			}
		}
	}
	return res, nil
}

// --- tools --------------------------------------------------------------------

func (c *Core) aiTools() []aiToolDef {
	empty := map[string]any{"type": "object", "properties": map[string]any{}}
	return []aiToolDef{
		{Name: "host_status", Description: "读取主机 CPU、内存、磁盘、网络和运行时间等实时状态。", Schema: empty},
		{Name: "process_list", Description: "列出当前运行的进程。", Schema: empty},
		{Name: "services_list", Description: "列出 systemd 服务及状态。", Schema: empty},
		{Name: "listening_ports", Description: "列出监听端口和可用防火墙后端。", Schema: empty},
		{Name: "containers_list", Description: "列出 Docker 容器。", Schema: empty},
		{Name: "cron_list", Description: "列出计划任务。", Schema: empty},
		{Name: "backups_list", Description: "列出备份。", Schema: empty},
		{Name: "cluster_hosts", Description: "列出集群节点与在线状态、资源摘要。", Schema: empty},
		{Name: "files_list", Description: "列出允许根目录内的目录内容。", Schema: map[string]any{
			"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string", "description": "绝对目录路径，默认 /"}}, "required": []string{},
		}},
		{Name: "process_kill", Description: "向指定 PID 发送 TERM 或 KILL 信号（需要管理员确认）。", Write: true, Schema: map[string]any{
			"type": "object", "properties": map[string]any{
				"pid":    map[string]any{"type": "integer", "description": "进程 PID"},
				"signal": map[string]any{"type": "string", "enum": []string{"TERM", "KILL", "HUP", "INT"}, "default": "TERM"},
			}, "required": []string{"pid"},
		}},
		{Name: "service_action", Description: "启停或重启 systemd 服务：start/stop/restart/reload/enable/disable（需要管理员确认）。", Write: true, Schema: map[string]any{
			"type": "object", "properties": map[string]any{
				"name":   map[string]any{"type": "string", "description": "服务名称"},
				"action": map[string]any{"type": "string", "enum": []string{"start", "stop", "restart", "reload", "enable", "disable"}},
			}, "required": []string{"name", "action"},
		}},
		{Name: "firewall_rule", Description: "添加防火墙规则：允许或拒绝 TCP/UDP 端口（需要管理员确认）。", Write: true, Schema: map[string]any{
			"type": "object", "properties": map[string]any{
				"port":     map[string]any{"type": "integer", "description": "1-65535"},
				"protocol": map[string]any{"type": "string", "enum": []string{"tcp", "udp"}, "default": "tcp"},
				"action":   map[string]any{"type": "string", "enum": []string{"allow", "deny"}, "default": "allow"},
			}, "required": []string{"port", "action"},
		}},
	}
}

func (c *Core) aiExecuteTool(ctx context.Context, name string, args map[string]any) (string, error) {
	var method, path string
	var body any
	switch name {
	case "host_status":
		method, path = http.MethodGet, "/api/v2/hosts/monitor"
	case "process_list", "processes_list":
		method, path = http.MethodGet, "/api/v2/processes"
	case "services_list":
		method, path = http.MethodGet, "/api/v2/services"
	case "listening_ports", "firewall_ports":
		method, path = http.MethodGet, "/api/v2/firewall/ports"
	case "containers_list":
		method, path = http.MethodGet, "/api/v2/containers"
	case "cron_list":
		method, path = http.MethodGet, "/api/v2/cronjobs"
	case "backups_list":
		method, path = http.MethodGet, "/api/v2/backups"
	case "files_list":
		p := "/"
		if v, ok := args["path"].(string); ok && strings.TrimSpace(v) != "" {
			p = strings.TrimSpace(v)
		}
		method, path = http.MethodGet, "/api/v2/files/list?path="+url.QueryEscape(p)
	case "cluster_hosts":
		items, _, _, _ := c.clusterHostsSnapshot(ctx, false)
		out := make([]map[string]any, 0, len(items))
		for _, h := range items {
			out = append(out, map[string]any{
				"id": h.ID, "name": h.Name, "url": h.URL, "status": h.Status, "latencyMs": h.LatencyMs,
				"cpuPercent": h.Telemetry.CPUPercent, "memUsed": h.Telemetry.MemUsed, "memTotal": h.Telemetry.MemTotal,
				"diskUsed": h.Telemetry.DiskUsed, "diskTotal": h.Telemetry.DiskTotal, "os": h.Telemetry.OS,
			})
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		return c.aiScrubToolOutput(string(b)), nil
	case "process_kill":
		pid, _ := args["pid"].(float64)
		sig, _ := args["signal"].(string)
		if pid <= 1 {
			return "", errors.New("pid 必须大于 1")
		}
		if sig == "" {
			sig = "TERM"
		}
		method, path = http.MethodPost, "/api/v2/processes/kill"
		body = map[string]any{"pid": int(pid), "signal": sig}
	case "service_action":
		svc, _ := args["name"].(string)
		action, _ := args["action"].(string)
		if strings.TrimSpace(svc) == "" || strings.TrimSpace(action) == "" {
			return "", errors.New("service_action 需要 name 与 action")
		}
		method, path = http.MethodPost, "/api/v2/services/action"
		body = map[string]any{"name": svc, "action": action}
	case "firewall_rule":
		port, _ := args["port"].(float64)
		proto, _ := args["protocol"].(string)
		action, _ := args["action"].(string)
		if port < 1 || port > 65535 {
			return "", errors.New("port 必须在 1-65535 之间")
		}
		if proto == "" {
			proto = "tcp"
		}
		if action == "" {
			action = "allow"
		}
		method, path = http.MethodPost, "/api/v2/firewall/rule"
		body = map[string]any{"port": int(port), "protocol": proto, "action": action}
	default:
		return "", fmt.Errorf("未知工具: %s", name)
	}
	data, err := c.agentCall(method, path, body)
	if err != nil {
		return "", err
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return c.aiTruncate(aiScrub(string(data), "")), nil
	}
	b, _ := json.MarshalIndent(raw, "", "  ")
	return c.aiTruncate(c.aiScrubToolOutput(string(b))), nil
}

var aiRedactProcessor = func(s string) string { return s }

func (c *Core) aiScrubToolOutput(s string) string {
	return aiRedactProcessor(s)
}

func (c *Core) aiTruncate(s string) string {
	const max = 60000
	if len(s) > max {
		return s[:max] + "\n…（已截断）"
	}
	return s
}

func aiIsWriteAutoAllowed(name string, args map[string]any) bool {
	if name == "service_action" {
		act, _ := args["action"].(string)
		return act == "start" || act == "restart" || act == "reload" || act == "enable"
	}
	if name == "firewall_rule" {
		act, _ := args["action"].(string)
		return act == "allow"
	}
	return false
}

// --- sessions & chat ----------------------------------------------------------

func (c *Core) findAISessionLocked(id string) *aiSession {
	for i := range c.ai.Sessions {
		if c.ai.Sessions[i].ID == id {
			return &c.ai.Sessions[i]
		}
	}
	return nil
}

type aiSessionSummary struct {
	ID               string `json:"id"`
	Title            string `json:"title"`
	Status           string `json:"status"`
	Pinned           bool   `json:"pinned"`
	ProviderID       string `json:"providerId,omitempty"`
	Model            string `json:"model,omitempty"`
	ApprovalMode     string `json:"approvalMode,omitempty"`
	CreatedAt        int64  `json:"createdAt"`
	UpdatedAt        int64  `json:"updatedAt"`
	MessageCount     int    `json:"messageCount"`
	LastMessage      string `json:"lastMessage,omitempty"`
	PendingApprovals int    `json:"pendingApprovals"`
}

func aiSessionSummaryOf(s aiSession) aiSessionSummary {
	sum := aiSessionSummary{
		ID: s.ID, Title: s.Title, Status: s.Status, Pinned: s.Pinned, ProviderID: s.ProviderID, Model: s.Model,
		ApprovalMode: s.ApprovalMode, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt, MessageCount: len(s.Messages),
	}
	for _, m := range s.Messages {
		if m.Content != "" {
			txt := strings.TrimSpace(strings.ReplaceAll(m.Content, "\n", " "))
			if len([]rune(txt)) > 80 {
				txt = string([]rune(txt)[:80]) + "…"
			}
			sum.LastMessage = txt
		}
	}
	for _, a := range s.Approvals {
		if a.Status == "pending" {
			sum.PendingApprovals++
		}
	}
	return sum
}

func (c *Core) handleAISessions(w http.ResponseWriter, r *http.Request, actx *authContext) {
	archived := r.URL.Query().Get("archived") == "1"
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	c.aiMu.Lock()
	items := make([]aiSessionSummary, 0, len(c.ai.Sessions))
	for _, s := range c.ai.Sessions {
		if (s.Status == "archived") != archived {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.Title), q) && !strings.Contains(strings.ToLower(aiSessionSummaryOf(s).LastMessage), q) {
			continue
		}
		items = append(items, aiSessionSummaryOf(s))
	}
	ver := c.ai.Version
	c.aiMu.Unlock()
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			swap := false
			if items[j].Pinned != items[i].Pinned {
				swap = items[j].Pinned
			} else {
				swap = items[j].UpdatedAt > items[i].UpdatedAt
			}
			if swap {
				items[i], items[j] = items[j], items[i]
			}
		}
	}
	httpx.OK(w, map[string]any{"items": items, "resourceVersion": ver})
}

func (c *Core) handleAICreateSession(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ProviderID string `json:"providerId"`
		Model      string `json:"model"`
		Title      string `json:"title"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
			return
		}
	}
	now := time.Now().Unix()
	c.aiMu.Lock()
	if len(c.ai.Sessions) >= aiMaxSessions {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusBadRequest, fmt.Sprintf("最多保留 %d 个会话", aiMaxSessions))
		return
	}
	providerID, modelID := req.ProviderID, req.Model
	if providerID != "" && modelID != "" {
		if _, _, err := c.aiResolveModelLocked(providerID, modelID, ""); err != nil {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, err.Error())
			return
		}
	} else if c.ai.Settings.DefaultModel != "" {
		if pid, mid, ok := strings.Cut(c.ai.Settings.DefaultModel, "/"); ok {
			providerID, modelID = pid, mid
		}
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "新会话"
	}
	s := aiSession{
		ID: "sess-" + auth.RandomToken(8), Title: title, Status: "active", ProviderID: providerID, Model: modelID,
		ApprovalMode: c.ai.Settings.ApprovalMode, CreatedAt: now, UpdatedAt: now,
	}
	c.ai.Sessions = append(c.ai.Sessions, s)
	c.ai.Version++
	err := c.persistAILocked()
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"session": s, "resourceVersion": ver})
}

func (c *Core) handleAISessionDetail(w http.ResponseWriter, r *http.Request, actx *authContext) {
	id := r.URL.Query().Get("id")
	c.aiMu.Lock()
	s := c.findAISessionLocked(id)
	if s == nil {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "会话不存在")
		return
	}
	cp := *s
	cp.Messages = append([]aiMessage(nil), s.Messages...)
	cp.Approvals = append([]aiApproval(nil), s.Approvals...)
	c.aiMu.Unlock()
	httpx.OK(w, map[string]any{"session": cp})
}

func (c *Core) handleAIUpdateSession(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ID           string `json:"id"`
		Title        string `json:"title"`
		Status       string `json:"status"`
		Pinned       *bool  `json:"pinned"`
		ProviderID   string `json:"providerId"`
		Model        string `json:"model"`
		ApprovalMode string `json:"approvalMode"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	c.aiMu.Lock()
	s := c.findAISessionLocked(req.ID)
	if s == nil {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "会话不存在")
		return
	}
	if strings.TrimSpace(req.Title) != "" {
		title := strings.TrimSpace(req.Title)
		if utf8.RuneCountInString(title) > 80 || aiHasControl(title) {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, "会话标题无效")
			return
		}
		s.Title = title
	}
	if req.Status == "active" || req.Status == "archived" {
		s.Status = req.Status
	}
	if req.Pinned != nil {
		s.Pinned = *req.Pinned
	}
	if req.ProviderID != "" && req.Model != "" {
		if _, _, err := c.aiResolveModelLocked(req.ProviderID, req.Model, ""); err != nil {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, err.Error())
			return
		}
		s.ProviderID, s.Model = req.ProviderID, req.Model
	}
	if req.ApprovalMode != "" {
		if req.ApprovalMode != "manual" && req.ApprovalMode != "auto" {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, "审批模式只能是 manual 或 auto")
			return
		}
		s.ApprovalMode = req.ApprovalMode
	}
	s.UpdatedAt = time.Now().Unix()
	c.ai.Version++
	err := c.persistAILocked()
	cp := *s
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"session": cp, "resourceVersion": ver})
}

func (c *Core) handleAIDeleteSession(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ID string `json:"id"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	c.aiMu.Lock()
	idx := -1
	for i := range c.ai.Sessions {
		if c.ai.Sessions[i].ID == req.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "会话不存在")
		return
	}
	c.ai.Sessions = append(c.ai.Sessions[:idx], c.ai.Sessions[idx+1:]...)
	c.ai.Version++
	err := c.persistAILocked()
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"message": "deleted", "resourceVersion": ver})
}

func (c *Core) aiRecordInvocation(inv aiInvocation) {
	c.aiMu.Lock()
	if len(c.ai.Invocations) >= aiMaxInvocations {
		c.ai.Invocations = c.ai.Invocations[len(c.ai.Invocations)-aiMaxInvocations+1:]
	}
	c.ai.Invocations = append(c.ai.Invocations, inv)
	_ = c.persistAILocked()
	c.aiMu.Unlock()
}

func (c *Core) handleAIInvocations(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.aiMu.Lock()
	items := append([]aiInvocation(nil), c.ai.Invocations...)
	c.aiMu.Unlock()
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	httpx.OK(w, map[string]any{"items": items})
}

func (c *Core) aiSessionMessagesLocked(s *aiSession, budget int) []aiChatMessage {
	if len(s.Messages) == 0 {
		return nil
	}
	// Group messages into turns starting at each user message so tool calls and
	// their results are included or dropped together.
	var turns [][]aiMessage
	var cur []aiMessage
	for _, m := range s.Messages {
		if m.Role == "user" {
			if len(cur) > 0 {
				turns = append(turns, cur)
			}
			cur = []aiMessage{m}
			continue
		}
		cur = append(cur, m)
	}
	if len(cur) > 0 {
		turns = append(turns, cur)
	}
	const maxChars = 28000
	maxMsgs := budget
	if maxMsgs <= 0 {
		maxMsgs = 60
	}
	var chosen [][]aiMessage
	totalChars, totalMsgs := 0, 0
	for i := len(turns) - 1; i >= 0; i-- {
		tChars, tMsgs := 0, 0
		for _, m := range turns[i] {
			tChars += utf8.RuneCountInString(m.Content)
			tMsgs++
		}
		if len(chosen) > 0 && (totalChars+tChars > maxChars || totalMsgs+tMsgs > maxMsgs) {
			break
		}
		chosen = append([][]aiMessage{turns[i]}, chosen...)
		totalChars += tChars
		totalMsgs += tMsgs
	}
	trunc := func(role, content string) string {
		limit := 4000
		switch role {
		case "user":
			limit = 6000
		case "assistant":
			limit = 4000
		case "tool":
			limit = 3500
		}
		r := []rune(content)
		if len(r) > limit {
			return string(r[:limit]) + fmt.Sprintf("\n…（上下文已压缩，原文 %d 字符）", len(r))
		}
		return content
	}
	out := make([]aiChatMessage, 0, totalMsgs)
	for _, turn := range chosen {
		for _, m := range turn {
			tc := m.ToolCalls
			if len(tc) > 0 {
				cp := make([]aiToolCall, len(tc))
				copy(cp, tc)
				for i := range cp {
					if r := []rune(cp[i].Arguments); len(r) > 600 {
						cp[i].Arguments = string(r[:600]) + "…"
					}
				}
				tc = cp
			}
			out = append(out, aiChatMessage{Role: m.Role, Content: trunc(m.Role, m.Content), ToolCalls: tc, ToolCallID: m.ToolCallID, Name: m.Name})
		}
	}
	return out
}

func (c *Core) aiHasPendingLocked(s *aiSession) bool {
	for _, a := range s.Approvals {
		if a.Status == "pending" {
			return true
		}
	}
	return false
}

// aiRunLoop drives model calls and tool execution for a session.
func (c *Core) aiRunLoop(sessionID string) error {
	return c.aiRunLoopEvents(context.Background(), sessionID, nil)
}

func (c *Core) aiRunLoopEvents(ctx context.Context, sessionID string, emit func(string, any)) error {
	c.aiRunMu.Lock()
	defer c.aiRunMu.Unlock()
	fire := func(event string, data any) {
		if emit != nil {
			emit(event, data)
		}
	}

	for step := 0; step < 20; step++ {
		c.aiMu.Lock()
		s := c.findAISessionLocked(sessionID)
		if s == nil {
			c.aiMu.Unlock()
			return errors.New("会话不存在")
		}
		if c.aiHasPendingLocked(s) {
			c.aiMu.Unlock()
			return nil
		}
		providerID, modelID := s.ProviderID, s.Model
		if providerID != "" && modelID != "" {
			if _, _, err := c.aiResolveModelLocked(providerID, modelID, ""); err != nil {
				providerID, modelID = "", ""
			}
		}
		p, m, err := c.aiResolveModelLocked(providerID, modelID, "")
		if err != nil {
			c.aiMu.Unlock()
			return err
		}
		sys := c.ai.Settings.SystemPrompt
		maxSteps := c.ai.Settings.MaxSteps
		approvalMode := s.ApprovalMode
		if approvalMode == "" {
			approvalMode = c.ai.Settings.ApprovalMode
		}
		msgs := c.aiSessionMessagesLocked(s, 60)
		c.aiMu.Unlock()
		fire("status", map[string]any{"phase": "thinking", "step": step, "model": m.ID})

		if step >= maxSteps {
			c.aiMu.Lock()
			s = c.findAISessionLocked(sessionID)
			if s != nil {
				c.aiAppendMessageLocked(s, aiMessage{Role: "assistant", Content: "已达到最大工具调用步数，已停止本轮处理。", Error: "max steps exceeded", Model: m.ID})
				_ = c.persistAILocked()
			}
			c.aiMu.Unlock()
			return nil
		}

		start := time.Now()
		result, callErr := c.aiCallProviderRetry(ctx, p, m.ID, msgs, c.aiTools(), sys, func(attempt int, err error) {
			fire("retry", map[string]any{"attempt": attempt, "error": err.Error()})
		})
		dur := time.Since(start).Milliseconds()
		if callErr != nil {
			key, _ := c.aiProviderSecret(p)
			safe := aiScrub(callErr.Error(), key)
			c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "chat", Model: p.ID + "/" + m.ID, Status: "error", DurationMs: dur, Detail: c.aiTruncate(safe)})
			c.aiMu.Lock()
			s = c.findAISessionLocked(sessionID)
			if s != nil {
				c.aiAppendMessageLocked(s, aiMessage{Role: "assistant", Content: "模型调用失败：" + safe, Error: safe, Model: m.ID})
				s.UpdatedAt = time.Now().Unix()
				_ = c.persistAILocked()
			}
			c.aiMu.Unlock()
			fire("error", map[string]any{"message": safe})
			return errors.New(safe)
		}

		key, _ := c.aiProviderSecret(p)
		content := aiScrub(result.Content, key)
		c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "chat", Model: p.ID + "/" + m.ID, Status: "ok", DurationMs: dur})
		aiEmitContentDeltas(content, fire)

		if len(result.ToolCalls) == 0 {
			c.aiMu.Lock()
			s = c.findAISessionLocked(sessionID)
			var msg aiMessage
			if s != nil {
				msg = aiMessage{Role: "assistant", Content: content, Model: m.ID}
				c.aiAppendMessageLocked(s, msg)
				msg = s.Messages[len(s.Messages)-1]
				s.UpdatedAt = time.Now().Unix()
				_ = c.persistAILocked()
			}
			c.aiMu.Unlock()
			fire("message", map[string]any{"id": msg.ID, "role": "assistant", "content": content, "model": m.ID})
			return nil
		}

		type toolOutcome struct {
			call    aiToolCall
			content string
			pending bool
			auto    bool
		}
		toolDefs := aiToolSchemas(c.aiTools())
		var outcomes []toolOutcome
		for _, tc := range result.ToolCalls {
			def, ok := toolDefs[tc.Name]
			if !ok {
				outcomes = append(outcomes, toolOutcome{call: tc, content: "未知工具: " + tc.Name})
				continue
			}
			args := map[string]any{}
			if strings.TrimSpace(tc.Arguments) != "" {
				if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
					outcomes = append(outcomes, toolOutcome{call: tc, content: "工具参数不是合法 JSON: " + err.Error()})
					continue
				}
			}
			if def.Write {
				fire("tool_call", map[string]any{"id": tc.ID, "name": tc.Name, "arguments": tc.Arguments, "write": true})
				if approvalMode == "auto" && aiIsWriteAutoAllowed(tc.Name, args) {
					outcomes = append(outcomes, toolOutcome{call: tc, content: "", auto: true})
				} else {
					outcomes = append(outcomes, toolOutcome{call: tc, pending: true})
				}
				continue
			}
			fire("tool_call", map[string]any{"id": tc.ID, "name": tc.Name, "arguments": tc.Arguments, "write": false})
			start := time.Now()
			text, err := c.aiExecuteTool(ctx, tc.Name, args)
			status := "ok"
			if err != nil {
				text = "工具执行失败: " + err.Error()
				status = "error"
			}
			c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "tool", Name: tc.Name, Status: status, DurationMs: time.Since(start).Milliseconds()})
			safeText := aiScrub(c.aiTruncate(text), key)
			fire("tool_result", map[string]any{"id": tc.ID, "name": tc.Name, "status": status, "content": aiPreview(safeText, 1200)})
			outcomes = append(outcomes, toolOutcome{call: tc, content: safeText})
		}

		for i := range outcomes {
			if !outcomes[i].auto {
				continue
			}
			args := map[string]any{}
			_ = json.Unmarshal([]byte(outcomes[i].call.Arguments), &args)
			start := time.Now()
			text, err := c.aiExecuteTool(ctx, outcomes[i].call.Name, args)
			status := "ok"
			if err != nil {
				text = "工具执行失败: " + err.Error()
				status = "error"
			}
			c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "tool", Name: outcomes[i].call.Name, Status: status, DurationMs: time.Since(start).Milliseconds()})
			outcomes[i].content = aiScrub(c.aiTruncate(text), key)
			fire("tool_result", map[string]any{"id": outcomes[i].call.ID, "name": outcomes[i].call.Name, "status": status, "content": aiPreview(outcomes[i].content, 1200)})
			outcomes[i].auto = false
		}

		c.aiMu.Lock()
		s = c.findAISessionLocked(sessionID)
		if s == nil {
			c.aiMu.Unlock()
			return errors.New("会话不存在")
		}
		c.aiAppendMessageLocked(s, aiMessage{Role: "assistant", Content: content, ToolCalls: result.ToolCalls, Model: m.ID})
		pendingNow := false
		var newApprovals []aiApproval
		for _, out := range outcomes {
			if out.pending {
				ap := aiApproval{CallID: out.call.ID, Name: out.call.Name, Arguments: out.call.Arguments, Status: "pending", CreatedAt: time.Now().Unix()}
				s.Approvals = append(s.Approvals, ap)
				newApprovals = append(newApprovals, ap)
				pendingNow = true
				continue
			}
			c.aiAppendMessageLocked(s, aiMessage{Role: "tool", Content: out.content, ToolCallID: out.call.ID, Name: out.call.Name})
		}
		s.UpdatedAt = time.Now().Unix()
		err = c.persistAILocked()
		c.aiMu.Unlock()
		if err != nil {
			return err
		}
		for _, ap := range newApprovals {
			fire("approval", map[string]any{"callId": ap.CallID, "name": ap.Name, "arguments": ap.Arguments})
		}
		if pendingNow {
			return nil
		}
	}
	return nil
}

func (c *Core) aiAppendMessageLocked(s *aiSession, m aiMessage) {
	if m.ID == "" {
		m.ID = "msg-" + auth.RandomToken(8)
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().Unix()
	}
	s.Messages = append(s.Messages, m)
	if len(s.Messages) > aiMaxMessages {
		s.Messages = s.Messages[len(s.Messages)-aiMaxMessages:]
	}
}

func (c *Core) handleAIChat(w http.ResponseWriter, r *http.Request, actx *authContext) {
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
	req.Message = strings.TrimSpace(req.Message)
	if req.Message == "" {
		httpx.Err(w, http.StatusBadRequest, "消息不能为空")
		return
	}
	if len(req.Message) > 16000 {
		httpx.Err(w, http.StatusBadRequest, "单条消息最多 16000 字节")
		return
	}
	created := false
	c.aiMu.Lock()
	s := c.findAISessionLocked(req.SessionID)
	if s == nil {
		if len(c.ai.Sessions) >= aiMaxSessions {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, fmt.Sprintf("最多保留 %d 个会话", aiMaxSessions))
			return
		}
		now := time.Now().Unix()
		title := req.Message
		if r := []rune(title); len(r) > 28 {
			title = string(r[:28]) + "…"
		}
		title = strings.ReplaceAll(title, "\n", " ")
		c.ai.Sessions = append(c.ai.Sessions, aiSession{
			ID: "sess-" + auth.RandomToken(8), Title: title, Status: "active",
			ApprovalMode: c.ai.Settings.ApprovalMode, CreatedAt: now, UpdatedAt: now,
		})
		s = &c.ai.Sessions[len(c.ai.Sessions)-1]
		created = true
	}
	if req.ProviderID != "" && req.Model != "" {
		if _, _, err := c.aiResolveModelLocked(req.ProviderID, req.Model, ""); err != nil {
			c.aiMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, err.Error())
			return
		}
		s.ProviderID, s.Model = req.ProviderID, req.Model
	}
	if req.ApprovalMode == "manual" || req.ApprovalMode == "auto" {
		s.ApprovalMode = req.ApprovalMode
	}
	if c.aiHasPendingLocked(s) {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusConflict, "当前会话有待审批的工具调用，请先批准或拒绝")
		return
	}
	if s.Title == "" || s.Title == "新会话" {
		title := req.Message
		if r := []rune(title); len(r) > 28 {
			title = string(r[:28]) + "…"
		}
		s.Title = strings.ReplaceAll(title, "\n", " ")
	}
	c.aiAppendMessageLocked(s, aiMessage{Role: "user", Content: req.Message})
	s.UpdatedAt = time.Now().Unix()
	c.ai.Version++
	_ = c.persistAILocked()
	sessionID := s.ID
	c.aiMu.Unlock()
	_ = created

	if err := c.aiRunLoop(sessionID); err != nil {
		httpx.Err(w, http.StatusBadGateway, err.Error())
		return
	}
	c.aiMu.Lock()
	s = c.findAISessionLocked(sessionID)
	cp := aiSession{}
	if s != nil {
		cp = *s
		cp.Messages = append([]aiMessage(nil), s.Messages...)
		cp.Approvals = append([]aiApproval(nil), s.Approvals...)
	}
	ver := c.ai.Version
	c.aiMu.Unlock()
	httpx.OK(w, map[string]any{"session": cp, "resourceVersion": ver})
}

func (c *Core) handleAIApprovalAction(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		SessionID string `json:"sessionId"`
		CallID    string `json:"callId"`
		Approve   bool   `json:"approve"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	c.aiMu.Lock()
	s := c.findAISessionLocked(req.SessionID)
	if s == nil {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "会话不存在")
		return
	}
	idx := -1
	for i := range s.Approvals {
		if s.Approvals[i].CallID == req.CallID {
			idx = i
			break
		}
	}
	if idx < 0 {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "审批记录不存在")
		return
	}
	if s.Approvals[idx].Status != "pending" {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusConflict, "该工具调用已处理")
		return
	}
	ap := s.Approvals[idx]
	c.aiMu.Unlock()

	text := ""
	if req.Approve {
		args := map[string]any{}
		if strings.TrimSpace(ap.Arguments) != "" {
			_ = json.Unmarshal([]byte(ap.Arguments), &args)
		}
		start := time.Now()
		res, err := c.aiExecuteTool(r.Context(), ap.Name, args)
		status := "ok"
		if err != nil {
			text = "工具执行失败: " + err.Error()
			status = "error"
		} else {
			text = res
		}
		c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "tool", Name: ap.Name, Status: status, DurationMs: time.Since(start).Milliseconds()})
	} else {
		text = "管理员已拒绝该工具调用。"
	}

	c.aiMu.Lock()
	s = c.findAISessionLocked(req.SessionID)
	if s == nil {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "会话不存在")
		return
	}
	for i := range s.Approvals {
		if s.Approvals[i].CallID == req.CallID {
			if req.Approve {
				s.Approvals[i].Status = "approved"
			} else {
				s.Approvals[i].Status = "rejected"
			}
			s.Approvals[i].Result = c.aiTruncate(text)
			s.Approvals[i].ResolvedAt = time.Now().Unix()
			break
		}
	}
	c.aiAppendMessageLocked(s, aiMessage{Role: "tool", Content: text, ToolCallID: ap.CallID, Name: ap.Name})
	s.UpdatedAt = time.Now().Unix()
	c.ai.Version++
	_ = c.persistAILocked()
	c.aiMu.Unlock()

	if err := c.aiRunLoop(req.SessionID); err != nil {
		httpx.Err(w, http.StatusBadGateway, err.Error())
		return
	}
	c.aiMu.Lock()
	s = c.findAISessionLocked(req.SessionID)
	cp := aiSession{}
	if s != nil {
		cp = *s
		cp.Messages = append([]aiMessage(nil), s.Messages...)
		cp.Approvals = append([]aiApproval(nil), s.Approvals...)
	}
	ver := c.ai.Version
	c.aiMu.Unlock()
	httpx.OK(w, map[string]any{"session": cp, "resourceVersion": ver})
}

// --- gateway ------------------------------------------------------------------

func (c *Core) handleAIGatewayModels(w http.ResponseWriter, r *http.Request, actx *authContext) {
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
	c.aiMu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

type gatewayContentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type gatewayMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	Name    string          `json:"name"`
}

func gatewayContentText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []gatewayContentPart
	if err := json.Unmarshal(raw, &parts); err == nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Text != "" {
				b.WriteString(p.Text)
			}
		}
		return b.String()
	}
	return string(raw)
}

func (c *Core) handleAIGatewayChat(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		Model       string           `json:"model"`
		Messages    []gatewayMessage `json:"messages"`
		Stream      bool             `json:"stream"`
		Temperature *float64         `json:"temperature"`
		MaxTokens   int              `json:"max_tokens"`
	}
	if err := httpx.Decode(r, 1<<20, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if len(req.Messages) == 0 {
		httpx.Err(w, http.StatusBadRequest, "messages 不能为空")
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
		default:
			msgs = append(msgs, aiChatMessage{Role: "user", Content: "[" + role + "] " + content})
		}
	}
	sys := strings.Join(sysParts, "\n\n")

	c.aiMu.Lock()
	providerID, modelID := "", ""
	model := strings.TrimSpace(req.Model)
	if model != "" {
		if pid, mid, ok := strings.Cut(model, "/"); ok {
			providerID, modelID = pid, mid
		} else {
			for _, p := range c.ai.Providers {
				if !p.Enabled {
					continue
				}
				for _, m := range p.Models {
					if m.Enabled && m.ID == model {
						if providerID != "" {
							c.aiMu.Unlock()
							httpx.Err(w, http.StatusBadRequest, "模型名在多个服务中重复，请使用 providerId/modelId 格式")
							return
						}
						providerID, modelID = p.ID, m.ID
					}
				}
			}
		}
	}
	p, m, err := c.aiResolveModelLocked(providerID, modelID, "")
	if err != nil {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	c.aiMu.Unlock()

	start := time.Now()
	result, callErr := c.aiCallProvider(r.Context(), p, m.ID, msgs, nil, sys)
	dur := time.Since(start).Milliseconds()
	if callErr != nil {
		c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "gateway", Model: p.ID + "/" + m.ID, Status: "error", DurationMs: dur, Detail: callErr.Error()})
		httpx.Err(w, http.StatusBadGateway, callErr.Error())
		return
	}
	key, _ := c.aiProviderSecret(p)
	content := aiScrub(result.Content, key)
	c.aiRecordInvocation(aiInvocation{Time: time.Now().Format("2006-01-02 15:04:05"), Kind: "gateway", Model: p.ID + "/" + m.ID, Status: "ok", DurationMs: dur})
	id := "chatcmpl-" + auth.RandomToken(8)
	created := time.Now().Unix()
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
		send(map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": p.ID + "/" + m.ID,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": content}, "finish_reason": nil}}})
		send(map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": p.ID + "/" + m.ID,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": id, "object": "chat.completion", "created": created, "model": p.ID + "/" + m.ID,
		"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
	})
}

func (c *Core) handleAIOverview(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.aiMu.Lock()
	providers := len(c.ai.Providers)
	enabledProviders := 0
	models := 0
	enabledModels := 0
	for _, p := range c.ai.Providers {
		if p.Enabled {
			enabledProviders++
		}
		models += len(p.Models)
		for _, m := range p.Models {
			if m.Enabled {
				enabledModels++
			}
		}
	}
	activeSessions := 0
	for _, s := range c.ai.Sessions {
		if s.Status != "archived" {
			activeSessions++
		}
	}
	settings := c.ai.Settings
	invocations := len(c.ai.Invocations)
	c.aiMu.Unlock()
	tools := make([]map[string]any, 0)
	for _, t := range c.aiTools() {
		tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "write": t.Write})
	}
	httpx.OK(w, map[string]any{
		"providers": providers, "enabledProviders": enabledProviders, "models": models, "enabledModels": enabledModels,
		"activeSessions": activeSessions, "invocations": invocations, "settings": settings,
		"gateway": map[string]any{
			"basePath": "/api/v2/ai/gateway/v1", "chatCompletions": "/api/v2/ai/gateway/v1/chat/completions",
			"responses": "/api/v2/ai/gateway/v1/responses",
			"models":    "/api/v2/ai/gateway/v1/models", "mcp": "/mcp",
			"auth": "Authorization: Bearer <keyId>:<secret>，或 CPanel-* 签名头，或登录会话",
		},
		"tools": tools,
	})
}
