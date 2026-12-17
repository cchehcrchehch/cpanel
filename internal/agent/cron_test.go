package agent

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qdpanel/internal/config"
	"qdpanel/internal/store"
)

func TestParseSchedule(t *testing.T) {
	base := time.Date(2026, 1, 1, 2, 59, 0, 0, time.UTC)
	s, err := ParseSchedule("0 3 * * *")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Next(base); !got.Equal(time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)) {
		t.Fatalf("next = %v", got)
	}
	s, _ = ParseSchedule("*/15 * * * *")
	if got := s.Next(time.Date(2026, 1, 1, 10, 7, 0, 0, time.UTC)); got.Minute() != 15 || got.Hour() != 10 {
		t.Fatalf("next */15 = %v", got)
	}
	s, _ = ParseSchedule("0 0 * * 7")
	if got := s.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); got.Weekday() != time.Sunday {
		t.Fatalf("weekday 7 should mean Sunday, got %v", got)
	}
	s, _ = ParseSchedule("5,35 1-2 * * 1-5")
	if got := s.Next(time.Date(2026, 1, 1, 1, 6, 0, 0, time.UTC)); got.Minute() != 35 || got.Hour() != 1 {
		t.Fatalf("list/range next = %v", got)
	}
	for _, expr := range []string{"", "* * * *", "60 * * * *", "*/0 * * * *", "a b c d e", "* * * * 8"} {
		if _, err := ParseSchedule(expr); err == nil {
			t.Errorf("schedule %q should be rejected", expr)
		}
	}
}

func TestCronJobLifecycle(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir()}
	st, err := store.Open(filepath.Join(cfg.DataDir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{cfg: cfg, store: st}
	c := NewCron(a, st)
	defer c.Stop()

	job, err := c.Add(CronJob{Name: "echo", Schedule: "0 3 * * *", Command: "echo hello-cron"})
	if err != nil {
		t.Fatal(err)
	}
	if job.ID == "" || job.NextRun == 0 || !job.Enabled {
		t.Fatalf("unexpected job: %+v", job)
	}
	if _, err := c.Add(CronJob{Name: "bad", Schedule: "invalid", Command: "true"}); err == nil {
		t.Fatal("invalid schedule should fail")
	}
	if _, err := c.Add(CronJob{Name: "bad2", Schedule: "* * * * *", Command: "   "}); err == nil {
		t.Fatal("empty command should fail")
	}
	res, err := c.RunNow(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res["status"] != "success" || !strings.Contains(res["output"].(string), "hello-cron") {
		t.Fatalf("run result = %v", res)
	}
	toggled, err := c.Toggle(job.ID, false)
	if err != nil || toggled.Enabled {
		t.Fatalf("toggle = %+v, %v", toggled, err)
	}
	if len(c.List()) != 1 {
		t.Fatal("expected one job")
	}
	if err := c.Delete(job.ID); err != nil {
		t.Fatal(err)
	}
	if len(c.List()) != 0 {
		t.Fatal("expected zero jobs after delete")
	}
	if err := c.Delete("missing"); err == nil {
		t.Fatal("deleting missing job should fail")
	}
}
