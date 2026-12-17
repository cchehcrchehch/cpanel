package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileManagerSandbox(t *testing.T) {
	root := t.TempDir()
	protectedDir := filepath.Join(root, "secret")
	if err := os.MkdirAll(protectedDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(protectedDir, "a.txt"), []byte("no"), 0644); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "outside.txt"), []byte("outside"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	fm := NewFileManager([]string{root}, []string{protectedDir})

	if _, err := fm.Resolve(filepath.Join(root, "..", "etc", "passwd")); err == nil {
		t.Fatal("path outside roots must be rejected")
	}
	if _, err := fm.Resolve(protectedDir); err == nil {
		t.Fatal("protected path must be rejected")
	}
	if _, err := fm.Resolve(filepath.Join(protectedDir, "a.txt")); err == nil {
		t.Fatal("file in protected path must be rejected")
	}
	if _, err := fm.Resolve(filepath.Join(link, "outside.txt")); err == nil {
		t.Fatal("symlink escape must be rejected")
	}
	if _, err := fm.Resolve(filepath.Join(link, "newfile.txt")); err == nil {
		t.Fatal("new file through symlink escape must be rejected")
	}
	if _, err := fm.Resolve(filepath.Join(root, "ok\x00.txt")); err == nil {
		t.Fatal("NUL in path must be rejected")
	}

	// write / read / overwrite keeps mode
	target := filepath.Join(root, "test.txt")
	if _, err := fm.WriteFile(target, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	read, err := fm.Read(target)
	if err != nil || read["content"] != "hello" {
		t.Fatalf("read = %v, %v", read, err)
	}
	if err := os.Chmod(target, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fm.WriteFile(target, []byte("world")); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(target)
	if info.Mode().Perm() != 0600 {
		t.Fatalf("overwrite changed mode to %o", info.Mode().Perm())
	}

	// mkdir / list / rename / delete
	sub := filepath.Join(root, "sub")
	if _, err := fm.Mkdir(sub); err != nil {
		t.Fatal(err)
	}
	list, err := fm.List(root)
	if err != nil {
		t.Fatal(err)
	}
	if list["path"] != root {
		t.Fatalf("list path = %v", list["path"])
	}
	moved := filepath.Join(sub, "moved.txt")
	if _, err := fm.Rename(target, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := fm.Delete(moved); err != nil {
		t.Fatal(err)
	}
	if _, err := fm.Delete(root); err == nil {
		t.Fatal("deleting root must be refused")
	}
	if _, err := fm.SaveUpload(sub, "../evil.txt", strings.NewReader("x")); err == nil {
		t.Fatal("upload filename traversal must be refused")
	}
}
