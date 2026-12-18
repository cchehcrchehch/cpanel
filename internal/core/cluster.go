package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"cpanel/internal/auth"
	"cpanel/internal/httpx"
	"cpanel/internal/version"
)

const (
	clusterStateKey        = "core.cluster_state"
	clusterLegacyNodesKey  = "core.cluster_nodes"
	clusterLegacyTokensKey = "core.cluster_tokens"
	clusterNodeIDKey       = "core.node_id"
	clusterMaxHosts        = 100
	clusterMaxCenters      = 32
	clusterMaxJoinKeys     = 32
	clusterNameLen         = 64
	clusterNoteLen         = 200
	clusterPriceLen        = 40
	clusterCodeTTL         = 5 * time.Minute
	clusterCacheTTL        = 10 * time.Second
)

type ClusterHostDetails struct {
	Name       string `json:"name,omitempty"`
	Note       string `json:"note,omitempty"`
	Group      string `json:"group,omitempty"`
	ExpiryDate string `json:"expiryDate,omitempty"` // YYYY-MM-DD
	Price      string `json:"price,omitempty"`      // free text, max 40 chars
}

// ClusterJoinKey is a reusable node-side join key (cPanel dynamic key idea):
// it can enroll multiple centers until revoked; only its hash is stored.
type ClusterJoinKey struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Hash      string `json:"hash"`
	Preview   string `json:"preview"`
	CreatedAt int64  `json:"createdAt"`
	LastUsed  int64  `json:"lastUsedAt,omitempty"`
}

type ClusterNode struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	URL       string            `json:"url"`
	TokenEnc  string            `json:"tokenEnc"`
	AddedAt   int64             `json:"addedAt"`
	Bare      bool              `json:"bare,omitempty"`
	Telemetry *ClusterTelemetry `json:"telemetry,omitempty"`
	LastSeen  int64             `json:"lastSeen,omitempty"`
}

type ClusterBareKey struct {
	Hash      string `json:"hash"`
	Name      string `json:"name,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt"`
	Used      bool   `json:"used,omitempty"`
}

