package agent

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qdpanel/internal/config"
	"qdpanel/internal/store"
)

func newDBTestAgent(t *testing.T) *Agent {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{DataDir: dir, FileRoots: t.TempDir(), SocketPath: filepath.Join(dir, "agent.sock")}
	st, err := store.Open(filepath.Join(dir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	ag := New(cfg, st)
	t.Cleanup(ag.Close)
	return ag
}

func TestDatabaseProfilesAndQuery(t *testing.T) {
	ag := newDBTestAgent(t)

	view, err := ag.saveDatabase(dbProfile{Name: "主库", Type: "mysql", Host: "127.0.0.1", Port: 3306, Username: "root", PasswordEnc: "s3cret-pw", Database: "appdb"})
	if err != nil {
		t.Fatalf("save database: %v", err)
	}
	if view.ID == "" || !view.PasswordSet || view.Port != 3306 {
		t.Fatalf("view = %+v", view)
	}
	list := ag.databases()
	if len(list) != 1 || list[0].PasswordEnc == "" || strings.Contains(list[0].PasswordEnc, "s3cret-pw") {
		t.Fatalf("password not encrypted at rest: %+v", list)
	}
	oldEnc := list[0].PasswordEnc
	if _, err := ag.saveDatabase(dbProfile{ID: view.ID, Name: "主库", Type: "mysql", Host: "127.0.0.1", Port: 3307, Username: "root", Database: "appdb"}); err != nil {
		t.Fatalf("update database: %v", err)
	}
	list = ag.databases()
	if list[0].PasswordEnc != oldEnc || list[0].Port != 3307 {
		t.Fatalf("blank password update must keep secret: %+v", list[0])
	}
	if _, err := ag.saveDatabase(dbProfile{Name: "bad", Type: "oracle", Host: "127.0.0.1"}); err == nil {
		t.Fatal("unsupported type must fail")
	}
	if _, err := ag.saveDatabase(dbProfile{Name: "bad", Type: "mysql", Host: "127.0.0.1; rm -rf /"}); err == nil {
		t.Fatal("invalid host must fail")
	}

	// Connectivity test with a local listener.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	p2, err := ag.saveDatabase(dbProfile{Name: "本地", Type: "redis", Host: "127.0.0.1", Port: port})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := ag.testDatabase(p2.ID); err != nil || r["ok"] != true {
		t.Fatalf("test database = %+v err=%v", r, err)
	}

	// Query through fake mysql: password must go via env, never argv.
	bin := t.TempDir()
	argsLog := filepath.Join(bin, "args.log")
	script := `#!/bin/sh
printf '%s\n' "$*" > "$FAKE_MYSQL_ARGS"
if [ "$MYSQL_PWD" = "s3cret-pw" ]; then echo "ENV_OK"; else echo "ENV_MISSING"; fi
echo "rows: 1"
`
	if err := os.WriteFile(filepath.Join(bin, "mysql"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_MYSQL_ARGS", argsLog)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	res, err := ag.queryDatabase(view.ID, "SELECT 1")
	if err != nil {
		t.Fatalf("query database: %v", err)
	}
	out, _ := res["output"].(string)
	if !strings.Contains(out, "ENV_OK") || !strings.Contains(out, "rows: 1") {
		t.Fatalf("query output = %q", out)
	}
	argsData, _ := os.ReadFile(argsLog)
	if strings.Contains(string(argsData), "s3cret-pw") {
		t.Fatalf("password leaked into argv: %s", argsData)
	}
	if !strings.Contains(string(argsData), "-e SELECT 1") {
		t.Fatalf("mysql args missing query: %s", argsData)
	}
	if _, err := ag.queryDatabase(view.ID, "  "); err == nil {
		t.Fatal("empty query must fail")
	}

	if err := ag.deleteDatabase(view.ID); err != nil {
		t.Fatalf("delete database: %v", err)
	}
	if len(ag.databases()) != 1 {
		t.Fatalf("profile not deleted: %+v", ag.databases())
	}
}
