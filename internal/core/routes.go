package core

import (
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"cpanel/internal/auth"
	"cpanel/internal/httpx"
	"cpanel/internal/version"
	"cpanel/internal/web"
)

func (c *Core) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})

	// Public auth endpoints
	mux.HandleFunc("GET /api/v2/core/auth/settings", c.handleAuthSettings)
	mux.HandleFunc("POST /api/v2/core/auth/login", c.handleLogin)
	mux.HandleFunc("GET /api/v2/core/setup/status", c.handleSetupStatus)
	mux.HandleFunc("POST /api/v2/core/setup", c.handleSetup)

	// Protected core endpoints
	mux.HandleFunc("POST /api/v2/core/auth/logout", c.protectedHandler(c.handleLogout))
	mux.HandleFunc("GET /api/v2/core/auth/current", c.protectedHandler(c.handleCurrent))
	mux.HandleFunc("POST /api/v2/core/auth/password", c.protectedHandler(c.handleChangePassword))
	mux.HandleFunc("POST /api/v2/core/auth/account", c.protectedHandler(c.handleUpdateAccount))
	mux.HandleFunc("GET /api/v2/core/settings", c.protectedHandler(c.handleGetSettings))
	mux.HandleFunc("POST /api/v2/core/settings", c.protectedHandler(c.handleUpdateSettings))
	mux.HandleFunc("GET /api/v2/core/api-keys", c.protectedHandler(c.handleListKeys))
	mux.HandleFunc("POST /api/v2/core/api-keys/create", c.protectedHandler(c.handleCreateKey))
	mux.HandleFunc("POST /api/v2/core/api-keys/delete", c.protectedHandler(c.handleDeleteKey))
	mux.HandleFunc("GET /api/v2/core/logs/operations", c.protectedHandler(c.handleOperationLogs))
	mux.HandleFunc("GET /api/v2/core/logs/login", c.protectedHandler(c.handleLoginLogs))
	mux.HandleFunc("GET /api/v2/core/runtime", c.protectedHandler(c.handleRuntime))

	// Cluster management (admin)
	mux.HandleFunc("GET /api/v2/core/cluster/hosts", c.protectedHandler(c.handleClusterHosts))
	mux.HandleFunc("POST /api/v2/core/cluster/hosts", c.protectedHandler(c.handleClusterAddHost))
	mux.HandleFunc("POST /api/v2/core/cluster/hosts/update", c.protectedHandler(c.handleClusterUpdateHost))
	mux.HandleFunc("POST /api/v2/core/cluster/hosts/delete", c.protectedHandler(c.handleClusterDeleteHost))
	mux.HandleFunc("POST /api/v2/core/cluster/enroll-code", c.protectedHandler(c.handleClusterEnrollCode))
	mux.HandleFunc("GET /api/v2/core/cluster/join-keys", c.protectedHandler(c.handleClusterJoinKeys))
	mux.HandleFunc("POST /api/v2/core/cluster/join-keys", c.protectedHandler(c.handleClusterCreateJoinKey))
	mux.HandleFunc("POST /api/v2/core/cluster/join-keys/delete", c.protectedHandler(c.handleClusterDeleteJoinKey))
	mux.HandleFunc("GET /api/v2/core/cluster/tokens", c.protectedHandler(c.handleClusterTokens))
	mux.HandleFunc("POST /api/v2/core/cluster/tokens/delete", c.protectedHandler(c.handleClusterRevokeToken))
	mux.HandleFunc("POST /api/v2/core/cluster/bare-key", c.protectedHandler(c.handleClusterBareKey))

	// Cluster node endpoints used by a remote center (one-time code / node token auth)
	mux.HandleFunc("POST /api/v2/cluster/enroll", c.handleClusterEnroll)
	mux.HandleFunc("GET /api/v2/cluster/telemetry", c.handleClusterTelemetry)
	mux.HandleFunc("POST /api/v2/cluster/node-enroll", c.handleClusterNodeEnroll)
	mux.HandleFunc("POST /api/v2/cluster/node-telemetry", c.handleClusterNodeTelemetry)
	mux.HandleFunc("GET /api/v2/cluster/join.sh", c.handleClusterJoinScript)

	// AI assistant and gateway
	mux.HandleFunc("GET /api/v2/core/ai/overview", c.protectedHandler(c.handleAIOverview))
	mux.HandleFunc("GET /api/v2/core/ai/providers", c.protectedHandler(c.handleAIProviders))
	mux.HandleFunc("POST /api/v2/core/ai/providers/create", c.protectedHandler(c.handleAICreateProvider))
	mux.HandleFunc("POST /api/v2/core/ai/providers/update", c.protectedHandler(c.handleAIUpdateProvider))
	mux.HandleFunc("POST /api/v2/core/ai/providers/delete", c.protectedHandler(c.handleAIDeleteProvider))
	mux.HandleFunc("POST /api/v2/core/ai/providers/test", c.protectedHandler(c.handleAITestProvider))
	mux.HandleFunc("POST /api/v2/core/ai/providers/sync", c.protectedHandler(c.handleAISyncModels))
	mux.HandleFunc("GET /api/v2/core/ai/models", c.protectedHandler(c.handleAIModels))
	mux.HandleFunc("POST /api/v2/core/ai/models/create", c.protectedHandler(c.handleAICreateModel))
	mux.HandleFunc("POST /api/v2/core/ai/models/update", c.protectedHandler(c.handleAIUpdateModel))
	mux.HandleFunc("POST /api/v2/core/ai/models/delete", c.protectedHandler(c.handleAIDeleteModel))
	mux.HandleFunc("GET /api/v2/core/ai/settings", c.protectedHandler(c.handleAISettings))
	mux.HandleFunc("POST /api/v2/core/ai/settings", c.protectedHandler(c.handleAIUpdateSettings))
	mux.HandleFunc("GET /api/v2/core/ai/sessions", c.protectedHandler(c.handleAISessions))
	mux.HandleFunc("POST /api/v2/core/ai/sessions/create", c.protectedHandler(c.handleAICreateSession))
	mux.HandleFunc("POST /api/v2/core/ai/sessions/update", c.protectedHandler(c.handleAIUpdateSession))
	mux.HandleFunc("POST /api/v2/core/ai/sessions/delete", c.protectedHandler(c.handleAIDeleteSession))
	mux.HandleFunc("GET /api/v2/core/ai/sessions/detail", c.protectedHandler(c.handleAISessionDetail))
	mux.HandleFunc("POST /api/v2/core/ai/chat", c.protectedHandler(c.handleAIChat))
	mux.HandleFunc("POST /api/v2/core/ai/chat/stream", c.protectedHandler(c.handleAIChatStream))
	mux.HandleFunc("POST /api/v2/core/ai/approvals/action", c.protectedHandler(c.handleAIApprovalAction))
	mux.HandleFunc("GET /api/v2/core/ai/invocations", c.protectedHandler(c.handleAIInvocations))
	mux.HandleFunc("GET /api/v2/ai/gateway/v1/models", c.gatewayHandler(c.handleAIGatewayModelsV2))
	mux.HandleFunc("POST /api/v2/ai/gateway/v1/chat/completions", c.gatewayHandler(c.handleAIGatewayChatV2))
	mux.HandleFunc("POST /api/v2/ai/gateway/v1/responses", c.gatewayHandler(c.handleAIGatewayResponses))
	mux.HandleFunc("GET /api/v2/core/ai/gateway", c.protectedHandler(c.handleAIGatewayGetSettings))
	mux.HandleFunc("POST /api/v2/core/ai/gateway/settings", c.protectedHandler(c.handleAIGatewaySaveSettings))

	// MCP gateway
	mux.HandleFunc("/mcp", c.handleMCP)

	// Everything else under /api/v2 is proxied to the local agent.
	mux.HandleFunc("/api/v2/", c.protectedHandler(c.handleProxy))

	// Web UI assets and pages
	mux.HandleFunc("GET /assets/", c.handleAssets)
	mux.HandleFunc("/", c.handleWeb)

	return httpx.Chain(mux, httpx.Recover, httpx.AccessLog, httpx.SecurityHeaders)
}

