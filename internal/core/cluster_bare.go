package core

import (
	_ "embed"
	"net/http"
	"strings"
	"time"

	"cpanel/internal/auth"
	"cpanel/internal/httpx"
	"cpanel/internal/version"
)

//go:embed cnode.sh
var clusterNodeScript []byte

func (c *Core) handleClusterJoinScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(clusterNodeScript)
}

func (c *Core) handleClusterBareKey(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		Name string `json:"name"`
	}
	_ = httpx.Decode(r, 4096, &req)
	name, err := validDetailField(req.Name, clusterNameLen, "节点名称")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	token := "cpanel-node-" + auth.RandomToken(24)
	now := time.Now()
	expires := now.Add(30 * time.Minute)
	key := ClusterBareKey{Hash: tokenHash(token), Name: name, CreatedAt: now.Unix(), ExpiresAt: expires.Unix()}
	c.clusterMu.Lock()
	if c.cluster.BareKeys == nil {
		c.cluster.BareKeys = map[string]ClusterBareKey{}
	}
	for h, k := range c.cluster.BareKeys {
		if k.ExpiresAt < now.Add(-time.Hour).Unix() {
			delete(c.cluster.BareKeys, h)
		}
	}
	c.cluster.BareKeys[key.Hash] = key
	c.cluster.Version++
	err = c.persistClusterLocked()
	ver := c.cluster.Version
	c.clusterMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	c.mu.RLock()
	panelName := c.settings.PanelName
	c.mu.RUnlock()
	httpx.OK(w, map[string]any{
		"token": token, "name": name, "expiresAt": expires.Unix(), "ttlSeconds": 1800,
		"resourceVersion": ver, "centerName": panelName, "version": version.Version,
	})
}

func (c *Core) handleClusterNodeEnroll(w http.ResponseWriter, r *http.Request) {
	if !c.ipAllowed(httpx.ClientIP(r)) {
		httpx.StatusErr(w, http.StatusForbidden, http.StatusForbidden, "your IP address is not allowed")
		return
	}
	ip := httpx.ClientIP(r)
	if c.clusterTrack.Locked(ip) {
		httpx.StatusErr(w, http.StatusTooManyRequests, http.StatusTooManyRequests, "too many failed enrollment attempts; try again later")
		return
	}
	var req struct {
		Token string `json:"token"`
		Name  string `json:"name"`
		ClusterTelemetry
	}
	if err := httpx.Decode(r, 64<<10, &req); err != nil {
		httpx.StatusErr(w, http.StatusBadRequest, http.StatusBadRequest, "invalid request")
		return
	}
	token := strings.TrimSpace(req.Token)
	if token == "" {
		c.clusterTrack.RecordFailure(ip)
		httpx.StatusErr(w, http.StatusUnauthorized, http.StatusUnauthorized, "missing node key")
		return
	}
	nameRaw := strings.TrimSpace(req.Name)
	if nameRaw == "" {
		nameRaw = strings.TrimSpace(req.Hostname)
	}
	if nameRaw == "" {
		nameRaw = "裸机节点"
	}
	name, err := validDetailField(nameRaw, clusterNameLen, "节点名称")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now()
	hash := tokenHash(token)
	c.clusterMu.Lock()
	key, ok := c.cluster.BareKeys[hash]
	if !ok || key.Used || key.ExpiresAt <= now.Unix() {
		c.clusterMu.Unlock()
		c.clusterTrack.RecordFailure(ip)
		httpx.StatusErr(w, http.StatusUnauthorized, http.StatusUnauthorized, "invalid or expired node key")
		return
	}
	if len(c.cluster.Nodes) >= clusterMaxHosts {
		c.clusterMu.Unlock()
		httpx.Err(w, http.StatusBadRequest, "节点数量已达上限")
		return
	}
	key.Used = true
	c.cluster.BareKeys[hash] = key
	nodeID := "node-" + auth.RandomToken(5)
	pushToken := auth.RandomToken(24)
	enc, err := auth.EncryptSecret(c.master, pushToken)
	if err != nil {
		c.clusterMu.Unlock()
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	tel := req.ClusterTelemetry
	tel.NodeID = nodeID
	if tel.PanelName == "" {
		tel.PanelName = name
	}
	if tel.Version == "" {
		tel.Version = "cnode"
	}
	if tel.PanelVersion == "" {
		tel.PanelVersion = "cnode"
	}
	if tel.Hostname == "" {
		tel.Hostname = name
	}
	node := ClusterNode{ID: nodeID, Name: name, Bare: true, TokenEnc: enc, AddedAt: now.Unix(), LastSeen: now.Unix(), Telemetry: &tel}
	c.cluster.Nodes = append(c.cluster.Nodes, node)
	c.cluster.Details[nodeID] = ClusterHostDetails{Name: name, Group: "裸机节点"}
	c.cluster.Version++
	err = c.persistClusterLocked()
	ver := c.cluster.Version
	c.clusterMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	c.clusterTrack.Reset(ip)
	c.mu.RLock()
	panelName := c.settings.PanelName
	c.mu.RUnlock()
	httpx.OK(w, map[string]any{
		"nodeId": nodeID, "nodeName": name, "token": pushToken, "centerName": panelName,
		"version": version.Version, "resourceVersion": ver,
	})
}

func (c *Core) handleClusterNodeTelemetry(w http.ResponseWriter, r *http.Request) {
	if !c.ipAllowed(httpx.ClientIP(r)) {
		httpx.StatusErr(w, http.StatusForbidden, http.StatusForbidden, "your IP address is not allowed")
		return
	}
	token := strings.TrimSpace(r.Header.Get("X-CPanel-Cluster-Token"))
	if token == "" {
		httpx.StatusErr(w, http.StatusUnauthorized, http.StatusUnauthorized, "missing cluster token")
		return
	}
	var tel ClusterTelemetry
	if err := httpx.Decode(r, 64<<10, &tel); err != nil {
		httpx.StatusErr(w, http.StatusBadRequest, http.StatusBadRequest, "invalid telemetry")
		return
	}
	hash := tokenHash(token)
	c.clusterMu.Lock()
	idx := -1
	for i := range c.cluster.Nodes {
		n := &c.cluster.Nodes[i]
		if !n.Bare || n.TokenEnc == "" {
			continue
		}
		sec, err := auth.DecryptSecret(c.master, n.TokenEnc)
		if err == nil && auth.ConstantTimeEqual(tokenHash(sec), hash) {
			idx = i
			break
		}
	}
	if idx < 0 {
		c.clusterMu.Unlock()
		httpx.StatusErr(w, http.StatusUnauthorized, http.StatusUnauthorized, "invalid node token")
		return
	}
	node := &c.cluster.Nodes[idx]
	if tel.NodeID == "" {
		tel.NodeID = node.ID
	}
	if tel.PanelName == "" {
		tel.PanelName = node.Name
	}
	if tel.Version == "" {
		tel.Version = "cnode"
	}
	if tel.PanelVersion == "" {
		tel.PanelVersion = "cnode"
	}
	node.Telemetry = &tel
	node.LastSeen = time.Now().Unix()
	c.cluster.Version++
	err := c.persistClusterLocked()
	c.clusterMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"nodeId": node.ID, "message": "ok"})
}
