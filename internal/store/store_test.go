package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStorePersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "state.json")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Set("user", map[string]string{"name": "admin"}); err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	if err := st.Get("user", &out); err != nil || out["name"] != "admin" {
		t.Fatalf("get = %v, %v", out, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("state file mode = %o, want 600", info.Mode().Perm())
	}
	if err := st.Update("count", func(raw json.RawMessage) (json.RawMessage, error) {
		n := 0
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &n)
		}
		return json.Marshal(n + 1)
	}); err != nil {
		t.Fatal(err)
	}
	// Reopen: writes must survive.
	st2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st2.Get("count", &n); err != nil || n != 1 {
		t.Fatalf("count after reopen = %d, %v", n, err)
	}
	if err := st2.Delete("user"); err != nil {
		t.Fatal(err)
	}
	var tmp map[string]string
	if err := st2.Get("user", &tmp); err == nil {
		t.Fatal("deleted key should not be found")
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("temp file should be renamed away")
	}
}
