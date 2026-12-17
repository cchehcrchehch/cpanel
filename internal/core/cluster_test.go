package core

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"qdpanel/internal/config"
	"qdpanel/internal/httpx"
	"qdpanel/internal/store"
)

func newClusterTestCore(t *testing.T) (*Core, string) {
	t.Helper()
	cfg := &config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0", FileRoots: "/"}
	cfg.SocketPath = filepath.Join(cfg.DataDir, "agent.sock")
	st, err := store.Open(filepath.Join(cfg.DataDir, "core.json"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	// Fake local agent over the same Unix socket the real agent uses.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v2/hosts/monitor", func(w http.ResponseWriter, r *http.Request) {
		httpx.OK(w, map[string]any{
			"hostname": "fake-node", "os": "TestOS", "kernel": "6.1-test", "arch": "arm64",
			"cpuCores": 4, "cpuPercent": 12.5, "uptimeSec": 3600, "load1": 0.5, "load5": 0.4, "load15": 0.3,
			"memTotal": 1000, "memUsed": 400, "diskTotal": 2000, "diskUsed": 1000,
			"netRxBytes": 11, "netTxBytes": 22,
		})
	})
	ln, err := net.Listen("unix", cfg.SocketPath)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return c, c.InitialPassword()
}

func loginTestSession(t *testing.T, baseURL, password string) (*http.Client, string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	status, res := doJSON(t, client, "POST", baseURL+"/api/v2/core/auth/login", map[string]string{"name": "admin", "password": password}, nil)
	if status != 200 || res.Code != 200 {
		t.Fatalf("login failed: %d %+v", status, res)
	}
	var data struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.Unmarshal(res.Data, &data)
	return client, data.CSRFToken
}

type hostResp struct {
	Items           []ClusterHost `json:"items"`
	Max             int           `json:"max"`
	NodeID          string        `json:"nodeId"`
	ResourceVersion uint64        `json:"resourceVersion"`
	Cached          bool          `json:"cached"`
	CheckedAt       int64         `json:"checkedAt"`
}

func hostList(t *testing.T, client *http.Client, base string) (hostResp, []ClusterHost) {
	t.Helper()
	status, res := doJSON(t, client, "GET", base+"/api/v2/core/cluster/hosts", nil, nil)
	if status != 200 || res.Code != 200 {
		t.Fatalf("list hosts: %d %+v", status, res)
	}
	var out hostResp
	_ = json.Unmarshal(res.Data, &out)
	return out, out.Items
}