type ClusterAuthorizedCenter struct {
	Hash      string `json:"hash"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	LastUsed  int64  `json:"lastUsedAt,omitempty"`
}

type clusterState struct {
	Version  uint64                             `json:"version"`
	Nodes    []ClusterNode                      `json:"nodes"`
	Tokens   map[string]ClusterAuthorizedCenter `json:"tokens"`
	Details  map[string]ClusterHostDetails      `json:"details"`
	JoinKeys map[string]ClusterJoinKey          `json:"joinKeys"`
	BareKeys map[string]ClusterBareKey          `json:"bareKeys,omitempty"`
}

type clusterCode struct {
	Code      string
	ExpiresAt time.Time
}

const (
	clusterJoinKeyPrefix   = "cpanel-join-v1."
	clusterJoinKeyPrefixV2 = "cpanel-join-v2."
)

// clusterJoinKey is the single long key a node admin copies to a center: it
// carries the reachable node URL, the one-time enrollment code and the node
// display name, so the center only has to paste this one string.
type clusterJoinKey struct {
	V         int    `json:"v"`
	URL       string `json:"u"`
	Code      string `json:"c,omitempty"`
	AccessKey string `json:"k,omitempty"`
	Name      string `json:"n"`
	NodeID    string `json:"id,omitempty"`
}

func newDynamicSecret() string {
	buf := make([]byte, 15)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	raw := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
	parts := make([]string, 0, 3)
	for i := 0; i < len(raw) && len(parts) < 3; i += 8 {
		end := i + 8
		if end > len(raw) {
			end = len(raw)
		}
		parts = append(parts, raw[i:end])
	}
	return strings.Join(parts, "-")
}

func encodeJoinKeyV2(nodeURL, accessKey, name, nodeID string) (string, error) {
	b, err := json.Marshal(clusterJoinKey{V: 2, URL: nodeURL, AccessKey: accessKey, Name: name, NodeID: nodeID})
	if err != nil {
		return "", err
	}
	return clusterJoinKeyPrefixV2 + base64.RawURLEncoding.EncodeToString(b), nil
}

func validEnrollCode(code string) bool {
	if len(code) < 4 || len(code) > 64 {
		return false
	}
	for _, r := range code {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			continue
		}
		return false
	}
	return true
}

func encodeJoinKey(nodeURL, code, name, nodeID string) (string, error) {
	b, err := json.Marshal(clusterJoinKey{V: 1, URL: nodeURL, Code: code, Name: name, NodeID: nodeID})
	if err != nil {
		return "", err
	}
	return clusterJoinKeyPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func decodeJoinKey(key string) (clusterJoinKey, error) {
	var out clusterJoinKey
	key = strings.TrimSpace(key)
	if key == "" {
		return out, errors.New("接入密钥不能为空")
	}
	if len(key) > 4096 {
		return out, errors.New("接入密钥格式不正确，应为一整串以 cpanel-join-v1. 或 cpanel-join-v2. 开头的密钥")
	}
	prefix := ""
	switch {
	case strings.HasPrefix(key, clusterJoinKeyPrefixV2):
		prefix = clusterJoinKeyPrefixV2
	case strings.HasPrefix(key, clusterJoinKeyPrefix):
		prefix = clusterJoinKeyPrefix
	default:
		return out, errors.New("接入密钥格式不正确，应为一整串以 cpanel-join-v1. 或 cpanel-join-v2. 开头的密钥")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(key, prefix))
	if err != nil {
		return out, errors.New("接入密钥无法解析")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return out, errors.New("接入密钥内容无效")
	}
	if out.V != 1 && out.V != 2 {
		return out, errors.New("接入密钥版本不受支持")
	}
	if prefix == clusterJoinKeyPrefixV2 && out.V != 2 || prefix == clusterJoinKeyPrefix && out.V != 1 {
		return out, errors.New("接入密钥版本与标识不一致")
	}
	u, err := validClusterURL(out.URL)
	if err != nil {
		return out, errors.New("接入密钥中的节点地址无效: " + err.Error())
	}
	out.URL = u
	if out.V == 1 {
		code := strings.ToUpper(strings.TrimSpace(out.Code))
		if !validEnrollCode(code) {
			return out, errors.New("接入密钥中的接入码无效")
		}
		out.Code = code
	} else {
		key := strings.TrimSpace(out.AccessKey)
		if key == "" || len(key) > 128 || strings.ContainsAny(key, " \r\n\x00") {
			return out, errors.New("接入密钥中的动态密钥无效")
		}
		out.AccessKey = key
	}
	name, err := validDetailField(out.Name, clusterNameLen, "节点名称")
	if err != nil {
		return out, err
	}
	out.Name = name
	return out, nil
}

type ClusterTelemetry struct {
	NodeID       string  `json:"nodeId"`
	PanelName    string  `json:"panelName"`
	PanelVersion string  `json:"panelVersion"`
	Version      string  `json:"version"`
	Hostname     string  `json:"hostname"`
	OS           string  `json:"os"`
	Kernel       string  `json:"kernel"`
	Arch         string  `json:"arch"`
	CPUCores     int     `json:"cpuCores"`
	CPUPercent   float64 `json:"cpuPercent"`
	UptimeSec    float64 `json:"uptimeSec"`
	Load1        float64 `json:"load1"`
	Load5        float64 `json:"load5"`
	Load15       float64 `json:"load15"`
	MemTotal     uint64  `json:"memTotal"`
	MemUsed      uint64  `json:"memUsed"`
	DiskTotal    uint64  `json:"diskTotal"`
	DiskUsed     uint64  `json:"diskUsed"`
	NetRxBytes   uint64  `json:"netRxBytes"`
	NetTxBytes   uint64  `json:"netTxBytes"`
}

type ClusterHost struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	URL                 string            `json:"url,omitempty"`
	Bare                bool              `json:"bare,omitempty"`
	Note                string            `json:"note,omitempty"`
	Group               string            `json:"group,omitempty"`
	ExpiryDate          string            `json:"expiryDate,omitempty"`
	Price               string            `json:"price,omitempty"`
	IsLocal             bool              `json:"isLocal"`
	Status              string            `json:"status"` // online | degraded | offline
	Error               string            `json:"error,omitempty"`
	ConsecutiveFailures int               `json:"consecutiveFailures"`
	LatencyMs           int64             `json:"latencyMs"`
	LastSuccessAt       int64             `json:"lastSuccessAt,omitempty"`
	LastCheckedAt       int64             `json:"lastCheckedAt"`
	AddedAt             int64             `json:"addedAt,omitempty"`
	Telemetry           *ClusterTelemetry `json:"telemetry,omitempty"`
}

type clusterCache struct {
	mu         sync.Mutex
	at         time.Time
	version    uint64
	hosts      []ClusterHost
	refreshing bool
	done       chan struct{}
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (c *Core) loadClusterState() error {
	c.clusterMu.Lock()
	defer c.clusterMu.Unlock()
	st := clusterState{}
	if err := c.store.Get(clusterStateKey, &st); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if st.Version == 0 {
		st.Version = 1
	}
	if st.Nodes == nil {
		st.Nodes = []ClusterNode{}
	}
	if st.Tokens == nil {
		st.Tokens = map[string]ClusterAuthorizedCenter{}
	}
	if st.Details == nil {
		st.Details = map[string]ClusterHostDetails{}
	}
	if st.JoinKeys == nil {
		st.JoinKeys = map[string]ClusterJoinKey{}
	}
	if st.BareKeys == nil {
		st.BareKeys = map[string]ClusterBareKey{}
	}
	// Migrate the earlier split keys once, if present.
	if len(st.Nodes) == 0 && len(st.Tokens) == 0 {
		var oldNodes []ClusterNode
		var oldTokens map[string]ClusterAuthorizedCenter
		_ = c.store.Get(clusterLegacyNodesKey, &oldNodes)
		_ = c.store.Get(clusterLegacyTokensKey, &oldTokens)
		if len(oldNodes) > 0 {
			st.Nodes = oldNodes
		}
		if len(oldTokens) > 0 {
			st.Tokens = oldTokens
		}
		if len(oldNodes) > 0 || len(oldTokens) > 0 {
			st.Version++
		}
	}
	c.cluster = st
	c.clusterLast = map[string]ClusterHost{}
	return c.persistClusterLocked()
}

func (c *Core) persistClusterLocked() error {
	return c.store.Set(clusterStateKey, c.cluster)
}

func (c *Core) clusterVersion() uint64 {
	c.clusterMu.Lock()
	defer c.clusterMu.Unlock()
	return c.cluster.Version
}

// clusterCheckVersion returns a conflict error when expected is non-zero and
// does not match the current resource version.
func (c *Core) clusterCheckVersion(expected uint64) error {
	if expected == 0 {
		return nil
	}
	if cur := c.clusterVersion(); cur != expected {
		return fmt.Errorf("集群配置已被其他操作修改（当前版本 %d），请刷新后重试", cur)
	}
	return nil
}

func validDetailField(value string, max int, label string) (string, error) {
	v := strings.TrimSpace(value)
	if len([]rune(v)) > max {
		return "", fmt.Errorf("%s最多 %d 个字符", label, max)
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%s不能包含控制字符", label)
		}
	}
	return v, nil
}

func validExpiryDate(value string) (string, error) {
	v := strings.TrimSpace(value)
	if v == "" {
		return "", nil
	}
	if len(v) != 10 {
		return "", fmt.Errorf("到期日期格式必须为 YYYY-MM-DD")
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil || t.Format("2006-01-02") != v {
		return "", fmt.Errorf("到期日期格式必须为 YYYY-MM-DD")
	}
	return v, nil
}

func detailName(d ClusterHostDetails, fallback string) string {
	if d.Name != "" {
		return d.Name
	}
	return fallback
}

// --- admin: hosts ------------------------------------------------------------

func (c *Core) handleClusterHosts(w http.ResponseWriter, r *http.Request, actx *authContext) {
	force := r.URL.Query().Get("refresh") == "1"
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	items, checkedAt, cached, ver := c.clusterHostsSnapshot(ctx, force)
	summary := map[string]any{"total": len(items), "online": 0, "degraded": 0, "offline": 0, "avgLatencyMs": int64(0)}
	var latSum int64
	var latN int
	for _, h := range items {
		switch h.Status {
		case "online":
			summary["online"] = summary["online"].(int) + 1
			latSum += h.LatencyMs
			latN++
		case "degraded":
			summary["degraded"] = summary["degraded"].(int) + 1
		default:
			summary["offline"] = summary["offline"].(int) + 1
		}
	}
	if latN > 0 {
		summary["avgLatencyMs"] = latSum / int64(latN)
	}
	c.mu.RLock()
	panelName := c.settings.PanelName
	c.mu.RUnlock()
	httpx.OK(w, map[string]any{
		"items": items, "max": clusterMaxHosts, "nodeId": c.nodeID,
		"panelName": panelName, "resourceVersion": ver,
		"checkedAt": checkedAt, "cached": cached, "summary": summary,
	})
}

// clusterHostsSnapshot serves cached snapshots for up to clusterCacheTTL and
// merges concurrent refreshes so parallel browser tabs do not multiply polling.
func (c *Core) clusterHostsSnapshot(ctx context.Context, force bool) ([]ClusterHost, int64, bool, uint64) {
	ver := c.clusterVersion()
	cc := &c.clusterCache
	cc.mu.Lock()
	if !force && !cc.at.IsZero() && cc.version == ver && time.Since(cc.at) < clusterCacheTTL {
		hosts := append([]ClusterHost(nil), cc.hosts...)
		checked := cc.at.Unix()
		cc.mu.Unlock()
		return hosts, checked, true, ver
	}
	if cc.refreshing {
		done := cc.done
		cc.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return []ClusterHost{}, time.Now().Unix(), false, ver
		}
		cc.mu.Lock()
		hosts := append([]ClusterHost(nil), cc.hosts...)
		checked := cc.at.Unix()
		v := cc.version
		cc.mu.Unlock()
		return hosts, checked, false, v
	}
	cc.refreshing = true
	done := make(chan struct{})
	cc.done = done
	cc.mu.Unlock()

	hosts := c.collectClusterHosts(ctx)
	now := time.Now()
	curVer := c.clusterVersion()
	cc.mu.Lock()
	cc.at = now
	cc.hosts = append([]ClusterHost(nil), hosts...)
	cc.version = curVer
	cc.refreshing = false
	close(done)
	cc.mu.Unlock()
	return hosts, now.Unix(), false, curVer
}

func (c *Core) collectClusterHosts(ctx context.Context) []ClusterHost {
	c.mu.RLock()
	panelName := c.settings.PanelName
	c.mu.RUnlock()

	c.clusterMu.Lock()
	nodes := append([]ClusterNode(nil), c.cluster.Nodes...)
	details := make(map[string]ClusterHostDetails, len(c.cluster.Details))
	for k, v := range c.cluster.Details {
		details[k] = v
	}
	last := make(map[string]ClusterHost, len(c.clusterLast))
	for k, v := range c.clusterLast {
		last[k] = v
	}
	c.clusterMu.Unlock()

	now := time.Now().Unix()
	hosts := make([]ClusterHost, 0, len(nodes)+1)

	local := ClusterHost{ID: "local", IsLocal: true, LastCheckedAt: now}
	d := details["local"]
	local.Name = detailName(d, panelName)
	local.Note, local.Group, local.ExpiryDate, local.Price = d.Note, d.Group, d.ExpiryDate, d.Price
	start := time.Now()
	data, err := c.agentCall(http.MethodGet, "/api/v2/hosts/monitor", nil)
	local.LatencyMs = time.Since(start).Milliseconds()
	if err == nil {
		var tel ClusterTelemetry
		if jerr := json.Unmarshal(data, &tel); jerr == nil {
			local.Status = "online"
			local.Telemetry = &tel
			local.LastSuccessAt = now
		} else {
			err = errors.New("invalid local telemetry")
		}
	}
	if err != nil {
		local.Error = err.Error()
		local.Status = "offline"
	}
	hosts = append(hosts, local)

	results := make([]ClusterHost, len(nodes))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, n := range nodes {
		if n.Bare {
			results[i] = c.bareClusterHost(n, details[n.ID])
			continue
		}
		wg.Add(1)
		go func(i int, n ClusterNode) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				h := c.baseRemoteHost(n, details[n.ID])
				h.Status = "offline"
				h.Error = "timeout"
				h.LastCheckedAt = time.Now().Unix()
				results[i] = h
				return
			}
			results[i] = c.fetchRemoteHost(ctx, n, details[n.ID])
		}(i, n)
	}
	wg.Wait()

	merge := func(h *ClusterHost) {
		prev, ok := last[h.ID]
		if h.Status == "online" {
			h.ConsecutiveFailures = 0
			c.clusterMu.Lock()
			c.clusterLast[h.ID] = *h
			c.clusterMu.Unlock()
			return
		}
		h.ConsecutiveFailures = 1
		if ok {
			h.ConsecutiveFailures = prev.ConsecutiveFailures + 1
			if prev.Telemetry != nil {
				h.Status = "degraded"
				h.Telemetry = prev.Telemetry
				h.LastSuccessAt = prev.LastSuccessAt
			}
		}
		c.clusterMu.Lock()
		c.clusterLast[h.ID] = *h
		c.clusterMu.Unlock()
	}
	merge(&hosts[0])
	for i := range results {
		merge(&results[i])
	}
	return append(hosts, results...)
}

func (c *Core) baseRemoteHost(n ClusterNode, d ClusterHostDetails) ClusterHost {
	return ClusterHost{
		ID: n.ID, Name: detailName(d, n.Name), URL: n.URL, Bare: n.Bare,
		Note: d.Note, Group: d.Group, ExpiryDate: d.ExpiryDate, Price: d.Price, AddedAt: n.AddedAt,
	}
}

func (c *Core) bareClusterHost(n ClusterNode, d ClusterHostDetails) ClusterHost {
	h := c.baseRemoteHost(n, d)
	now := time.Now().Unix()
	h.LastCheckedAt = now
	if n.LastSeen > 0 {
		h.LastSuccessAt = n.LastSeen
	}
	if n.Telemetry != nil {
		tel := *n.Telemetry
		tel.NodeID = n.ID
		if tel.PanelName == "" {
			tel.PanelName = detailName(d, n.Name)
		}
		h.Telemetry = &tel
	}
	age := now - n.LastSeen
	switch {
	case n.LastSeen > 0 && age <= 120 && n.Telemetry != nil:
		h.Status = "online"
	case n.LastSeen > 0 && age <= 600 && n.Telemetry != nil:
		h.Status = "degraded"
		h.Error = fmt.Sprintf("最近上报于 %d 秒前", age)
	default:
		h.Status = "offline"
		h.Error = "节点尚未上报遥测数据"
	}
	return h
}

func (c *Core) fetchRemoteHost(ctx context.Context, n ClusterNode, d ClusterHostDetails) ClusterHost {
	h := c.baseRemoteHost(n, d)
	h.LastCheckedAt = time.Now().Unix()
	secret, err := auth.DecryptSecret(c.master, n.TokenEnc)
	if err != nil {
		h.Status = "offline"
		h.Error = "cannot decrypt node credential"
		return h
	}
	client := &http.Client{Timeout: 4 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(n.URL, "/")+"/api/v2/cluster/telemetry", nil)
	if err != nil {
		h.Status = "offline"
		h.Error = err.Error()
		return h
	}
	req.Header.Set("X-CPanel-Cluster-Token", secret)
	start := time.Now()
	resp, err := client.Do(req)
	h.LatencyMs = time.Since(start).Milliseconds()
	h.LastCheckedAt = time.Now().Unix()
	if err != nil {
		h.Status = "offline"
		h.Error = err.Error()
		return h
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		h.Status = "offline"
		h.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return h
	}
	var env struct {
		Code    int              `json:"code"`
		Message string           `json:"message"`
		Data    ClusterTelemetry `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Code != http.StatusOK {
		h.Status = "offline"
		h.Error = env.Message
		if h.Error == "" {
			h.Error = "invalid telemetry response"
		}
		return h
	}
	if env.Data.Version == "" {
		env.Data.Version = env.Data.PanelVersion
	}
	h.Status = "online"
	h.Telemetry = &env.Data
	h.LastSuccessAt = h.LastCheckedAt
	if h.Name == "" {
		h.Name = env.Data.PanelName
	}
	if h.Name == "" {
		h.Name = env.Data.Hostname
	}
	return h
}

func validClusterURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 {
		return "", fmt.Errorf("地址不能为空且不超过 512 字符")
	}
	if strings.ContainsAny(raw, "\r\n\x00") {
		return "", fmt.Errorf("地址包含非法字符")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("地址格式不正确")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("地址必须以 http:// 或 https:// 开头")
	}
	if u.Host == "" || u.User != nil {
		return "", fmt.Errorf("地址必须包含主机名且不能带用户信息")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("地址不能包含查询参数或片段")
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host+strings.TrimRight(u.Path, "/"), "/"), nil
}

func (c *Core) handleClusterAddHost(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		Key             string `json:"key"`
		Name            string `json:"name"`
		URL             string `json:"url"`
		Code            string `json:"code"`
		Note            string `json:"note"`
		ExpectedVersion uint64 `json:"expectedVersion"`
	}
	if err := httpx.Decode(r, 16384, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if err := c.clusterCheckVersion(req.ExpectedVersion); err != nil {
		httpx.Err(w, http.StatusConflict, err.Error())
		return
	}
	var nodeURL, code, accessKey, nameRaw string
	if key := strings.TrimSpace(req.Key); key != "" {
		join, err := decodeJoinKey(key)
		if err != nil {
			httpx.Err(w, http.StatusBadRequest, err.Error())
			return
		}
		nodeURL, code, accessKey, nameRaw = join.URL, join.Code, join.AccessKey, join.Name
		if strings.TrimSpace(req.Name) != "" {
			nameRaw = req.Name
		}
	} else {
		var err error
		nodeURL, err = validClusterURL(req.URL)
		if err != nil {
			httpx.Err(w, http.StatusBadRequest, err.Error())
			return
		}
		code = strings.ToUpper(strings.TrimSpace(req.Code))
		if code == "" {
			httpx.Err(w, http.StatusBadRequest, "接入密钥不能为空")
			return
		}
		if !validEnrollCode(code) {
			httpx.Err(w, http.StatusBadRequest, "接入码格式不正确")
			return
		}
		nameRaw = req.Name
	}
	name, err := validDetailField(nameRaw, clusterNameLen, "节点名称")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	note, err := validDetailField(req.Note, clusterNoteLen, "备注")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	c.mu.RLock()
	centerName := c.settings.PanelName
	c.mu.RUnlock()
	body, _ := json.Marshal(map[string]string{"code": code, "accessKey": accessKey, "centerName": centerName})
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Post(nodeURL+"/api/v2/cluster/enroll", "application/json", strings.NewReader(string(body)))
	if err != nil {
		httpx.Err(w, http.StatusBadGateway, "无法连接节点: "+err.Error())
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			NodeID  string `json:"nodeId"`
			Name    string `json:"name"`
			Token   string `json:"token"`
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		httpx.Err(w, http.StatusBadGateway, "节点返回无效响应")
		return
	}
	if env.Code != http.StatusOK || env.Data.Token == "" || env.Data.NodeID == "" {
		msg := env.Message
		if msg == "" {
			msg = fmt.Sprintf("节点拒绝接入 (code %d)", env.Code)
		}
		httpx.Err(w, http.StatusBadRequest, msg)
		return
	}
	if name == "" {
		name = env.Data.Name
	}
	if name == "" {
		name = "远程节点"
	}
	enc, err := auth.EncryptSecret(c.master, env.Data.Token)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	node := ClusterNode{ID: env.Data.NodeID, Name: name, URL: nodeURL, TokenEnc: enc, AddedAt: time.Now().Unix()}

	c.clusterMu.Lock()
	if len(c.cluster.Nodes) >= clusterMaxHosts {
		c.clusterMu.Unlock()
		httpx.Err(w, http.StatusBadRequest, fmt.Sprintf("最多接入 %d 台远程节点", clusterMaxHosts))
		return
	}
	for _, n := range c.cluster.Nodes {
		if n.ID == node.ID || n.URL == node.URL {
			c.clusterMu.Unlock()
			httpx.Err(w, http.StatusBadRequest, "该节点已接入")
			return
		}
	}
	c.cluster.Nodes = append(c.cluster.Nodes, node)
	c.cluster.Details[node.ID] = ClusterHostDetails{Name: name, Note: note, Group: "默认分组"}
	c.cluster.Version++
	err = c.persistClusterLocked()
	ver := c.cluster.Version
	c.clusterMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"node": map[string]any{"id": node.ID, "name": name, "url": node.URL, "note": note, "addedAt": node.AddedAt}, "resourceVersion": ver})
}

