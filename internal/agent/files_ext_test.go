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

func TestFileManagerExtOperations(t *testing.T) {
	root := t.TempDir()
	fm := NewFileManager([]string{root}, nil)

	// Create file and reject duplicates.
	if _, err := fm.CreateFile(filepath.Join(root, "notes.txt"), []byte("hello world")); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := fm.CreateFile(filepath.Join(root, "notes.txt"), []byte("x")); err == nil {
		t.Fatal("duplicate create must fail")
	}
	if _, err := fm.Chmod(filepath.Join(root, "notes.txt"), "600"); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	if _, err := fm.Chmod(filepath.Join(root, "notes.txt"), "999"); err == nil {
		t.Fatal("invalid octal mode must fail")
	}
	info, _ := os.Stat(filepath.Join(root, "notes.txt"))
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}

	// Copy file and directory recursively.
	if _, err := fm.Copy(filepath.Join(root, "notes.txt"), filepath.Join(root, "copy.txt")); err != nil {
		t.Fatalf("copy file: %v", err)
	}
	sub := filepath.Join(root, "dir", "sub")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "a.txt"), []byte("aaa"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := fm.Copy(filepath.Join(root, "dir"), filepath.Join(root, "dir-copy")); err != nil {
		t.Fatalf("copy dir: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "dir-copy", "sub", "a.txt")); err != nil || string(b) != "aaa" {
		t.Fatalf("dir copy content = %q err=%v", b, err)
	}
	if _, err := fm.Copy(filepath.Join(root, "dir"), filepath.Join(root, "dir", "inside")); err == nil {
		t.Fatal("copy into existing destination must fail")
	}

	// Compress directory to tar.gz and zip, then extract.
	if _, err := fm.Compress(filepath.Join(root, "dir"), filepath.Join(root, "dir.tar.gz"), "tar.gz"); err != nil {
		t.Fatalf("compress tar.gz: %v", err)
	}
	if _, err := fm.Extract(filepath.Join(root, "dir.tar.gz"), filepath.Join(root, "out-tar")); err != nil {
		t.Fatalf("extract tar.gz: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "out-tar", "dir", "sub", "a.txt")); err != nil || string(b) != "aaa" {
		t.Fatalf("tar extract content = %q err=%v", b, err)
	}
	if _, err := fm.Compress(filepath.Join(root, "dir"), filepath.Join(root, "dir.zip"), "zip"); err != nil {
		t.Fatalf("compress zip: %v", err)
	}
	if _, err := fm.Extract(filepath.Join(root, "dir.zip"), filepath.Join(root, "out-zip")); err != nil {
		t.Fatalf("extract zip: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "out-zip", "dir", "sub", "a.txt")); err != nil || string(b) != "aaa" {
		t.Fatalf("zip extract content = %q err=%v", b, err)
	}
	if _, err := fm.Compress(filepath.Join(root, "dir"), filepath.Join(root, "dir.zip"), "zip"); err == nil {
		t.Fatal("compress to existing target must fail")
	}

	// Search.
	searchRes, err := fm.Search(root, "a.txt", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	items, _ := searchRes["items"].([]FileEntry)
	if len(items) == 0 {
		t.Fatal("search did not find a.txt")
	}

	// Malicious tar entry with path traversal must be rejected and write nothing outside.
	badTar := filepath.Join(root, "evil.tar.gz")
	makeTar(t, badTar, "../evil.txt")
	if _, err := fm.Extract(badTar, filepath.Join(root, "out-evil")); err == nil {
		t.Fatal("path traversal archive must fail")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "evil.txt")); err == nil {
		t.Fatal("path traversal wrote outside target")
	}

	// Symlink entry in tar must be rejected.
	linkTar := filepath.Join(root, "link.tar.gz")
	makeSymlinkTar(t, linkTar, "link", "/etc/passwd")
	if _, err := fm.Extract(linkTar, filepath.Join(root, "out-link")); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("symlink archive error = %v", err)
	}
}

func makeTar(t *testing.T, path, name string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	data := []byte("evil")
	_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(data)), Typeflag: tar.TypeReg})
	_, _ = tw.Write(data)
	_ = tw.Close()
	_ = gz.Close()
	_ = f.Close()
}

func makeSymlinkTar(t *testing.T, path, name, target string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0777, Typeflag: tar.TypeSymlink, Linkname: target})
	_ = tw.Close()
	_ = gz.Close()
	_ = f.Close()
}

func TestWebsiteSSLAndConfig(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	cfg := &config.Config{DataDir: dataDir, FileRoots: root, SocketPath: filepath.Join(dataDir, "agent.sock")}
	st, err := store.Open(filepath.Join(dataDir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	ag := New(cfg, st)
	defer ag.Close()

	res, err := ag.saveSite(Site{Name: "demo", Domain: "example.com www.example.com", Type: "static", Root: root, ForceHTTPS: true})
	if err != nil {
		t.Fatalf("save site: %v", err)
	}
	site, _ := res["site"].(Site)
	if !site.SSL || !site.ForceHTTPS {
		t.Fatalf("forceHttps must enable ssl: %+v", site)
	}
	confData, err := os.ReadFile(filepath.Join(dataDir, "nginx", "sites", "demo.conf"))
	if err != nil {
		t.Fatal(err)
	}
	conf := string(confData)
	if !strings.Contains(conf, "listen 443 ssl") || !strings.Contains(conf, "ssl_certificate ") || !strings.Contains(conf, "return 301 https://") {
		t.Fatalf("ssl config missing directives:\n%s", conf)
	}
	keyInfo, err := os.Stat(filepath.Join(dataDir, "nginx", "certs", "demo.key"))
	if err != nil {
		t.Fatal(err)
	}
	if keyInfo.Mode().Perm() != 0600 {
		t.Fatalf("key mode = %o", keyInfo.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "nginx", "certs", "demo.crt")); err != nil {
		t.Fatal(err)
	}

	list, err := ag.listSites()
	if err != nil {
		t.Fatal(err)
	}
	items, _ := list["items"].([]Site)
	if len(items) != 1 || items[0].CertNotAfter == "" {
		t.Fatalf("list sites cert expiry missing: %+v", items)
	}

	cfgOut, err := ag.siteConfig("demo")
	if err != nil || !strings.Contains(cfgOut["config"].(string), "example.com") {
		t.Fatalf("site config = %+v err=%v", cfgOut, err)
	}

	// Updating domain without SSL regenerates config without ssl directives and removes old certs.
	if _, err := ag.saveSite(Site{Name: "demo", Domain: "new.example.com", Type: "proxy", Upstream: "http://127.0.0.1:8080", SSL: false}); err != nil {
		t.Fatalf("update site: %v", err)
	}
	newConf, _ := os.ReadFile(filepath.Join(dataDir, "nginx", "sites", "demo.conf"))
	if strings.Contains(string(newConf), "listen 443 ssl") {
		t.Fatalf("ssl should be removed:\n%s", newConf)
	}

	if _, err := ag.deleteSite("demo"); err != nil {
		t.Fatalf("delete site: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "nginx", "certs", "demo.crt")); !os.IsNotExist(err) {
		t.Fatalf("cert should be removed after delete")
	}
}