type handlerWithAuth func(w http.ResponseWriter, r *http.Request, actx *authContext)

func (c *Core) protectedHandler(next handlerWithAuth) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actx, code, msg := c.authenticate(r)
		if actx == nil {
			status := code
			if status == 0 {
				status = http.StatusUnauthorized
			}
			httpx.WriteJSON(w, status, httpx.Envelope{Code: status, Message: msg})
			return
		}
		rw := &recorderWriter{ResponseWriter: w, status: http.StatusOK}
		next(rw, r, actx)
		c.recordAudit(r, actx, rw.status)
	}
}

func (c *Core) handleAssets(w http.ResponseWriter, r *http.Request) {
	if !c.ipAllowed(httpx.ClientIP(r)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	sub, err := fs.Sub(web.FS(), ".")
	if err != nil {
		http.Error(w, "asset error", http.StatusInternalServerError)
		return
	}
	http.StripPrefix("/assets/", http.FileServer(http.FS(sub))).ServeHTTP(w, r)
}

func (c *Core) handleWeb(w http.ResponseWriter, r *http.Request) {
	if !c.ipAllowed(httpx.ClientIP(r)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	path := r.URL.Path
	if path == "/favicon.ico" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	entrance := c.entrance()
	if entrance != "" {
		if path == "/"+entrance {
			http.SetCookie(w, &http.Cookie{
				Name: "cp_entrance", Value: entrance, Path: "/",
				HttpOnly: true, SameSite: http.SameSiteLaxMode,
			})
		} else {
			http.NotFound(w, r)
			return
		}
	} else if path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(web.Index())
}

// --- auth handlers -----------------------------------------------------------

func (c *Core) handleAuthSettings(w http.ResponseWriter, r *http.Request) {
	c.mu.RLock()
	entrance := c.settings.Entrance != ""
	name := c.settings.PanelName
	theme := c.settings.Theme
	lang := c.settings.Language
	c.mu.RUnlock()
	httpx.OK(w, map[string]any{
		"panelName":        name,
		"version":          version.Version,
		"entranceRequired": entrance,
		"theme":            theme,
		"language":         lang,
	})
}

type loginRequest struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

func (c *Core) setupRequired() bool {
	_, err := os.Stat(c.initialPasswordPath())
	return err == nil
}

func (c *Core) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	httpx.OK(w, map[string]any{"needSetup": c.setupRequired()})
}

type setupRequest struct {
	Key      string `json:"key"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// handleSetup 首次注册管理员账号：一次性登录密钥（安装时打印）= 初始密码文件内容。
func (c *Core) handleSetup(w http.ResponseWriter, r *http.Request) {
	if !c.setupRequired() {
		httpx.Err(w, http.StatusBadRequest, "已完成初始化，无需重复注册")
		return
	}
	var req setupRequest
	if err := httpx.Decode(r, 8192, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	key := c.InitialPassword()
	if req.Key == "" || key == "" || req.Key != key {
		httpx.StatusErr(w, http.StatusForbidden, http.StatusForbidden, "一次性登录密钥错误")
		return
	}
	name := strings.TrimSpace(req.Username)
	if name == "" {
		httpx.Err(w, http.StatusBadRequest, "管理员用户名不能为空")
		return
	}
	if len(req.Password) < 6 {
		httpx.Err(w, http.StatusBadRequest, "管理员密码至少 6 位")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, "生成密码失败")
		return
	}
	c.mu.Lock()
	found := false
	for i := range c.users {
		if c.users[i].Role == "ADMIN" {
			c.users[i].Name = name
			c.users[i].PasswordHash = hash
			c.users[i].AccountPrompted = true
			c.users[i].UpdatedAt = time.Now().Unix()
			found = true
			break
		}
	}
	if !found {
		c.users = append(c.users, User{Name: name, PasswordHash: hash, Role: "ADMIN", AccountPrompted: true, UpdatedAt: time.Now().Unix()})
	}
	saveErr := c.store.Set(usersKey, c.users)
	if saveErr == nil {
		c.initialPass = ""
	}
	ttlMin := c.settings.SessionTimeoutMin
	if ttlMin <= 0 {
		ttlMin = 120
	}
	c.mu.Unlock()
	if saveErr != nil {
		httpx.Err(w, http.StatusInternalServerError, "保存管理员账号失败")
		return
	}
	_ = os.Remove(c.initialPasswordPath())
	sess := c.sessions.Create(name, "ADMIN")
	http.SetCookie(w, &http.Cookie{Name: "cpanel_session", Value: sess.ID, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: ttlMin * 60})
	c.addLoginLog(name, httpx.ClientIP(r), true, "setup")
	httpx.OK(w, map[string]any{"ok": true, "user": map[string]any{"name": name, "role": "ADMIN"}, "csrfToken": sess.CSRF, "version": version.Version})
}

func (c *Core) handleLogin(w http.ResponseWriter, r *http.Request) {
	if c.setupRequired() {
		httpx.StatusErr(w, http.StatusForbidden, http.StatusForbidden, "请先使用一次性登录密钥完成管理员注册")
		return
	}
	if !c.ipAllowed(httpx.ClientIP(r)) {
		httpx.StatusErr(w, http.StatusForbidden, http.StatusForbidden, "your IP address is not allowed")
		return
	}
	ip := httpx.ClientIP(r)
	if c.tracker.Locked(ip) {
		c.addLoginLog("", ip, false, "locked")
		httpx.StatusErr(w, http.StatusTooManyRequests, http.StatusTooManyRequests, "too many failed logins; try again later")
		return
	}
	var req loginRequest
	if err := httpx.Decode(r, 8192, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if !c.verifyEntrance(r) {
		c.addLoginLog(req.Name, ip, false, "invalid entrance")
		httpx.StatusErr(w, http.StatusForbidden, http.StatusForbidden, "invalid security entrance")
		return
	}
	user, ok := c.findUser(req.Name)
	if !ok || !auth.VerifyPassword(user.PasswordHash, req.Password) {
		c.tracker.RecordFailure(ip)
		c.addLoginLog(req.Name, ip, false, "invalid credentials")
		httpx.StatusErr(w, http.StatusUnauthorized, http.StatusUnauthorized, "invalid username or password")
		return
	}
	c.tracker.Reset(ip)
	showAccountPrompt := false
	c.mu.Lock()
	for i := range c.users {
		if c.users[i].Name == user.Name && !c.users[i].AccountPrompted {
			c.users[i].AccountPrompted = true
			showAccountPrompt = true
			_ = c.store.Set(usersKey, c.users)
			break
		}
	}
	c.mu.Unlock()
	sess := c.sessions.Create(user.Name, user.Role)
	c.mu.RLock()
	ttlMin, entrance, panelName := c.settings.SessionTimeoutMin, c.settings.Entrance, c.settings.PanelName
	c.mu.RUnlock()
	http.SetCookie(w, &http.Cookie{
		Name: "cpanel_session", Value: sess.ID, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		MaxAge: ttlMin * 60,
	})
	c.addLoginLog(user.Name, ip, true, "")
	httpx.OK(w, map[string]any{
		"user":              map[string]any{"name": user.Name, "role": user.Role},
		"csrfToken":         sess.CSRF,
		"entrance":          entrance,
		"panelName":         panelName,
		"version":           version.Version,
		"showAccountPrompt": showAccountPrompt,
	})
}

func (c *Core) handleLogout(w http.ResponseWriter, r *http.Request, actx *authContext) {
	if actx.Session != "" {
		c.sessions.Delete(actx.Session)
	}
	http.SetCookie(w, &http.Cookie{Name: "cpanel_session", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	httpx.OK(w, map[string]any{"message": "logged out"})
}

func (c *Core) handleCurrent(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.mu.RLock()
	entrance := c.settings.Entrance
	name := c.settings.PanelName
	theme := c.settings.Theme
	lang := c.settings.Language
	c.mu.RUnlock()
	httpx.OK(w, map[string]any{
		"user":      map[string]any{"name": actx.User, "role": actx.Role},
		"csrfToken": actx.CSRF,
		"entrance":  entrance,
		"panelName": name,
		"theme":     theme,
		"language":  lang,
		"version":   version.Version,
		"apiKey":    actx.IsAPIKey,
	})
}

func (c *Core) handleChangePassword(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if err := httpx.Decode(r, 8192, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	user, ok := c.findUser(actx.User)
	if !ok {
		httpx.Err(w, http.StatusUnauthorized, "user not found")
		return
	}
	if !auth.VerifyPassword(user.PasswordHash, req.OldPassword) {
		httpx.Err(w, http.StatusBadRequest, "current password is incorrect")
		return
	}
	if err := c.ResetPassword(user.Name, req.NewPassword); err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"message": "password changed; please log in again"})
}

func (c *Core) handleUpdateAccount(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		Username    string `json:"username"`
		NewPassword string `json:"newPassword"`
	}
	if err := httpx.Decode(r, 8192, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	username := strings.TrimSpace(req.Username)
	password := req.NewPassword
	if username == "" && password == "" {
		httpx.Err(w, http.StatusBadRequest, "请填写新用户名或新密码")
		return
	}
	if username != "" {
		if len(username) < 3 || len(username) > 32 || strings.Trim(username, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-") != "" {
			httpx.Err(w, http.StatusBadRequest, "用户名仅支持 3-32 位字母、数字、下划线、点和连字符")
			return
		}
	}
	if password != "" {
		if err := auth.CheckPasswordPolicy(password); err != nil {
			httpx.Err(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	c.mu.Lock()
	idx := -1
	for i := range c.users {
		if c.users[i].Name == actx.User {
			idx = i
			break
		}
	}
	if idx < 0 {
		c.mu.Unlock()
		httpx.Err(w, http.StatusUnauthorized, "user not found")
		return
	}
	oldName := c.users[idx].Name
	newName := oldName
	if username != "" && username != oldName {
		for _, u := range c.users {
			if u.Name == username {
				c.mu.Unlock()
				httpx.Err(w, http.StatusBadRequest, "用户名已存在")
				return
			}
		}
		c.users[idx].Name = username
		newName = username
	}
	if password != "" {
		hash, err := auth.HashPassword(password)
		if err != nil {
			c.mu.Unlock()
			httpx.Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		c.users[idx].PasswordHash = hash
		c.users[idx].UpdatedAt = time.Now().Unix()
	}
	if err := c.store.Set(usersKey, c.users); err != nil {
		c.mu.Unlock()
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	c.mu.Unlock()
	if newName != oldName {
		c.sessions.RenameUser(oldName, newName)
	}
	if password != "" {
		c.mu.Lock()
		c.initialPass = ""
		c.mu.Unlock()
		_ = os.Remove(c.initialPasswordPath())
	}
	msg := "账号信息已更新"
	if password != "" && newName != oldName {
		msg = "用户名和密码已更新"
	} else if password != "" {
		msg = "密码已更新"
	} else {
		msg = "用户名已更新"
	}
	httpx.OK(w, map[string]any{"username": newName, "passwordChanged": password != "", "message": msg})
}

func (c *Core) handleGetSettings(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.mu.RLock()
	s := c.settings
	c.mu.RUnlock()
	httpx.OK(w, map[string]any{"settings": s, "version": version.Version})
}

func (c *Core) handleUpdateSettings(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req PanelSettings
	if err := httpx.Decode(r, 16<<10, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if req.PanelName == "" || len(req.PanelName) > 64 || strings.ContainsAny(req.PanelName, "\r\n") {
		httpx.Err(w, http.StatusBadRequest, "panel name is required (max 64 chars)")
		return
	}
	if req.SessionTimeoutMin < 5 || req.SessionTimeoutMin > 4320 {
		httpx.Err(w, http.StatusBadRequest, "session timeout must be between 5 and 4320 minutes")
		return
	}
	if req.Entrance != "" {
		if len(req.Entrance) > 64 || !validEntrance(req.Entrance) {
			httpx.Err(w, http.StatusBadRequest, "entrance must be 1-64 characters of letters, digits, '-' or '_'")
			return
		}
	}
	if req.OperationLogKeep < 100 || req.OperationLogKeep > 10000 {
		httpx.Err(w, http.StatusBadRequest, "operation log retention must be between 100 and 10000")
		return
	}
	if req.Language == "" || req.Theme == "" {
		c.mu.RLock()
		if req.Language == "" {
			req.Language = c.settings.Language
		}
		if req.Theme == "" {
			req.Theme = c.settings.Theme
		}
		c.mu.RUnlock()
	}
	c.mu.Lock()
	c.settings = req
	err := c.store.Set(settingsKey, c.settings)
	c.mu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	c.sessions.SetTTL(time.Duration(req.SessionTimeoutMin) * time.Minute)
	httpx.OK(w, map[string]any{"settings": req})
}

func validEntrance(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return len(s) > 0
}

func (c *Core) handleListKeys(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.mu.RLock()
	items := make([]map[string]any, 0, len(c.apiKeys))
	for _, k := range c.apiKeys {
		items = append(items, map[string]any{
			"id": k.ID, "name": k.Name, "prefix": k.Prefix, "enabled": k.Enabled,
			"createdAt": k.CreatedAt, "lastUsedAt": k.LastUsedAt,
		})
	}
	c.mu.RUnlock()
	httpx.OK(w, map[string]any{"items": items})
}

func (c *Core) handleCreateKey(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		Name string `json:"name"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 64 || strings.ContainsAny(req.Name, "\r\n") {
		httpx.Err(w, http.StatusBadRequest, "key name is required (max 64 chars)")
		return
	}
	id, secret := auth.NewAPIKey()
	enc, err := auth.EncryptSecret(c.master, secret)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	key := APIKey{ID: id, Name: req.Name, Prefix: secret[:8], SecretEnc: enc, Enabled: true, CreatedAt: time.Now().Unix()}
	c.mu.Lock()
	c.apiKeys = append(c.apiKeys, key)
	err = c.store.Set(apiKeysKey, c.apiKeys)
	c.mu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{
		"id": id, "name": req.Name, "secret": secret,
		"usage": "Send CPanel-Token=hex(HMAC-SHA256(secret,'cpanel:'+timestamp)), CPanel-Timestamp=<unix>, CPanel-Key-ID=" + id,
	})
}