func (c *Core) handleClusterUpdateHost(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ID              string `json:"id"`
		Name            string `json:"name"`
		Note            string `json:"note"`
		Group           string `json:"group"`
		ExpiryDate      string `json:"expiryDate"`
		Price           string `json:"price"`
		ExpectedVersion uint64 `json:"expectedVersion"`
	}
	if err := httpx.Decode(r, 8192, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		httpx.Err(w, http.StatusBadRequest, "节点 ID 不能为空")
		return
	}
	name, err := validDetailField(req.Name, clusterNameLen, "节点名称")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	note, err := validDetailField(req.Note, clusterNoteLen, "备注")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	group, err := validDetailField(req.Group, 32, "分组")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	price, err := validDetailField(req.Price, clusterPriceLen, "价格")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	expiry, err := validExpiryDate(req.ExpiryDate)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := c.clusterCheckVersion(req.ExpectedVersion); err != nil {
		httpx.Err(w, http.StatusConflict, err.Error())
		return
	}
	c.clusterMu.Lock()
	if id != "local" {
		found := false
		for _, n := range c.cluster.Nodes {
			if n.ID == id {
				found = true
				break
			}
		}
		if !found {
			c.clusterMu.Unlock()
			httpx.Err(w, http.StatusNotFound, "节点不存在")
			return
		}
	}
	d := ClusterHostDetails{Name: name, Note: note, Group: group, ExpiryDate: expiry, Price: price}
	if d == (ClusterHostDetails{}) {
		delete(c.cluster.Details, id)
	} else {
		c.cluster.Details[id] = d
	}
	c.cluster.Version++
	err = c.persistClusterLocked()
	ver := c.cluster.Version
	c.clusterMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"id": id, "details": d, "resourceVersion": ver})
}

