package agent

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qdpanel/internal/config"
	"qdpanel/internal/store"
)

func TestBackupCreateRestoreDelete(t *testing.T) {
	dataDir := t.TempDir()
	srcRoot := t.TempDir()
	src := filepath.Join(srcRoot, "world")
	if err := os.MkdirAll(filepath.Join(src, "region"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "level.dat"), []byte("world-data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "region", "r.0.0.mca"), []byte("region-data"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DataDir: dataDir, FileRoots: "/"}
	st, err := store.Open(filepath.Join(dataDir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{
		cfg:   cfg,
		store: st,
		files: NewFileManager([]string{"/"}, []string{dataDir}),
		tasks: NewTaskManager(cfg, st),
	}
	created, err := a.createBackup(src)
	if err != nil {
		t.Fatal(err)
	}
	name := created["name"].(string)
	list, err := a.listBackups()
	if err != nil || len(list["items"].([]BackupFile)) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}

	target := t.TempDir()
	restored, err := a.restoreBackup(name, target)
	if err != nil {
		t.Fatal(err)
	}
	if restored["files"].(int) != 2 {
		t.Fatalf("restored files = %v", restored["files"])
	}
	got, err := os.ReadFile(filepath.Join(target, "world", "region", "r.0.0.mca"))
	if err != nil || string(got) != "region-data" {
		t.Fatalf("restored file = %q, %v", got, err)
	}
	if err := a.deleteBackup(name); err != nil {
		t.Fatal(err)
	}
	if err := a.deleteBackup(name); err == nil {
		t.Fatal("deleting missing backup should fail")
	}
	if err := a.deleteBackup("../escape.tar.gz"); err == nil {
		t.Fatal("traversal backup name should be rejected")
	}
}

func TestExtractRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "evil.tar.gz")
	f, _ := os.Create(archive)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "../escape.txt", Mode: 0644, Size: 3, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("bad"))
	_ = tw.Close()
	_ = gz.Close()
	_ = f.Close()
	target := filepath.Join(dir, "target")
	_ = os.Mkdir(target, 0755)
	if _, err := extractTarGz(archive, target); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("expected unsafe archive error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "escape.txt")); err == nil {
		t.Fatal("archive escaped target")
	}
}
