package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"qdpanel/internal/config"
	"qdpanel/internal/store"
)

func callAPI(t *testing.T, client *http.Client, method, url string, body any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var env struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&env)
	return env.Code, env.Data
}

func TestAgentHTTPBasics(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()
	cfg := &config.Config{DataDir: dataDir, FileRoots: root, SocketPath: filepath.Join(dataDir, "agent.sock")}
	st, err := store.Open(filepath.Join(dataDir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	ag := New(cfg, st)
	defer ag.Close()
	srv := httptest.NewServer(ag.Handler())
	defer srv.Close()
	client := srv.Client()

	code, data := callAPI(t, client, "GET", srv.URL+"/api/v2/hosts/monitor", nil)
	if code != 200 || data["hostname"] == nil || data["memTotal"] == nil {
		t.Fatalf("monitor: %d %v", code, data)
	}

	// files API round trip
	target := filepath.Join(root, "hello.txt")
	code, _ = callAPI(t, client, "POST", srv.URL+"/api/v2/files/mkdir", map[string]string{"path": root + "/sub"})
	if code != 200 {
		t.Fatalf("mkdir code = %d", code)
	}
	code, _ = callAPI(t, client, "POST", srv.URL+"/api/v2/files/write", map[string]string{"path": target, "content": "hi"})
	if code != 200 {
		t.Fatalf("write code = %d", code)
	}
	code, data = callAPI(t, client, "GET", srv.URL+"/api/v2/files/read?path="+target, nil)
	if code != 200 || data["content"] != "hi" {
		t.Fatalf("read: %d %v", code, data)
	}
	code, _ = callAPI(t, client, "GET", srv.URL+"/api/v2/files/read?path=/etc/passwd", nil)
	if code != 400 {
		t.Fatalf("out-of-root read code = %d, want 400", code)
	}

	// upload + download
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "up.txt")
	_, _ = fw.Write([]byte("uploaded"))
	_ = mw.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/api/v2/files/upload?dir="+root, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("upload status = %d", resp.StatusCode)
	}
	dl, err := client.Get(srv.URL + "/api/v2/files/download?path=" + filepath.Join(root, "up.txt"))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(dl.Body)
	dl.Body.Close()
	if string(body) != "uploaded" {
		t.Fatalf("download body = %q", body)
	}

	// tasks endpoint
	code, data = callAPI(t, client, "GET", srv.URL+"/api/v2/tasks", nil)
	if code != 200 || data["items"] == nil {
		t.Fatalf("tasks: %d %v", code, data)
	}
}