func (c *Core) handleClusterDeleteHost(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ID              string `json:"id"`
		ExpectedVersion uint64 `json:"expectedVersion"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if req.ID == "" || req.ID == "local" {
		httpx.Err(w, http.StatusBadRequest, "不能删除本机节点")
		return
	}
	if err := c.clusterCheckVersion(req.ExpectedVersion); err != nil {
		httpx.Err(w, http.StatusConflict, err.Error())
		return
	}
	c.clusterMu.Lock()
	out := make([]ClusterNode, 0, len(c.cluster.Nodes))
	found := false
	for _, n := range c.cluster.Nodes {
		if n.ID == req.ID {
			found = true
			continue
		}
		out = append(out, n)
	}
	if !found {
		c.clusterMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "节点不存在")
		return
	}
	c.cluster.Nodes = out
	delete(c.cluster.Details, req.ID)
	delete(c.clusterLast, req.ID)
	c.cluster.Version++
	err := c.persistClusterLocked()
	ver := c.cluster.Version
	c.clusterMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"message": "deleted", "resourceVersion": ver})
}

// --- admin: enrollment code + authorized centers ------------------------------

func (c *Core) resolveClusterNodeURL(r *http.Request, address string) (string, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		if proto := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])); proto == "http" || proto == "https" {
			scheme = proto
		}
		address = scheme + "://" + r.Host
	}
	return validClusterURL(address)
}

func (c *Core) handleClusterEnrollCode(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		Address string `json:"address"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
			return
		}
	}
	address := strings.TrimSpace(req.Address)
	nodeURL, err := c.resolveClusterNodeURL(r, address)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, "节点地址无效，请从其他面板可访问的地址打开本页面后重试: "+err.Error())
		return
	}
	raw := strings.ToUpper(auth.RandomToken(4))
	code := raw[:4] + "-" + raw[4:]
	expires := time.Now().Add(clusterCodeTTL)
	c.mu.RLock()
	panelName := c.settings.PanelName
	c.mu.RUnlock()
	key, err := encodeJoinKey(nodeURL, code, panelName, c.nodeID)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	c.clusterMu.Lock()
	c.clusterCode = clusterCode{Code: code, ExpiresAt: expires}
	c.clusterMu.Unlock()
	httpx.OK(w, map[string]any{"code": code, "key": key, "address": nodeURL, "expiresAt": expires.Unix(), "ttlSeconds": int(clusterCodeTTL.Seconds()), "nodeId": c.nodeID})
}

