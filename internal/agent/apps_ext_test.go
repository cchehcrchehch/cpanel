package agent

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"qdpanel/internal/config"
	"qdpanel/internal/store"
)

func TestAppCatalogIconsAndDetail(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), FileRoots: t.TempDir(), SocketPath: filepath.Join(t.TempDir(), "agent.sock")}
	st, err := store.Open(filepath.Join(cfg.DataDir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	ag := New(cfg, st)
	defer ag.Close()

	res, err := ag.listApps()
	if err != nil {
		t.Fatal(err)
	}
	items, _ := res["items"].([]map[string]any)
	if len(items) < 14 {
		t.Fatalf("catalog too small: %d", len(items))
	}
	for _, it := range items {
		name := it["name"].(string)
		if it["icon"] == "" || it["version"] == "" || it["category"] == "" {
			t.Fatalf("incomplete metadata for %s: %+v", name, it)
		}
		svg := ag.appIconSVG(name)
		if !strings.HasPrefix(string(svg), "<svg") || !strings.Contains(string(svg), "</svg>") {
			t.Fatalf("bad icon svg for %s", name)
		}
	}

	detail, err := ag.appDetail("mysql")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	env, _ := detail["defaultEnv"].(map[string]string)
	if env["MYSQL_ROOT_PASSWORD"] != "$RANDOM" || detail["installed"] != false {
		t.Fatalf("detail = %+v", detail)
	}
	if err := ag.setInstalled("mysql", InstalledApp{Name: "mysql", Container: "cpanel-mysql", Image: "mysql:8.4", Env: map[string]string{"MYSQL_ROOT_PASSWORD": "generated-secret"}}); err != nil {
		t.Fatal(err)
	}
	detail, err = ag.appDetail("mysql")
	if err != nil {
		t.Fatal(err)
	}
	installedEnv, _ := detail["env"].(map[string]string)
	if detail["installed"] != true || installedEnv["MYSQL_ROOT_PASSWORD"] != "generated-secret" {
		t.Fatalf("installed detail = %+v", detail)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v2/apps/icon?name=redis", nil)
	ag.handleAppIcon(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "image/svg+xml") || !strings.Contains(rec.Body.String(), "<svg") {
		t.Fatalf("icon handler = %d %s %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}
