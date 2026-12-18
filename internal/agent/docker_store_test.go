package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"cpanel/internal/config"
	"cpanel/internal/store"
)

func TestDockerStoreSyncIconsAndDetection(t *testing.T) {
	var hubURL string
	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13}
	mux := http.NewServeMux()
	mux.HandleFunc("/repositories/library/", func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		if page == "1" {
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
				{"name": "nginx", "description": "web server", "logo_url": hubURL + "/icon/nginx.png"},
				{"name": "myapp", "short_description": "My cache service", "logo_url": hubURL + "/icon/myapp.svg"},
				{"name": "noicon", "short_description": "database without logo"},
			}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
	})
	mux.HandleFunc("/icon/nginx.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	})
	mux.HandleFunc("/icon/myapp.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`))
	})
	hub := httptest.NewServer(mux)
	defer hub.Close()
	hubURL = hub.URL
	t.Setenv("CPANEL_DOCKER_HUB_API", hubURL)
	t.Setenv("CPANEL_APPSTORE_SOURCES", "docker")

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
	// Builtin nginx is deduped from synced catalog, leaving myapp + noicon.
	if res["total"].(int) != 2 || res["iconsSynced"].(int) != 2 {
		t.Fatalf("sync result = %+v", res)
	}
	if _, ok := ag.appByName("myapp"); !ok {
		t.Fatal("synced app myapp missing")
	}
	// Builtin nginx icon comes from Docker store download.
	data, mime, ok := ag.localAppIcon("nginx")
	if !ok || mime != "image/png" || len(data) != len(pngBytes) {
		t.Fatalf("nginx icon from sync = %v %q %d", ok, mime, len(data))
	}
	// Synced app with SVG logo.
	if _, mime, ok := ag.localAppIcon("myapp"); !ok || mime != "image/svg+xml" {
		t.Fatalf("myapp icon = %v %q", ok, mime)
	}
	// No logo: fallback to builtin/vendor style SVG (no local icon file).
	if _, _, ok := ag.localAppIcon("noicon"); ok {
		t.Fatal("noicon should not have a downloaded icon")
	}
	if svg := ag.appIconSVG("noicon"); !strings.HasPrefix(string(svg), "<svg") {
		t.Fatalf("fallback svg missing")
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v2/apps/icon?name=nginx", nil)
	ag.handleAppIcon(rec, req)
	if rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("icon endpoint content type = %q", rec.Header().Get("Content-Type"))
	}

	list, _ := ag.listApps()
	items, _ := list["items"].([]map[string]any)
	foundMy := false
	for _, it := range items {
		if it["name"] == "myapp" {
			foundMy = true
			if it["image"] != "myapp:latest" || it["icon"] != "/api/v2/apps/icon?name=myapp" {
				t.Fatalf("synced item = %+v", it)
			}
		}
	}
	if !foundMy {
		t.Fatal("myapp not in listApps")
	}
	syncState, _ := list["sync"].(dockerSyncState)
	if syncState.Total != 2 || syncState.IconsSynced != 2 || syncState.LastSyncAt == 0 {
		t.Fatalf("sync state = %+v", syncState)
	}

	// Local container detection for deployed apps.
	containers := []map[string]any{
		{"Names": "/cpanel-nginx", "Image": "nginx:1.27-alpine", "State": "running"},
		{"Names": "/some-redis", "Image": "redis:7-alpine", "State": "exited"},
	}
	if cname, st, ok := detectAppContainer(AppDef{Name: "nginx", Image: "nginx:1.27-alpine"}, containers); !ok || cname != "cpanel-nginx" || st != "running" {
		t.Fatalf("detect nginx = %q %q %v", cname, st, ok)
	}
	redisDef, _ := ag.appByName("redis")
	if cname, st, ok := detectAppContainer(redisDef, containers); !ok || cname != "some-redis" || st != "exited" {
		t.Fatalf("detect redis = %q %q %v", cname, st, ok)
	}
}

func TestDockerHubPageFailureRecordsError(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer bad.Close()
	t.Setenv("CPANEL_DOCKER_HUB_API", bad.URL)
	t.Setenv("CPANEL_APPSTORE_SOURCES", "docker")
	cfg := &config.Config{DataDir: t.TempDir(), FileRoots: t.TempDir(), SocketPath: filepath.Join(t.TempDir(), "agent.sock")}
	st, _ := store.Open(filepath.Join(cfg.DataDir, "agent.json"))
	ag := New(cfg, st)
	defer ag.Close()
	if _, err := ag.syncDockerStore(); err == nil {
		t.Fatal("sync against failing hub should error")
	}
	if st := ag.dockerSyncState(); !strings.Contains(st.LastError, "500") {
		t.Fatalf("last error not recorded: %+v", st)
	}
}
