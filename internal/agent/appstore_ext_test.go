package agent

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"cpanel/internal/config"
	"cpanel/internal/store"
)

func TestSyncOnePanelAndKPanelStores(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13}
	webpBytes := []byte("RIFF\x10\x00\x00\x00WEBPVP8 ")
	var srvURL string
	mux := http.NewServeMux()
	// Docker hub: empty catalog.
	mux.HandleFunc("/repositories/library/", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
	})
	// 1Panel zip catalog.
	mux.HandleFunc("/stable/1panel.json.zip", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		f, _ := zw.Create("1panel.json")
		_, _ = f.Write([]byte(`{"valid":true,"apps":[{"id":"demo1","name":"Demo One","icon":"` + srvURL + `/icons/demo1.png","tags":["数据库"],"description":"1Panel demo database","additionalProperties":{"key":"demo1","name":"Demo One","shortDescZh":"1Panel 演示数据库","shortDescEn":"demo","website":"https://example.com"}}]}`))
		_ = zw.Close()
		_, _ = w.Write(buf.Bytes())
	})
	mux.HandleFunc("/icons/demo1.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	})
	// kPanel HTML catalog.
	mux.HandleFunc("/kpanel/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><script>window.__APPS__ = {"apps":[{"id":"thirdparty-demo2","source":"thirdparty","slug":"demo2","token":"demo2","name_zh":"演示二号","name_en":"Demo Two","desc_zh":"kPanel 演示应用","desc_en":"demo","cat":"netsec","url":"https://example.org","icon":"icons/demo2.webp"}]};</script></html>`))
	})
	mux.HandleFunc("/kpanel/icons/demo2.webp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(webpBytes)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	srvURL = srv.URL

	t.Setenv("CPANEL_DOCKER_HUB_API", srv.URL)
	t.Setenv("CPANEL_1PANEL_STORE_URL", srv.URL+"/stable/1panel.json.zip")
	t.Setenv("CPANEL_KPANEL_STORE_URL", srv.URL+"/kpanel/")
	t.Setenv("CPANEL_APPSTORE_SOURCES", "docker,1panel,kpanel")

	cfg := &config.Config{DataDir: t.TempDir(), FileRoots: t.TempDir(), SocketPath: filepath.Join(t.TempDir(), "agent.sock")}
	st, err := store.Open(filepath.Join(cfg.DataDir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	ag := New(cfg, st)
	defer ag.Close()

	res, err := ag.syncDockerStore()
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if res["total"].(int) != 2 {
		t.Fatalf("total=%v res=%+v", res["total"], res)
	}
	if _, ok := ag.appByName("demo1"); !ok {
		t.Fatal("demo1 missing")
	}
	if _, ok := ag.appByName("demo2"); !ok {
		t.Fatal("demo2 missing")
	}
	if _, mime, ok := ag.localAppIcon("demo1"); !ok || mime != "image/png" {
		t.Fatalf("demo1 icon = %v %q", ok, mime)
	}
	if _, mime, ok := ag.localAppIcon("demo2"); !ok || mime != "image/webp" {
		t.Fatalf("demo2 icon = %v %q", ok, mime)
	}
	extra, _ := res["extra"].(map[string]any)
	if extra["1panel"] != 1 || extra["kpanel"] != 1 {
		t.Fatalf("extra=%+v", extra)
	}
}