// --- admin: reusable dynamic join keys (cPanel dynamic key idea) ------------

func (c *Core) handleClusterJoinKeys(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.clusterMu.Lock()
	items := make([]map[string]any, 0, len(c.cluster.JoinKeys))
	for _, k := range c.cluster.JoinKeys {
		items = append(items, map[string]any{"id": k.ID, "name": k.Name, "preview": k.Preview, "createdAt": k.CreatedAt, "lastUsedAt": k.LastUsed})
	}
	ver := c.cluster.Version
	c.clusterMu.Unlock()
	httpx.OK(w, map[string]any{"items": items, "resourceVersion": ver})
}

func (c *Core) handleClusterCreateJoinKey(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		Name            string `json:"name"`
		Address         string `json:"address"`
		ExpectedVersion uint64 `json:"expectedVersion"`
	}
	if err := httpx.Decode(r, 8192, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if err := c.clusterCheckVersion(req.ExpectedVersion); err != nil {
		httpx.Err(w, http.StatusConflict, err.Error())
		return
	}
	name, err := validDetailField(req.Name, 32, "密钥名称")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, err.Error())
		return
	}
	if name == "" {
		name = "动态接入密钥"
	}
	nodeURL, err := c.resolveClusterNodeURL(r, req.Address)
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, "节点地址无效，请从其他面板可访问的地址打开本页面后重试: "+err.Error())
		return
	}
	c.mu.RLock()
	panelName := c.settings.PanelName
	c.mu.RUnlock()
	secret := newDynamicSecret()
	key, err := encodeJoinKeyV2(nodeURL, secret, panelName, c.nodeID)
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	hash := tokenHash(secret)
	preview := secret
	if len(preview) > 10 {
		preview = preview[:10] + "…"
	}
	item := ClusterJoinKey{ID: "jk-" + auth.RandomToken(4), Name: name, Hash: hash, Preview: preview, CreatedAt: time.Now().Unix()}
	c.clusterMu.Lock()
	if len(c.cluster.JoinKeys) >= clusterMaxJoinKeys {
		c.clusterMu.Unlock()
		httpx.Err(w, http.StatusBadRequest, fmt.Sprintf("最多创建 %d 个动态接入密钥", clusterMaxJoinKeys))
		return
	}
	c.cluster.JoinKeys[item.ID] = item
	c.cluster.Version++
	err = c.persistClusterLocked()
	ver := c.cluster.Version
	c.clusterMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"id": item.ID, "name": item.Name, "key": key, "preview": preview, "address": nodeURL, "createdAt": item.CreatedAt, "resourceVersion": ver})
}

