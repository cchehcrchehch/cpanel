package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBareNodeKeyEnrollAndTelemetry(t *testing.T) {
	c, pw := newClusterTestCore(t)
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()
	client, csrf := loginTestSession(t, srv.URL, pw)
	csrfHeader := map[string]string{"X-CSRF-Token": csrf}

	status, res := doJSON(t, client, "POST", srv.URL+"/api/v2/core/cluster/bare-key", map[string]any{}, csrfHeader)
	if status != 200 || res.Code != 200 {
		t.Fatalf("bare-key: %d %+v", status, res)
	}
	var keyData struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(res.Data, &keyData); err != nil || keyData.Token == "" {
		t.Fatalf("bare-key data: %s err=%v", res.Data, err)
	}

	anon := &http.Client{}
	enrollBody := map[string]any{
		"token": keyData.Token, "name": "bare-01", "hostname": "bare-01", "os": "Debian 13", "kernel": "6.1", "arch": "x86_64",
		"cpuCores": 2, "cpuPercent": 23.5, "memTotal": 4096, "memUsed": 1024, "diskTotal": 10000, "diskUsed": 5000,
	}
	status, res = doJSON(t, anon, "POST", srv.URL+"/api/v2/cluster/node-enroll", enrollBody, nil)
	if status != 200 || res.Code != 200 {
		t.Fatalf("node-enroll: %d %+v", status, res)
	}
	var enrolled struct {
		NodeID   string `json:"nodeId"`
		NodeName string `json:"nodeName"`
		Token    string `json:"token"`
	}
	_ = json.Unmarshal(res.Data, &enrolled)
	if enrolled.NodeID == "" || enrolled.Token == "" || enrolled.NodeName != "bare-01" {
		t.Fatalf("enrolled = %+v", enrolled)
	}
	if st, r := doJSON(t, anon, "POST", srv.URL+"/api/v2/cluster/node-enroll", enrollBody, nil); st != 401 || r.Code == 200 {
		t.Fatalf("reused key should fail: %d %+v", st, r)
	}
	telBody := map[string]any{
		"hostname": "bare-01", "cpuCores": 2, "cpuPercent": 42.5, "memTotal": 4096, "memUsed": 2048,
		"diskTotal": 10000, "diskUsed": 6000, "load1": 0.7, "os": "Debian 13",
	}
	status, res = doJSON(t, anon, "POST", srv.URL+"/api/v2/cluster/node-telemetry", telBody, map[string]string{"X-CPanel-Cluster-Token": enrolled.Token})
	if status != 200 || res.Code != 200 {
		t.Fatalf("node-telemetry: %d %+v", status, res)
	}
	if st, _ := doJSON(t, anon, "POST", srv.URL+"/api/v2/cluster/node-telemetry", telBody, map[string]string{"X-CPanel-Cluster-Token": "bad"}); st == 200 {
		t.Fatal("bad telemetry token should fail")
	}
	_, hosts := hostList(t, client, srv.URL)
	found := false
	for _, h := range hosts {
		if h.ID == enrolled.NodeID {
			found = true
			if !h.Bare || h.Status != "online" || h.Telemetry == nil || h.Telemetry.CPUPercent != 42.5 || h.Telemetry.MemUsed != 2048 {
				t.Fatalf("bare host = %+v telemetry=%+v", h, h.Telemetry)
			}
		}
	}
	if !found {
		t.Fatalf("bare node not found in hosts: %+v", hosts)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/v2/cluster/join.sh", nil)
	resp, err := anon.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("join.sh: %v %v", resp, err)
	}
	resp.Body.Close()
}
