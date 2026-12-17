package agent

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"qdpanel/internal/auth"
	"qdpanel/internal/execx"
	"qdpanel/internal/store"
)

type CronJob struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Schedule   string `json:"schedule"`
	Command    string `json:"command"`
	Enabled    bool   `json:"enabled"`
	LastRun    int64  `json:"lastRun"`
	NextRun    int64  `json:"nextRun"`
	Status     string `json:"status"`
	LastOutput string `json:"lastOutput"`
}

// Schedule is a parsed 5-field cron expression.
type Schedule struct {
	fields [5]map[int]bool
	any    [5]bool
}

var fieldRanges = [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}

func ParseSchedule(expr string) (*Schedule, error) {
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return nil, fmt.Errorf("schedule must have 5 fields: minute hour day month weekday")
	}
	s := &Schedule{}
	for i := 0; i < 5; i++ {
		set, isAny, err := parseCronField(parts[i], fieldRanges[i][0], fieldRanges[i][1])
		if err != nil {
			return nil, fmt.Errorf("field %d (%s): %w", i+1, parts[i], err)
		}
		if i == 4 {
			normalized := map[int]bool{}
			for v := range set {
				if v == 7 {
					v = 0
				}
				normalized[v] = true
			}
			set = normalized
		}
		s.fields[i] = set
		s.any[i] = isAny
	}
	return s, nil
}

func parseCronField(field string, lo, hi int) (map[int]bool, bool, error) {
	set := map[int]bool{}
	if field == "*" {
		for v := lo; v <= hi; v++ {
			set[v] = true
		}
		return set, true, nil
	}
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false, fmt.Errorf("empty list item")
		}
		step := 1
		if slash := strings.IndexByte(part, '/'); slash >= 0 {
			v, err := strconv.Atoi(part[slash+1:])
			if err != nil || v <= 0 {
				return nil, false, fmt.Errorf("invalid step %q", part[slash+1:])
			}
			step = v
			part = part[:slash]
		}
		start, end := lo, hi
		if part != "*" {
			if dash := strings.IndexByte(part, '-'); dash >= 0 {
				a, err1 := strconv.Atoi(part[:dash])
				b, err2 := strconv.Atoi(part[dash+1:])
				if err1 != nil || err2 != nil {
					return nil, false, fmt.Errorf("invalid range %q", part)
				}
				start, end = a, b
			} else {
				v, err := strconv.Atoi(part)
				if err != nil {
					return nil, false, fmt.Errorf("invalid value %q", part)
				}
				start, end = v, v
			}
		}
		if start < lo || end > hi || start > end {
			return nil, false, fmt.Errorf("value out of range %d-%d", lo, hi)
		}
		for v := start; v <= end; v += step {
			set[v] = true
		}
	}
	return set, false, nil
}

func (s *Schedule) matches(t time.Time) bool {
	if !s.fields[0][t.Minute()] || !s.fields[1][t.Hour()] || !s.fields[3][int(t.Month())] {
		return false
	}
	domMatch := s.fields[2][t.Day()]
	dowMatch := s.fields[4][int(t.Weekday())]
	if s.any[2] && s.any[4] {
		return true
	}
	if s.any[2] {
		return dowMatch
	}
	if s.any[4] {
		return domMatch
	}
	return domMatch || dowMatch
}

// Next returns the first matching minute strictly after t.
func (s *Schedule) Next(after time.Time) time.Time {
	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(2, 0, 0)
	for t.Before(limit) {
		if s.matches(t) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

type Cron struct {
	a      *Agent
	mu     sync.Mutex
	jobs   []CronJob
	stop   chan struct{}
	runSet map[string]bool
}

const cronStoreKey = "agent.cron"

func NewCron(a *Agent, st *store.Store) *Cron {
	c := &Cron{a: a, stop: make(chan struct{}), runSet: map[string]bool{}}
	_ = st.Get(cronStoreKey, &c.jobs)
	if c.jobs == nil {
		c.jobs = []CronJob{}
	}
	return c
}

func (c *Cron) saveLocked() {
	_ = c.a.store.Set(cronStoreKey, c.jobs)
}

func (c *Cron) List() []CronJob {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]CronJob, len(c.jobs))
	copy(out, c.jobs)
	return out
}

