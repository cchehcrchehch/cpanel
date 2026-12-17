package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"qdpanel/internal/auth"
	"qdpanel/internal/config"
	"qdpanel/internal/store"
)

type Step struct {
	Name     string
	Action   func() error
	Rollback func() error
}

type StepState struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type Task struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Scope     string      `json:"scope"`
	Status    string      `json:"status"`
	Steps     []StepState `json:"steps"`
	Logs      []string    `json:"logs"`
	CreatedAt int64       `json:"createdAt"`
	UpdatedAt int64       `json:"updatedAt"`
}

type TaskManager struct {
	mu    sync.Mutex
	cfg   *config.Config
	store *store.Store
	tasks []*Task
}

const tasksKey = "agent.tasks"

func NewTaskManager(cfg *config.Config, st *store.Store) *TaskManager {
	m := &TaskManager{cfg: cfg, store: st}
	_ = st.Get(tasksKey, &m.tasks)
	if m.tasks == nil {
		m.tasks = []*Task{}
	}
	return m
}

func (m *TaskManager) List() []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Task, 0, len(m.tasks))
	for i := len(m.tasks) - 1; i >= 0; i-- {
		out = append(out, *m.tasks[i])
	}
	return out
}

func (m *TaskManager) create(name, scope string, steps []Step) (*Task, []Step) {
	t := &Task{
		ID:        auth.RandomToken(8),
		Name:      name,
		Scope:     scope,
		Status:    "running",
		CreatedAt: time.Now().Unix(),
		UpdatedAt: time.Now().Unix(),
	}
	for _, s := range steps {
		t.Steps = append(t.Steps, StepState{Name: s.Name, Status: "pending"})
	}
	m.mu.Lock()
	m.tasks = append(m.tasks, t)
	if len(m.tasks) > 200 {
		m.tasks = m.tasks[len(m.tasks)-200:]
	}
	m.logLocked(t, "task started: "+name)
	m.saveLocked()
	m.mu.Unlock()
	return t, steps
}

func (m *TaskManager) logLocked(t *Task, line string) {
	entry := time.Now().Format("15:04:05") + " " + line
	t.Logs = append(t.Logs, entry)
	if len(t.Logs) > 200 {
		t.Logs = t.Logs[len(t.Logs)-200:]
	}
	t.UpdatedAt = time.Now().Unix()
	dir := filepath.Join(m.cfg.DataDir, "logs", "tasks")
	_ = os.MkdirAll(dir, 0700)
	f, err := os.OpenFile(filepath.Join(dir, t.ID+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err == nil {
		_, _ = f.WriteString(time.Now().Format(time.RFC3339) + " " + line + "\n")
		f.Close()
	}
}

func (m *TaskManager) saveLocked() {
	b, err := json.Marshal(m.tasks)
	if err != nil {
		return
	}
	_ = m.store.Set(tasksKey, json.RawMessage(b))
}

// Run creates a task and executes its steps asynchronously.
func (m *TaskManager) Run(name, scope string, steps []Step) *Task {
	t, steps := m.create(name, scope, steps)
	go m.execute(t, steps)
	return t
}

// RunSync creates a task and executes it in the calling goroutine, returning
// the final task and the execution error.
func (m *TaskManager) RunSync(name, scope string, steps []Step) (*Task, error) {
	t, steps := m.create(name, scope, steps)
	return t, m.execute(t, steps)
}

func (m *TaskManager) execute(t *Task, steps []Step) error {
	var runErr error
	for i, step := range steps {
		m.mu.Lock()
		t.Steps[i].Status = "running"
		m.logLocked(t, "step: "+step.Name)
		m.saveLocked()
		m.mu.Unlock()

		err := step.Action()
		m.mu.Lock()
		if err != nil {
			t.Steps[i].Status = "failed"
			t.Steps[i].Error = err.Error()
			t.Status = "failed"
			m.logLocked(t, "step failed: "+step.Name+": "+err.Error())
		} else {
			t.Steps[i].Status = "success"
			m.logLocked(t, "step ok: "+step.Name)
		}
		m.saveLocked()
		m.mu.Unlock()
		if err != nil {
			runErr = err
			// Roll back already completed steps in reverse order.
			for j := i - 1; j >= 0; j-- {
				if steps[j].Rollback == nil {
					continue
				}
				rbErr := steps[j].Rollback()
				m.mu.Lock()
				if rbErr != nil {
					m.logLocked(t, fmt.Sprintf("rollback failed: %s: %v", steps[j].Name, rbErr))
				} else {
					m.logLocked(t, "rollback ok: "+steps[j].Name)
				}
				m.saveLocked()
				m.mu.Unlock()
			}
			break
		}
	}
	m.mu.Lock()
	if runErr == nil {
		t.Status = "success"
		m.logLocked(t, "task finished")
	} else {
		m.logLocked(t, "task failed")
	}
	m.saveLocked()
	m.mu.Unlock()
	return runErr
}
