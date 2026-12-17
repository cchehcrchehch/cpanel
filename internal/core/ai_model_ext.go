package core

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"qdpanel/internal/httpx"
)

var aiManualModelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)

func (c *Core) handleAICreateModel(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ProviderID    string `json:"providerId"`
		ID            string `json:"id"`
		Name          string `json:"name"`
		ContextWindow int    `json:"contextWindow"`
		Reasoning     bool   `json:"reasoning"`
		Vision        bool   `json:"vision"`
		Enabled       *bool  `json:"enabled"`
		Default       bool   `json:"default"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	req.Name = strings.TrimSpace(req.Name)
	if !aiManualModelPattern.MatchString(req.ID) {
		httpx.Err(w, http.StatusBadRequest, "模型 ID 无效（字母/数字/._:/-，最多 128 字节）")
		return
	}
	if len(req.Name) > 128 || strings.ContainsAny(req.Name, "\r\n\x00") {
		httpx.Err(w, http.StatusBadRequest, "模型显示名称无效")
		return
	}
	if req.ContextWindow < 0 || req.ContextWindow > 10_000_000 {
		httpx.Err(w, http.StatusBadRequest, "上下文窗口数值无效")
		return
	}
	c.aiMu.Lock()
	p := c.findAIProviderLocked(req.ProviderID)
	if p == nil {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "模型服务不存在")
		return
	}
	total := 0
	for _, other := range c.ai.Providers {
		total += len(other.Models)
		for _, m := range other.Models {
			if other.ID == p.ID && m.ID == req.ID {
				c.aiMu.Unlock()
				httpx.Err(w, http.StatusBadRequest, "该服务下已存在同名模型")
				return
			}
		}
	}
	if total >= aiMaxModels {
		c.aiMu.Unlock()
		httpx.Err(w, http.StatusBadRequest, "模型池数量已达上限")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	m := aiModel{ID: req.ID, Name: req.Name, ContextWindow: req.ContextWindow, Enabled: enabled, Reasoning: req.Reasoning, Vision: req.Vision}
	if req.Default {
		for pi := range c.ai.Providers {
			for mi := range c.ai.Providers[pi].Models {
				c.ai.Providers[pi].Models[mi].Default = false
			}
		}
		m.Default = true
		c.ai.Settings.DefaultModel = p.ID + "/" + req.ID
	}
	p.Models = append(p.Models, m)
	p.UpdatedAt = time.Now().Unix()
	c.ai.Version++
	err := c.persistAILocked()
	ver := c.ai.Version
	c.aiMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"providerId": req.ProviderID, "model": m, "resourceVersion": ver})
}