func (c *Cron) Add(job CronJob) (CronJob, error) {
	job.Name = strings.TrimSpace(job.Name)
	job.Schedule = strings.TrimSpace(job.Schedule)
	job.Command = strings.TrimSpace(job.Command)
	if job.Name == "" || len(job.Name) > 100 {
		return job, badRequest("name is required (max 100 chars)")
	}
	if job.Command == "" || len(job.Command) > 2000 {
		return job, badRequest("command is required (max 2000 chars)")
	}
	sched, err := ParseSchedule(job.Schedule)
	if err != nil {
		return job, badRequest("%v", err)
	}
	job.ID = auth.RandomToken(6)
	job.Status = "idle"
	job.Enabled = true
	if next := sched.Next(time.Now()); !next.IsZero() {
		job.NextRun = next.Unix()
	}
	c.mu.Lock()
	c.jobs = append(c.jobs, job)
	c.saveLocked()
	c.mu.Unlock()
	return job, nil
}

func (c *Cron) Delete(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, j := range c.jobs {
		if j.ID == id {
			c.jobs = append(c.jobs[:i], c.jobs[i+1:]...)
			c.saveLocked()
			return nil
		}
	}
	return notFound("cronjob %q not found", id)
}

func (c *Cron) Toggle(id string, enabled bool) (CronJob, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.jobs {
		if c.jobs[i].ID == id {
			c.jobs[i].Enabled = enabled
			if enabled {
				if sched, err := ParseSchedule(c.jobs[i].Schedule); err == nil {
					if next := sched.Next(time.Now()); !next.IsZero() {
						c.jobs[i].NextRun = next.Unix()
					}
				}
			}
			c.saveLocked()
			return c.jobs[i], nil
		}
	}
	return CronJob{}, notFound("cronjob %q not found", id)
}

func (c *Cron) RunNow(id string) (map[string]any, error) {
	c.mu.Lock()
	var job *CronJob
	for i := range c.jobs {
		if c.jobs[i].ID == id {
			cp := c.jobs[i]
			job = &cp
			break
		}
	}
	c.mu.Unlock()
	if job == nil {
		return nil, notFound("cronjob %q not found", id)
	}
	status, output := c.execute(job.ID, job.Command)
	c.mu.Lock()
	for i := range c.jobs {
		if c.jobs[i].ID == id {
			c.jobs[i].LastRun = time.Now().Unix()
			c.jobs[i].Status = status
			c.jobs[i].LastOutput = output
			c.saveLocked()
		}
	}
	c.mu.Unlock()
	return map[string]any{"id": id, "status": status, "output": output}, nil
}

func (c *Cron) execute(id, command string) (string, string) {
	out, err := execx.RunShell(10*time.Minute, command)
	status := "success"
	if err != nil {
		status = "failed"
		if out == "" {
			out = err.Error()
		} else {
			out = out + "\n" + err.Error()
		}
	}
	if len(out) > 4000 {
		out = out[len(out)-4000:]
	}
	return status, out
}

func (c *Cron) Run() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-ticker.C:
			c.tick()
		}
	}
}

func (c *Cron) Stop() {
	select {
	case <-c.stop:
	default:
		close(c.stop)
	}
}

func (c *Cron) tick() {
	now := time.Now().Unix()
	type dueJob struct {
		id      string
		command string
	}
	var due []dueJob
	c.mu.Lock()
	for i := range c.jobs {
		j := &c.jobs[i]
		if !j.Enabled || j.NextRun == 0 || j.NextRun > now || c.runSet[j.ID] {
			continue
		}
		c.runSet[j.ID] = true
		due = append(due, dueJob{id: j.ID, command: j.Command})
		// Advance next run before running so a slow job never fires twice.
		if sched, err := ParseSchedule(j.Schedule); err == nil {
			if next := sched.Next(time.Now()); !next.IsZero() {
				j.NextRun = next.Unix()
			}
		}
	}
	c.mu.Unlock()
	for _, d := range due {
		go func(d dueJob) {
			status, output := c.execute(d.id, d.command)
			c.mu.Lock()
			for i := range c.jobs {
				if c.jobs[i].ID == d.id {
					c.jobs[i].LastRun = time.Now().Unix()
					c.jobs[i].Status = status
					c.jobs[i].LastOutput = output
				}
			}
			c.saveLocked()
			delete(c.runSet, d.id)
			c.mu.Unlock()
		}(d)
	}
}