func (c *Core) handleDeleteKey(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ID string `json:"id"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	c.mu.Lock()
	out := make([]APIKey, 0, len(c.apiKeys))
	found := false
	for _, k := range c.apiKeys {
		if k.ID == req.ID {
			found = true
			continue
		}
		out = append(out, k)
	}
	if found {
		c.apiKeys = out
	}
	err := c.store.Set(apiKeysKey, c.apiKeys)
	c.mu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !found {
		httpx.Err(w, http.StatusNotFound, "api key not found")
		return
	}
	httpx.OK(w, map[string]any{"message": "deleted"})
}

func (c *Core) handleOperationLogs(w http.ResponseWriter, r *http.Request, actx *authContext) {
	limit := parseIntDefault(r.URL.Query().Get("limit"), 200)
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	c.mu.RLock()
	n := len(c.audits)
	items := make([]AuditEntry, 0, limit)
	for i := n - 1; i >= 0 && len(items) < limit; i-- {
		items = append(items, c.audits[i])
	}
	c.mu.RUnlock()
	httpx.OK(w, map[string]any{"items": items, "total": n})
}

func (c *Core) handleLoginLogs(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.mu.RLock()
	n := len(c.loginLogs)
	items := make([]LoginLog, 0, 200)
	for i := n - 1; i >= 0 && len(items) < 200; i-- {
		items = append(items, c.loginLogs[i])
	}
	c.mu.RUnlock()
	httpx.OK(w, map[string]any{"items": items, "total": n})
}

func (c *Core) handleRuntime(w http.ResponseWriter, r *http.Request, actx *authContext) {
	httpx.OK(w, map[string]any{
		"name":       version.Name,
		"version":    version.Version,
		"goVersion":  runtime.Version(),
		"os":         runtime.GOOS,
		"arch":       runtime.GOARCH,
		"dataDir":    c.cfg.DataDir,
		"startedAt":  processStartedAt.Format(time.RFC3339),
		"socketConn": c.cfg.SocketPath,
	})
}

var processStartedAt = time.Now()

func (c *Core) handleProxy(w http.ResponseWriter, r *http.Request, actx *authContext) {
	if strings.HasPrefix(r.URL.Path, "/api/v2/core/") {
		httpx.StatusErr(w, http.StatusNotFound, http.StatusNotFound, "not found")
		return
	}
	c.proxy.ServeHTTP(w, r)
}

func parseIntDefault(s string, def int) int {
	n := 0
	if s == "" {
		return def
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return def
		}
		n = n*10 + int(r-'0')
		if n > 1_000_000 {
			return def
		}
	}
	return n
}
