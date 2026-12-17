package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qdpanel/internal/config"
)

func setupFakeDocker(t *testing.T) (*Agent, string) {
	t.Helper()
	bin := t.TempDir()
	logPath := filepath.Join(bin, "docker.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
case "$1" in
  images) echo '{"ID":"img1","Repository":"nginx","Tag":"latest","Size":"10MB"}';;
  network) if [ "$2" = "ls" ]; then echo '{"ID":"net1","Name":"bridge","Driver":"bridge","Scope":"local"}'; fi;;
  volume) if [ "$2" = "ls" ]; then echo '{"Name":"vol1","Driver":"local","Mountpoint":"/var/lib/docker/volumes/vol1"}'; fi;;
  ps) echo '{"ID":"cid1","Names":"web","Image":"nginx","State":"running"}';;
  *) echo "ok";;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_DOCKER_LOG", logPath)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := &config.Config{DataDir: t.TempDir(), FileRoots: t.TempDir()}
	return &Agent{cfg: cfg}, logPath
}

func TestDockerExtendedResources(t *testing.T) {
	ag, logPath := setupFakeDocker(t)
	if !dockerAvailable() {
		t.Fatal("fake docker not found in PATH")
	}
	imgs, err := ag.listImages()
	if err != nil || len(imgs) != 1 || imgs[0]["ID"] != "img1" {
		t.Fatalf("list images = %v err=%v", imgs, err)
	}
	if _, err := ag.pullImage("redis:7"); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if _, err := ag.pullImage("--help"); err == nil {
		t.Fatal("invalid image ref must fail")
	}
	if _, err := ag.removeImage("img1"); err != nil {
		t.Fatalf("remove image: %v", err)
	}
	nets, err := ag.listNetworks()
	if err != nil || len(nets) != 1 || nets[0]["Name"] != "bridge" {
		t.Fatalf("list networks = %v err=%v", nets, err)
	}
	if _, err := ag.createNetwork("app-net", "bridge"); err != nil {
		t.Fatalf("create network: %v", err)
	}
	if _, err := ag.createNetwork("bad net", "bridge"); err == nil {
		t.Fatal("invalid network name must fail")
	}
	if _, err := ag.createNetwork("ok-name", "weird"); err == nil {
		t.Fatal("invalid network driver must fail")
	}
	if _, err := ag.removeNetwork("net1"); err != nil {
		t.Fatalf("remove network: %v", err)
	}
	vols, err := ag.listVolumes()
	if err != nil || len(vols) != 1 || vols[0]["Name"] != "vol1" {
		t.Fatalf("list volumes = %v err=%v", vols, err)
	}
	if _, err := ag.createVolume("data-vol"); err != nil {
		t.Fatalf("create volume: %v", err)
	}
	if _, err := ag.removeVolume("vol1"); err != nil {
		t.Fatalf("remove volume: %v", err)
	}

	logData, _ := os.ReadFile(logPath)
	log := string(logData)
	for _, want := range []string{"pull redis:7", "rmi img1", "network create --driver bridge app-net", "network rm net1", "volume create data-vol", "volume rm vol1"} {
		if !strings.Contains(log, want) {
			t.Fatalf("docker log missing %q:\n%s", want, log)
		}
	}
}

func TestComposeProjects(t *testing.T) {
	ag, logPath := setupFakeDocker(t)
	if _, err := ag.listCompose(); err != nil {
		t.Fatalf("list compose empty: %v", err)
	}
	content := "services:\n  web:\n    image: nginx:latest\n    ports:\n      - \"8080:80\"\n"
	if _, err := ag.composeSave("../evil", content); err == nil {
		t.Fatal("path traversal project name must fail")
	}
	if _, err := ag.composeSave("demo", ""); err == nil {
		t.Fatal("empty compose config must fail")
	}
	if _, err := ag.composeSave("demo", strings.Repeat("a", composeMaxConfigSize+1)); err == nil {
		t.Fatal("oversized compose config must fail")
	}
	if _, err := ag.composeSave("demo", content); err != nil {
		t.Fatalf("save compose: %v", err)
	}
	detail, err := ag.composeDetail("demo")
	if err != nil || detail["content"] != content {
		t.Fatalf("compose detail = %+v err=%v", detail, err)
	}
	list, err := ag.listCompose()
	if err != nil {
		t.Fatal(err)
	}
	items, _ := list["items"].([]composeProject)
	if len(items) != 1 || items[0].Name != "demo" {
		t.Fatalf("compose list = %+v", items)
	}
	if _, err := ag.composeAction("demo", "up"); err != nil {
		t.Fatalf("compose up: %v", err)
	}
	if _, err := ag.composeAction("demo", "down"); err != nil {
		t.Fatalf("compose down: %v", err)
	}
	if _, err := ag.composeAction("demo", "exec"); err == nil {
		t.Fatal("unsupported compose action must fail")
	}
	if _, err := ag.composeAction("missing", "ps"); err == nil {
		t.Fatal("missing compose project must fail")
	}
	logData, _ := os.ReadFile(logPath)
	log := string(logData)
	if !strings.Contains(log, "compose -p demo -f ") || !strings.Contains(log, " up -d") || !strings.Contains(log, " down") {
		t.Fatalf("compose args missing:\n%s", log)
	}
	if _, err := ag.composeDelete("demo"); err != nil {
		t.Fatalf("delete compose: %v", err)
	}
	if _, err := ag.composeDetail("demo"); err == nil {
		t.Fatal("deleted compose detail must fail")
	}
}

func TestSystemInfoReadOnly(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), FileRoots: t.TempDir()}
	ag := &Agent{cfg: cfg}
	info, err := ag.systemInfo()
	if err != nil {
		t.Fatalf("system info: %v", err)
	}
	if info["hostname"] == nil || info["kernel"] == nil || info["arch"] == nil {
		t.Fatalf("missing core fields: %+v", info)
	}
	if _, ok := info["ssh"].(map[string]any); !ok {
		t.Fatalf("ssh info missing: %+v", info["ssh"])
	}
	if _, ok := info["interfaces"].([]map[string]any); !ok {
		t.Fatalf("interfaces missing: %T", info["interfaces"])
	}
	if _, ok := info["mounts"].([]map[string]any); !ok {
		t.Fatalf("mounts missing: %T", info["mounts"])
	}
}
