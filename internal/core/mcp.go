package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"qdpanel/internal/httpx"
	"qdpanel/internal/version"
)

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

var mcpTools = []mcpTool{
	{Name: "host_status", Description: "Current host CPU, memory, disk, network and uptime.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "process_list", Description: "List running processes.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "containers_list", Description: "List Docker containers.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "files_list", Description: "List a directory below the allowed file roots.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string", "description": "Absolute directory path", "default": "/"}}}},
	{Name: "cron_list", Description: "List scheduled cron jobs.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "backups_list", Description: "List saved backups.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "services_list", Description: "List systemd services and their state.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "listening_ports", Description: "List listening TCP/UDP ports and firewall backend.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "cluster_hosts", Description: "List cluster nodes with status and resource summary.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
}

func (c *Core) handleMCP(w http.ResponseWriter, r *http.Request) {
	actx, code, msg := c.authenticate(r)
	if actx == nil {
		status := code
		if status == 0 {
			status = http.StatusUnauthorized
		}
		httpx.WriteJSON(w, status, httpx.Envelope{Code: status, Message: msg})
		return
	}
	if r.Method != http.MethodPost {
		httpx.StatusErr(w, http.StatusMethodNotAllowed, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req mcpRequest
	if err := httpx.Decode(r, 1<<20, &req); err != nil {
		writeJSONRPC(w, http.StatusOK, mcpErrorResult(nil, -32700, "parse error: "+err.Error()))
		return
	}
	id := req.ID
	isNotification := len(id) == 0 || string(id) == "null"
	switch req.Method {
	case "notifications/initialized", "notifications/cancelled":
		w.WriteHeader(http.StatusAccepted)
		return
	case "initialize":
		writeJSONRPC(w, http.StatusOK, mcpResult(id, map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "QdPanel", "version": version.Version},
		}))
	case "ping":
		writeJSONRPC(w, http.StatusOK, mcpResult(id, map[string]any{}))
	case "tools/list":
		writeJSONRPC(w, http.StatusOK, mcpResult(id, map[string]any{"tools": mcpTools}))
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			writeJSONRPC(w, http.StatusOK, mcpErrorResult(id, -32602, "invalid params"))
			return
		}
		text, err := c.runMCPTool(params.Name, params.Arguments)
		if err != nil {
			writeJSONRPC(w, http.StatusOK, mcpResult(id, map[string]any{
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
				"isError": true,
			}))
			return
		}
		writeJSONRPC(w, http.StatusOK, mcpResult(id, map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": false,
		}))
	default:
		if isNotification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSONRPC(w, http.StatusOK, mcpErrorResult(id, -32601, "method not found"))
	}
	c.recordAudit(r, actx, http.StatusOK)
}

func (c *Core) runMCPTool(name string, args map[string]any) (string, error) {
	var method, path string
	switch name {
	case "host_status":
		method, path = http.MethodGet, "/api/v2/hosts/monitor"
	case "process_list":
		method, path = http.MethodGet, "/api/v2/processes"
	case "containers_list":
		method, path = http.MethodGet, "/api/v2/containers"
	case "cron_list":
		method, path = http.MethodGet, "/api/v2/cronjobs"
	case "backups_list":
		method, path = http.MethodGet, "/api/v2/backups"
	case "services_list":
		method, path = http.MethodGet, "/api/v2/services"
	case "listening_ports":
		method, path = http.MethodGet, "/api/v2/firewall/ports"
	case "cluster_hosts":
		items, _, _, _ := c.clusterHostsSnapshot(context.Background(), false)
		b, _ := json.MarshalIndent(items, "", "  ")
		return string(b), nil
	case "files_list":
		p := "/"
		if v, ok := args["path"].(string); ok && v != "" {
			p = v
		}
		method, path = http.MethodGet, "/api/v2/files/list?path="+url.QueryEscape(p)
	default:
		return "", &mcpToolError{"unknown tool: " + name}
	}
	data, err := c.agentCall(method, path, nil)
	if err != nil {
		return "", err
	}
	var pretty strings.Builder
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return string(data), nil
	}
	b, _ := json.MarshalIndent(raw, "", "  ")
	pretty.Write(b)
	return pretty.String(), nil
}

type mcpToolError struct{ msg string }

func (e *mcpToolError) Error() string { return e.msg }

func mcpResult(id json.RawMessage, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": idOrNull(id), "result": result}
}

func mcpErrorResult(id json.RawMessage, code int, msg string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": idOrNull(id), "error": map[string]any{"code": code, "message": msg}}
}

func idOrNull(id json.RawMessage) any {
	if len(id) == 0 {
		return nil
	}
	return id
}

func writeJSONRPC(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
