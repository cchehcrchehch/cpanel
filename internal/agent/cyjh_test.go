package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"qdpanel/internal/config"
	"qdpanel/internal/store"
)

func TestCyjhBridge(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "cyjh.sh")
	content := "#!/bin/bash\nif [ \"$1\" = \"--api\" ]; then shift; echo \"API:$*\"; exit 0; fi\nexit 1\n"
	if err := os.WriteFile(script, []byte(content), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CPANEL_CYJH_SCRIPT", script)
	cfg := &config.Config{DataDir: dir, FileRoots: t.TempDir(), SocketPath: filepath.Join(dir, "agent.sock")}
	st, err := store.Open(filepath.Join(dir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	ag := New(cfg, st)
	defer ag.Close()

	info := ag.cyjhInfo()
	if info["available"] != true || info["scriptPath"] != script {
		t.Fatalf("info = %+v", info)
	}
	res, err := ag.runCyjh("open_port", []string{"80", "443"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res["ok"] != true || !strings.Contains(res["output"].(string), "API:open_port 80 443") {
		t.Fatalf("res = %+v", res)
	}
	// Argument validation.
	bad := [][2]any{
		{"open_port", []string{"99999"}},
		{"add_swap", []string{"10"}},
		{"pkg_install", []string{"bad pkg"}},
		{"mirror", []string{"evil"}},
		{"service", []string{"exec", "nginx"}},
		{"system_info", []string{"extra"}},
		{"unknown", nil},
	}
	for _, b := range bad {
		args, _ := b[1].([]string)
		if _, err := ag.runCyjh(b[0].(string), args); err == nil {
			t.Fatalf("expected validation failure for %v %v", b[0], args)
		}
	}
	if _, err := ag.runCyjh("add_swap", []string{"1024"}); err != nil {
		t.Fatalf("valid add_swap: %v", err)
	}
	if _, err := ag.runCyjh("url", nil); err == nil {
		t.Fatal("unknown action must fail")
	}
	// History recorded.
	info = ag.cyjhInfo()
	hist, _ := info["history"].([]cyjhRunRecord)
	if len(hist) != 2 || hist[1].Action != "add_swap" {
		t.Fatalf("history = %+v", hist)
	}
}

func TestRealCyjhScriptAPI(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "sh", "cyjh.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Skipf("cyjh.sh not present at %s", script)
	}
	out, err := exec.Command("bash", "-n", script).CombinedOutput()
	if err != nil {
		t.Fatalf("cyjh.sh syntax error: %v\n%s", err, out)
	}
	out, err = exec.Command("bash", script, "--api", "list").CombinedOutput()
	if err != nil {
		t.Fatalf("cyjh.sh --api list: %v\n%s", err, out)
	}
	for _, action := range []string{"system_info", "bbr_on", "open_port", "add_swap", "mirror", "service"} {
		if !strings.Contains(string(out), action) {
			t.Fatalf("api list missing %s: %s", action, out)
		}
	}
	out, err = exec.Command("bash", script, "--api", "system_info").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "系统信息") {
		t.Fatalf("system_info output = %q err=%v", out, err)
	}
	out, err = exec.Command("bash", script, "--api", "unknown_action").CombinedOutput()
	if err == nil {
		t.Fatalf("unknown action should fail, output=%s", out)
	}
}