func TestClusterManagementFlow(t *testing.T) {
	c, password := newClusterTestCore(t)
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()
	client, csrf := loginTestSession(t, srv.URL, password)
	csrfHeader := map[string]string{"X-CSRF-Token": csrf}
	anon := &http.Client{}

	// 1) local node is always present; snapshot cache works.
	hr, hosts := hostList(t, client, srv.URL)
	if len(hosts) != 1 || !hosts[0].IsLocal || hosts[0].Status != "online" || hosts[0].Telemetry == nil || hosts[0].Telemetry.Hostname != "fake-node" {
		t.Fatalf("initial hosts = %+v", hosts)
	}
	if hr.ResourceVersion == 0 || hr.Max != 100 || hr.NodeID == "" {
		t.Fatalf("host resp = %+v", hr)
	}
	hr2, _ := hostList(t, client, srv.URL)
	if !hr2.Cached || hr2.ResourceVersion != hr.ResourceVersion {
		t.Fatalf("expected cached snapshot, got %+v", hr2)
	}
	ver := hr.ResourceVersion

	// 2) update host details (local) with optimistic version.
	status, res := doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/hosts/update", map[string]any{
		"id": "local", "name": "主控节点", "note": "核心机房", "expiryDate": "2027-01-31", "price": "￥20/月",
		"expectedVersion": ver,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("update details: %d %+v", status, res)
	}
	var upd struct {
		ResourceVersion uint64 `json:"resourceVersion"`
	}
	_ = json.Unmarshal(res.Data, &upd)
	if upd.ResourceVersion != ver+1 {
		t.Fatalf("version after update = %d, want %d", upd.ResourceVersion, ver+1)
	}
	// stale version must conflict
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/hosts/update", map[string]any{
		"id": "local", "name": "x", "expectedVersion": ver,
	}, csrfHeader)
	if res.Code != 409 {
		t.Fatalf("stale version code = %d, want 409", res.Code)
	}
	// invalid date rejected
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/hosts/update", map[string]any{
		"id": "local", "name": "x", "expiryDate": "2027-13-40", "expectedVersion": upd.ResourceVersion,
	}, csrfHeader)
	if res.Code != 400 {
		t.Fatalf("invalid date code = %d, want 400", res.Code)
	}
	_, hosts = hostList(t, client, srv.URL)
	if hosts[0].Name != "主控节点" || hosts[0].ExpiryDate != "2027-01-31" || hosts[0].Price != "￥20/月" || hosts[0].Note != "核心机房" {
		t.Fatalf("updated local host = %+v", hosts[0])
	}

	// 3) one-time enrollment code -> remote center exchange -> telemetry.
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/enroll-code", map[string]any{"address": srv.URL}, csrfHeader)
	var codeData struct {
		Code      string `json:"code"`
		Key       string `json:"key"`
		Address   string `json:"address"`
		ExpiresAt int64  `json:"expiresAt"`
		NodeID    string `json:"nodeId"`
	}
	_ = json.Unmarshal(res.Data, &codeData)
	if status != 200 || codeData.Code == "" || codeData.ExpiresAt == 0 {
		t.Fatalf("enroll-code: %d %+v", status, res)
	}
	if !strings.HasPrefix(codeData.Key, clusterJoinKeyPrefix) || codeData.Address != srv.URL {
		t.Fatalf("join key/address = %q / %q", codeData.Key, codeData.Address)
	}
	join, err := decodeJoinKey(codeData.Key)
	if err != nil || join.URL != srv.URL || join.Code != codeData.Code || join.NodeID != codeData.NodeID || join.Name != "QdPanel" {
		t.Fatalf("decoded join key = %+v, err=%v", join, err)
	}
	status, res = doJSON(t, anon, "POST", srv.URL+"/api/v2/cluster/enroll", map[string]string{"code": codeData.Code, "centerName": "TestCenter"}, nil)
	if status != 200 || res.Code != 200 {
		t.Fatalf("enroll: %d %+v", status, res)
	}
	var enrollData struct {
		NodeID string `json:"nodeId"`
		Token  string `json:"token"`
	}
	_ = json.Unmarshal(res.Data, &enrollData)
	if enrollData.Token == "" || enrollData.NodeID != codeData.NodeID {
		t.Fatalf("enroll data = %+v", enrollData)
	}
	status, _ = doJSON(t, anon, "POST", srv.URL+"/api/v2/cluster/enroll", map[string]string{"code": codeData.Code}, nil)
	if status != 401 {
		t.Fatalf("reused code status = %d, want 401", status)
	}
	status, res = doJSON(t, anon, "GET", srv.URL+"/api/v2/cluster/telemetry", nil, nil)
	if status != 401 {
		t.Fatalf("telemetry without token = %d, want 401", status)
	}
	status, res = doJSON(t, anon, "GET", srv.URL+"/api/v2/cluster/telemetry", nil, map[string]string{"X-CPanel-Cluster-Token": enrollData.Token})
	if status != 200 || res.Code != 200 {
		t.Fatalf("telemetry: %d %+v", status, res)
	}
	var tel ClusterTelemetry
	_ = json.Unmarshal(res.Data, &tel)
	if tel.Hostname != "fake-node" || tel.NodeID != codeData.NodeID || tel.PanelVersion != "0.9.0" {
		t.Fatalf("telemetry = %+v", tel)
	}
	status, _ = doJSON(t, anon, "GET", srv.URL+"/api/v2/cluster/telemetry", nil, map[string]string{"X-CPanel-Cluster-Token": "bad"})
	if status != 401 {
		t.Fatalf("bad token status = %d", status)
	}

	// 4) add this panel as a remote node using only the long join key.
	hr, _ = hostList(t, client, srv.URL)
	ver = hr.ResourceVersion
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/enroll-code", map[string]any{"address": srv.URL}, csrfHeader)
	var code2 struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(res.Data, &code2)
	// malformed keys are rejected with a readable error before any network call.
	for _, badKey := range []string{"not-a-key", clusterJoinKeyPrefix + "@@@not-base64", clusterJoinKeyPrefix + "e30"} {
		_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/hosts", map[string]any{"key": badKey, "expectedVersion": ver}, csrfHeader)
		if res.Code != 400 {
			t.Fatalf("bad key %q code = %d, want 400 (%s)", badKey, res.Code, res.Message)
		}
	}
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/hosts", map[string]any{
		"key": code2.Key, "expectedVersion": ver,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("add host by key: %d %+v", status, res)
	}
	var added struct {
		ResourceVersion uint64 `json:"resourceVersion"`
		Node            struct {
			ID string `json:"id"`
		} `json:"node"`
	}
	_ = json.Unmarshal(res.Data, &added)
	remoteID := added.Node.ID
	if remoteID == "" || added.ResourceVersion <= ver {
		t.Fatalf("added = %+v (ver was %d)", added, ver)
	}
	_, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/cluster/hosts?refresh=1", nil, nil)
	var h2 hostResp
	_ = json.Unmarshal(res.Data, &h2)
	if len(h2.Items) != 2 {
		t.Fatalf("hosts = %d, want 2", len(h2.Items))
	}
	remote := h2.Items[1]
	if remote.IsLocal || remote.ID != remoteID || remote.Status != "online" || remote.Telemetry == nil || remote.Telemetry.Hostname != "fake-node" {
		t.Fatalf("remote host = %+v", remote)
	}
	if remote.Name != "QdPanel" || remote.Note != "" || remote.ConsecutiveFailures != 0 {
		t.Fatalf("remote details = %+v", remote)
	}
	currentVer := h2.ResourceVersion
	_ = currentVer

	// 5) degraded state: break the remote URL, keep last telemetry with failures.
	badLn, _ := net.Listen("tcp", "127.0.0.1:0")
	badAddr := "http://" + badLn.Addr().String()
	badLn.Close()
	c.clusterMu.Lock()
	c.cluster.Nodes[0].URL = badAddr
	c.cluster.Version++
	c.clusterMu.Unlock()
	_, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/cluster/hosts?refresh=1", nil, nil)
	_ = json.Unmarshal(res.Data, &h2)
	remote = h2.Items[1]
	if remote.Status != "degraded" || remote.Telemetry == nil || remote.Telemetry.Hostname != "fake-node" ||
		remote.ConsecutiveFailures < 1 || remote.Error == "" || remote.LastSuccessAt == 0 {
		t.Fatalf("degraded host = %+v", remote)
	}
	c.clusterMu.Lock()
	c.cluster.Nodes[0].URL = srv.URL
	c.cluster.Version++
	c.clusterMu.Unlock()
	_, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/cluster/hosts?refresh=1", nil, nil)
	_ = json.Unmarshal(res.Data, &h2)
	if h2.Items[1].Status != "online" || h2.Items[1].ConsecutiveFailures != 0 {
		t.Fatalf("recovered host = %+v", h2.Items[1])
	}

	// 6) authorized centers list / revoke.
	_, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/cluster/tokens", nil, nil)
	var tokens struct {
		Items []struct {
			ID         string `json:"id"`
			LastUsedAt int64  `json:"lastUsedAt"`
		} `json:"items"`
		ResourceVersion uint64 `json:"resourceVersion"`
	}
	_ = json.Unmarshal(res.Data, &tokens)
	if len(tokens.Items) != 2 {
		t.Fatalf("tokens = %+v", tokens)
	}
	if tokens.Items[0].LastUsedAt == 0 && tokens.Items[1].LastUsedAt == 0 {
		t.Fatalf("expected telemetry to mark lastUsedAt: %+v", tokens.Items)
	}
	tokVer := tokens.ResourceVersion
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/tokens/delete", map[string]any{
		"id": tokens.Items[0].ID, "expectedVersion": tokVer,
	}, csrfHeader)
	if res.Code != 200 {
		t.Fatalf("revoke: %d %+v", res.Code, res)
	}
	_, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/cluster/tokens", nil, nil)
	_ = json.Unmarshal(res.Data, &tokens)
	if len(tokens.Items) != 1 {
		t.Fatalf("tokens after revoke = %d", len(tokens.Items))
	}

	// 7) delete remote node; local cannot be deleted.
	hr, _ = hostList(t, client, srv.URL)
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/hosts/delete", map[string]any{
		"id": remoteID, "expectedVersion": hr.ResourceVersion,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("delete host: %d %+v", status, res)
	}
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/hosts/delete", map[string]any{"id": "local"}, csrfHeader)
	if res.Code != 400 {
		t.Fatalf("delete local code = %d, want 400", res.Code)
	}
	_, hosts = hostList(t, client, srv.URL)
	if len(hosts) != 1 {
		t.Fatalf("hosts after delete = %d", len(hosts))
	}

	// 8) invalid enrollment attempts are rate-limited per IP.
	c.clusterTrack.Reset("127.0.0.1")
	for i := 0; i < ipFreeFailures; i++ {
		status, _ = doJSON(t, anon, "POST", srv.URL+"/api/v2/cluster/enroll", map[string]string{"code": "BAD-CODE"}, nil)
		if status != 401 {
			t.Fatalf("bad code attempt %d status = %d, want 401", i, status)
		}
	}
	status, _ = doJSON(t, anon, "POST", srv.URL+"/api/v2/cluster/enroll", map[string]string{"code": "BAD-CODE"}, nil)
	if status != 429 {
		t.Fatalf("locked enrollment status = %d, want 429", status)
	}
}

