package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cpanel/internal/config"
	"cpanel/internal/version"
)

func TestUpdateCheckAndApply(t *testing.T) {
	elf := []byte("\x7fELFfake-new-binary")
	var latestTag string
	var withAsset = true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			assets := []map[string]string{}
			if withAsset {
				assets = append(assets, map[string]string{"name": "cpanel-linux-test", "browser_download_url": "http://" + r.Host + "/asset"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": latestTag, "name": "cPanel test", "html_url": "http://example/release", "assets": assets,
			})
		case "/asset":
			_, _ = w.Write(elf)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("CPANEL_UPDATE_API", srv.URL+"/latest")
	t.Setenv("CPANEL_UPDATE_ASSET", "cpanel-linux-test")
	t.Setenv("CPANEL_UPDATE_NO_RESTART", "1")
	target := filepath.Join(t.TempDir(), "cpanel")
	if err := os.WriteFile(target, []byte("old-binary"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CPANEL_UPDATE_TARGET", target)

	cfg := &config.Config{DataDir: t.TempDir(), FileRoots: t.TempDir()}
	ag := &Agent{cfg: cfg}

	// No update.
	latestTag = "v" + version.Version
	chk, err := ag.updateCheck()
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if chk["hasUpdate"] != false || chk["latest"] != version.Version || chk["current"] != version.Version {
		t.Fatalf("check no update = %+v", chk)
	}
	res, err := ag.updateApply()
	if err != nil {
		t.Fatalf("apply no update: %v", err)
	}
	if res["updated"] != false || !strings.Contains(res["message"].(string), "最新版本") {
		t.Fatalf("apply no update res = %+v", res)
	}

	// New version available with asset.
	latestTag = "v9.9.9"
	chk, err = ag.updateCheck()
	if err != nil || chk["hasUpdate"] != true || chk["latest"] != "9.9.9" || chk["assetAvailable"] != true {
		t.Fatalf("check update = %+v err=%v", chk, err)
	}
	res, err = ag.updateApply()
	if err != nil {
		t.Fatalf("apply update: %v", err)
	}
	if res["updated"] != true || res["latest"] != "9.9.9" || res["restartRequired"] != false {
		t.Fatalf("apply res = %+v", res)
	}
	data, _ := os.ReadFile(target)
	if string(data) != string(elf) {
		t.Fatalf("target not replaced: %q", data)
	}
	if _, err := os.Stat(target + ".old"); err != nil {
		t.Fatalf("backup missing: %v", err)
	}

	// Missing asset returns error.
	withAsset = false
	if _, err := ag.updateApply(); err == nil {
		t.Fatal("apply without asset should error")
	}
}
