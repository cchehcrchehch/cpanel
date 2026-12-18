package agent

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"cpanel/internal/config"
	"cpanel/internal/store"
)

func TestAppStoreSyncContinuesWhenDockerHubFails(t *testing.T) {
	var srvURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/repositories/library/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "hub blocked", http.StatusBadGateway)
	})
	mux.HandleFunc("/stable/1panel.json.zip", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		f, _ := zw.Create("1panel.json")
		_, _ = f.Write([]byte(`{"apps":[{"id":"d1","name":"D1","additionalProperties":{"key":"d1","name":"D1","shortDescZh":"demo"}}]}`))
		_ = zw.Close()
		_, _ = w.Write(buf.Bytes())
	})
	mux.HandleFunc("/kpanel/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<script>window.__APPS__ = {"apps":[{"id":"thirdparty-d2","source":"thirdparty","slug":"d2","token":"d2","name_zh":"D2","desc_zh":"demo","cat":"ops","icon":""}]};</script>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	srvURL = srv.URL
	t.Setenv("CPANEL_DOCKER_HUB_API", srv.URL)
	t.Setenv("CPANEL_DOCKER_HUB_TIMEOUT", "5")
	t.Setenv("CPANEL_1PANEL_STORE_URL", srv.URL+"/stable/1panel.json.zip")
	t.Setenv("CPANEL_KPANEL_STORE_URL", srv.URL+"/kpanel/")
	t.Setenv("CPANEL_APPSTORE_SOURCES", "docker,1panel,kpanel")
	_ = srvURL

	cfg := &config.Config{DataDir: t.TempDir(), FileRoots: t.TempDir(), SocketPath: filepath.Join(t.TempDir(), "agent.sock")}
	st, err := store.Open(filepath.Join(cfg.DataDir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	ag := New(cfg, st)
	defer ag.Close()
	res, err := ag.syncDockerStore()
	if err != nil {
		t.Fatalf("sync should continue without Docker Hub: %v", err)
	}
	if res["total"].(int) != 2 {
		t.Fatalf("total = %v res=%+v", res["total"], res)
	}
	state := ag.dockerSyncState()
	if state.LastError != "" {
		t.Fatalf("LastError should be cleared: %+v", state)
	}
	if !strings.Contains(state.LastWarning, "1Panel") {
		t.Fatalf("LastWarning missing friendly message: %+v", state)
	}
	extra, _ := res["extra"].(map[string]any)
	if extra["dockerError"] == nil {
		t.Fatalf("dockerError detail missing: %+v", extra)
	}
	var _ = json.Valid
}