func TestClusterDynamicJoinKeyAndGroup(t *testing.T) {
	c, password := newClusterTestCore(t)
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()
	client, csrf := loginTestSession(t, srv.URL, password)
	csrfHeader := map[string]string{"X-CSRF-Token": csrf}
	anon := &http.Client{}

	hr, _ := hostList(t, client, srv.URL)
	ver := hr.ResourceVersion
	status, res := doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/join-keys", map[string]any{
		"name": "动态测试", "address": srv.URL, "expectedVersion": ver,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("create join key: %d %+v", status, res)
	}
	var created struct {
		ID              string `json:"id"`
		Name            string `json:"name"`
		Key             string `json:"key"`
		Preview         string `json:"preview"`
		Address         string `json:"address"`
		ResourceVersion uint64 `json:"resourceVersion"`
	}
	_ = json.Unmarshal(res.Data, &created)
	if !strings.HasPrefix(created.Key, clusterJoinKeyPrefixV2) || created.Name != "动态测试" || created.Address != srv.URL || created.ResourceVersion != ver+1 {
		t.Fatalf("created join key = %+v", created)
	}
	jk, err := decodeJoinKey(created.Key)
	if err != nil || jk.V != 2 || jk.AccessKey == "" || jk.URL != srv.URL || jk.Name != "QdPanel" {
		t.Fatalf("decoded dynamic key = %+v, err=%v", jk, err)
	}

	// A dynamic key can enroll multiple centers until it is deleted.
	for _, name := range []string{"中心A", "中心B"} {
		status, res = doJSON(t, anon, "POST", srv.URL+"/api/v2/cluster/enroll", map[string]string{"accessKey": jk.AccessKey, "centerName": name}, nil)
		if status != 200 || res.Code != 200 {
			t.Fatalf("dynamic enroll %s: %d %+v", name, status, res)
		}
	}
	status, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/cluster/join-keys", nil, nil)
	var keyList struct {
		Items []struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			Preview    string `json:"preview"`
			LastUsedAt int64  `json:"lastUsedAt"`
		} `json:"items"`
		ResourceVersion uint64 `json:"resourceVersion"`
	}
	_ = json.Unmarshal(res.Data, &keyList)
	if status != 200 || len(keyList.Items) != 1 || keyList.Items[0].Name != "动态测试" || keyList.Items[0].LastUsedAt == 0 {
		t.Fatalf("join key list = %+v", keyList)
	}

	// Add a remote node using only the dynamic join key.
	hr, _ = hostList(t, client, srv.URL)
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/hosts", map[string]any{
		"key": created.Key, "expectedVersion": hr.ResourceVersion,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("add host by dynamic key: %d %+v", status, res)
	}

	// Node groups and cluster summary.
	_, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/cluster/hosts?refresh=1", nil, nil)
	var h2 hostResp
	_ = json.Unmarshal(res.Data, &h2)
	if len(h2.Items) != 2 || h2.Items[1].Group != "默认分组" {
		t.Fatalf("hosts after dynamic add = %+v", h2.Items)
	}
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/hosts/update", map[string]any{
		"id": "local", "name": "主控", "group": "华东-1", "expectedVersion": h2.ResourceVersion,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("update group: %d %+v", status, res)
	}
	_, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/cluster/hosts?refresh=1", nil, nil)
	var h3 struct {
		Items           []ClusterHost          `json:"items"`
		Summary         map[string]interface{} `json:"summary"`
		ResourceVersion uint64                 `json:"resourceVersion"`
	}
	_ = json.Unmarshal(res.Data, &h3)
	if len(h3.Items) != 2 || h3.Items[0].Group != "华东-1" || h3.Items[1].Group != "默认分组" {
		t.Fatalf("groups = %+v / %+v", h3.Items[0].Group, h3.Items[1].Group)
	}
	if h3.Summary["total"].(float64) != 2 || h3.Summary["online"].(float64) != 2 || h3.Summary["avgLatencyMs"] == nil {
		t.Fatalf("summary = %+v", h3.Summary)
	}

	// Deleting the dynamic key stops further enrollments.
	status, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/join-keys/delete", map[string]any{
		"id": created.ID, "expectedVersion": h3.ResourceVersion,
	}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("delete join key: %d %+v", status, res)
	}
	status, _ = doJSON(t, anon, "POST", srv.URL+"/api/v2/cluster/enroll", map[string]string{"accessKey": jk.AccessKey, "centerName": "中心C"}, nil)
	if status != 401 {
		t.Fatalf("enroll with deleted dynamic key = %d, want 401", status)
	}
}