func (c *Core) handleClusterDeleteJoinKey(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ID              string `json:"id"`
		ExpectedVersion uint64 `json:"expectedVersion"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if err := c.clusterCheckVersion(req.ExpectedVersion); err != nil {
		httpx.Err(w, http.StatusConflict, err.Error())
		return
	}
	c.clusterMu.Lock()
	if _, ok := c.cluster.JoinKeys[req.ID]; !ok {
		c.clusterMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "动态接入密钥不存在")
		return
	}
	delete(c.cluster.JoinKeys, req.ID)
	c.cluster.Version++
	err := c.persistClusterLocked()
	ver := c.cluster.Version
	c.clusterMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"message": "deleted", "resourceVersion": ver})
}

func (c *Core) handleClusterTokens(w http.ResponseWriter, r *http.Request, actx *authContext) {
	c.clusterMu.Lock()
	items := make([]map[string]any, 0, len(c.cluster.Tokens))
	for hash, t := range c.cluster.Tokens {
		items = append(items, map[string]any{"id": hash[:16], "name": t.Name, "createdAt": t.CreatedAt, "lastUsedAt": t.LastUsed})
	}
	ver := c.cluster.Version
	c.clusterMu.Unlock()
	httpx.OK(w, map[string]any{"items": items, "resourceVersion": ver})
}

func (c *Core) handleClusterRevokeToken(w http.ResponseWriter, r *http.Request, actx *authContext) {
	var req struct {
		ID              string `json:"id"`
		ExpectedVersion uint64 `json:"expectedVersion"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	if len(req.ID) < 8 {
		httpx.Err(w, http.StatusBadRequest, "invalid token id")
		return
	}
	if err := c.clusterCheckVersion(req.ExpectedVersion); err != nil {
		httpx.Err(w, http.StatusConflict, err.Error())
		return
	}
	c.clusterMu.Lock()
	found := false
	for hash := range c.cluster.Tokens {
		if strings.HasPrefix(hash, req.ID) {
			delete(c.cluster.Tokens, hash)
			found = true
			break
		}
	}
	if !found {
		c.clusterMu.Unlock()
		httpx.Err(w, http.StatusNotFound, "授权记录不存在")
		return
	}
	c.cluster.Version++
	err := c.persistClusterLocked()
	ver := c.cluster.Version
	c.clusterMu.Unlock()
	if err != nil {
		httpx.Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.OK(w, map[string]any{"message": "revoked", "resourceVersion": ver})
}

// --- public node endpoints (used by a remote center) -------------------------

func (c *Core) handleClusterEnroll(w http.ResponseWriter, r *http.Request) {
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
		Code       string `json:"code"`
		AccessKey  string `json:"accessKey"`
		CenterName string `json:"centerName"`
	}
	if err := httpx.Decode(r, 4096, &req); err != nil {
		httpx.StatusErr(w, http.StatusBadRequest, http.StatusBadRequest, "invalid request")
		return
	}
	valid := false
	dynamicKeyID := ""
	c.clusterMu.Lock()
	if ak := strings.TrimSpace(req.AccessKey); ak != "" {
		hash := tokenHash(ak)
		for id, k := range c.cluster.JoinKeys {
			if auth.ConstantTimeEqual(k.Hash, hash) {
				valid = true
				dynamicKeyID = id
				break
			}
		}
	} else {
		code := strings.ToUpper(strings.TrimSpace(req.Code))
		valid = c.clusterCode.Code != "" && time.Now().Before(c.clusterCode.ExpiresAt) && auth.ConstantTimeEqual(code, c.clusterCode.Code)
		if valid {
			c.clusterCode = clusterCode{}
		}
	}
	c.clusterMu.Unlock()
	if !valid {
		c.clusterTrack.RecordFailure(ip)
		httpx.StatusErr(w, http.StatusUnauthorized, http.StatusUnauthorized, "invalid, used or expired enrollment credential")
		return
	}
	c.clusterTrack.Reset(ip)
	centerName, err := validDetailField(req.CenterName, clusterNameLen, "控制端名称")
	if err != nil || centerName == "" {
		centerName = "未命名控制端"
	}
	token := auth.RandomToken(24)
	hash := tokenHash(token)
	c.clusterMu.Lock()
	if len(c.cluster.Tokens) >= clusterMaxCenters {
		c.clusterMu.Unlock()
		httpx.StatusErr(w, http.StatusTooManyRequests, http.StatusTooManyRequests, "too many authorized centers")
		return
	}
	if dynamicKeyID != "" {
		if k, ok := c.cluster.JoinKeys[dynamicKeyID]; ok {
			k.LastUsed = time.Now().Unix()
			c.cluster.JoinKeys[dynamicKeyID] = k
		}
	}
	c.cluster.Tokens[hash] = ClusterAuthorizedCenter{Hash: hash, Name: centerName, CreatedAt: time.Now().Unix()}
	c.cluster.Version++
	err = c.persistClusterLocked()
	c.clusterMu.Unlock()
	if err != nil {
		httpx.StatusErr(w, http.StatusInternalServerError, http.StatusInternalServerError, "cannot persist state")
		return
	}
	c.mu.RLock()
	panelName := c.settings.PanelName
	c.mu.RUnlock()
	httpx.OK(w, map[string]any{"nodeId": c.nodeID, "name": panelName, "token": token, "version": version.Version})
}

