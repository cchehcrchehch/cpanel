package agent

import (
	"errors"
	"path/filepath"
	"testing"

	"qdpanel/internal/config"
	"qdpanel/internal/store"
)

func TestTaskRollback(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir()}
	st, err := store.Open(filepath.Join(cfg.DataDir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	tm := NewTaskManager(cfg, st)

	var order []string
	task, err := tm.RunSync("ok", "Test", []Step{
		{Name: "one", Action: func() error { order = append(order, "one"); return nil }, Rollback: func() error { order = append(order, "rb-one"); return nil }},
		{Name: "two", Action: func() error { order = append(order, "two"); return nil }},
	})
	if err != nil || task.Status != "success" {
		t.Fatalf("task = %+v, %v", task, err)
	}
	if len(order) != 2 {
		t.Fatalf("order = %v", order)
	}

	order = nil
	failTask, err := tm.RunSync("fail", "Test", []Step{
		{Name: "a", Action: func() error { order = append(order, "a"); return nil }, Rollback: func() error { order = append(order, "rb-a"); return nil }},
		{Name: "b", Action: func() error { order = append(order, "b"); return nil }, Rollback: func() error { order = append(order, "rb-b"); return nil }},
		{Name: "c", Action: func() error { order = append(order, "c"); return errors.New("boom") }, Rollback: func() error { order = append(order, "rb-c"); return nil }},
		{Name: "d", Action: func() error { order = append(order, "d"); return nil }},
	})
	if err == nil || failTask.Status != "failed" {
		t.Fatalf("task = %+v, err=%v", failTask, err)
	}
	want := []string{"a", "b", "c", "rb-b", "rb-a"}
	if len(order) != len(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
	if failTask.Steps[2].Status != "failed" || failTask.Steps[3].Status != "pending" {
		t.Fatalf("steps = %+v", failTask.Steps)
	}
	if len(tm.List()) != 2 {
		t.Fatalf("tasks listed = %d", len(tm.List()))
	}
}