func (c *Core) handleClusterTelemetry(w http.ResponseWriter, r *http.Request) {
	if !c.ipAllowed(httpx.ClientIP(r)) {
		httpx.StatusErr(w, http.StatusForbidden, http.StatusForbidden, "your IP address is not allowed")
		return
	}
	token := strings.TrimSpace(r.Header.Get("X-CPanel-Cluster-Token"))
	if token == "" {
		httpx.StatusErr(w, http.StatusUnauthorized, http.StatusUnauthorized, "missing cluster token")
		return
	}
	hash := tokenHash(token)
	c.clusterMu.Lock()
	center, ok := c.cluster.Tokens[hash]
	if ok {
		center.LastUsed = time.Now().Unix()
		c.cluster.Tokens[hash] = center
		_ = c.persistClusterLocked()
	}
	c.clusterMu.Unlock()
	if !ok {
		httpx.StatusErr(w, http.StatusUnauthorized, http.StatusUnauthorized, "invalid cluster token")
		return
	}
	data, err := c.agentCall(http.MethodGet, "/api/v2/hosts/monitor", nil)
	if err != nil {
		httpx.WriteJSON(w, http.StatusOK, httpx.Envelope{Code: http.StatusBadGateway, Message: "local agent unavailable: " + err.Error()})
		return
	}
	var tel ClusterTelemetry
	if err := json.Unmarshal(data, &tel); err != nil {
		httpx.WriteJSON(w, http.StatusOK, httpx.Envelope{Code: http.StatusBadGateway, Message: "invalid local telemetry"})
		return
	}
	c.mu.RLock()
	tel.PanelName = c.settings.PanelName
	c.mu.RUnlock()
	tel.NodeID = c.nodeID
	tel.PanelVersion = version.Version
	tel.Version = version.Version
	httpx.OK(w, tel)
}
