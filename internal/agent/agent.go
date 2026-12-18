package agent

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"cpanel/internal/config"
	"cpanel/internal/httpx"
	"cpanel/internal/store"
)

type APIError struct {
	Code int
	Msg  string
}

func (e *APIError) Error() string { return e.Msg }

func badRequest(format string, args ...any) error {
	return &APIError{Code: http.StatusBadRequest, Msg: fmt.Sprintf(format, args...)}
}

func notFound(format string, args ...any) error {
	return &APIError{Code: http.StatusNotFound, Msg: fmt.Sprintf(format, args...)}
}

type Agent struct {
	cfg        *config.Config
	store      *store.Store
	host       *HostMonitor
	history    *History
	files      *FileManager
	tasks      *TaskManager
	cron       *Cron
	cyjhMu     sync.Mutex
	appsSyncMu sync.Mutex
}

func New(cfg *config.Config, st *store.Store) *Agent {
	protected := []string{
		"/proc", "/sys", "/dev",
		"/etc/shadow", "/etc/gshadow", "/etc/sudoers", "/etc/sudoers.d",
		cfg.DataDir, cfg.SocketPath,
	}
	a := &Agent{
		cfg:   cfg,
		store: st,
		host:  &HostMonitor{},
		files: NewFileManager(splitList(cfg.FileRoots, ":"), protected),
	}
	a.history = NewHistory(filepath.Join(cfg.DataDir, "history.json"), a.host)
	a.tasks = NewTaskManager(cfg, st)
	a.cron = NewCron(a, st)
	go a.history.Run()
	go a.cron.Run()
	return a
}

func (a *Agent) Close() {
	a.history.Stop()
	a.cron.Stop()
}

func codeFor(err error) int {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Code > 0 {
		return apiErr.Code
	}
	if errors.Is(err, os.ErrNotExist) {
		return http.StatusNotFound
	}
	if errors.Is(err, os.ErrPermission) {
		return http.StatusForbidden
	}
	return http.StatusInternalServerError
}

func (a *Agent) route(w http.ResponseWriter, r *http.Request, fn func(*http.Request) (any, error)) {
	data, err := fn(r)
	if err != nil {
		httpx.Err(w, codeFor(err), err.Error())
		return
	}
	httpx.OK(w, data)
}

func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v2/health", func(w http.ResponseWriter, r *http.Request) {
		httpx.OK(w, map[string]any{"status": "ok"})
	})

	// Host monitoring
	mux.HandleFunc("GET /api/v2/hosts/monitor", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.host.Snapshot(), nil })
	})
	mux.HandleFunc("GET /api/v2/hosts/history", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			metric := httpx.BindQuery(r, "metric", "cpu")
			hours := 1
			if v := httpx.BindQuery(r, "hours", "1"); v != "" {
				if n, err := parseInt(v); err == nil && n > 0 && n <= 168 {
					hours = n
				}
			}
			since := time.Now().Add(-time.Duration(hours) * time.Hour).Unix()
			points := a.history.Series(metric, since)
			return map[string]any{"metric": metric, "hours": hours, "points": points}, nil
		})
	})

	// Processes
	mux.HandleFunc("GET /api/v2/processes", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			list, err := a.listProcesses()
			return map[string]any{"items": list, "total": len(list)}, err
		})
	})
	mux.HandleFunc("POST /api/v2/processes/kill", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				PID    int    `json:"pid"`
				Signal string `json:"signal"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			if err := a.killProcess(req.PID, req.Signal); err != nil {
				return nil, err
			}
			return map[string]any{"pid": req.PID}, nil
		})
	})

	// Files
	mux.HandleFunc("GET /api/v2/files/roots", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			return map[string]any{"roots": a.files.Roots()}, nil
		})
	})
	mux.HandleFunc("GET /api/v2/files/list", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			return a.files.List(r.URL.Query().Get("path"))
		})
	})
	mux.HandleFunc("GET /api/v2/files/read", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			return a.files.Read(r.URL.Query().Get("path"))
		})
	})
	mux.HandleFunc("POST /api/v2/files/write", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			}
			if err := httpx.Decode(r, maxWriteFile+4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.files.WriteFile(req.Path, []byte(req.Content))
		})
	})
	mux.HandleFunc("POST /api/v2/files/mkdir", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Path string `json:"path"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.files.Mkdir(req.Path)
		})
	})
	mux.HandleFunc("POST /api/v2/files/rename", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Path    string `json:"path"`
				NewPath string `json:"newPath"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.files.Rename(req.Path, req.NewPath)
		})
	})
	mux.HandleFunc("POST /api/v2/files/delete", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Path string `json:"path"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.files.Delete(req.Path)
		})
	})
	mux.HandleFunc("GET /api/v2/files/download", a.handleFileDownload)
	mux.HandleFunc("POST /api/v2/files/upload", a.handleFileUpload)
	mux.HandleFunc("POST /api/v2/files/chmod", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Path string `json:"path"`
				Mode string `json:"mode"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.files.Chmod(req.Path, req.Mode)
		})
	})
	mux.HandleFunc("POST /api/v2/files/create", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			}
			if err := httpx.Decode(r, maxWriteFile+4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.files.CreateFile(req.Path, []byte(req.Content))
		})
	})
	mux.HandleFunc("POST /api/v2/files/copy", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Path   string `json:"path"`
				Target string `json:"target"`
			}
			if err := httpx.Decode(r, 8192, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.files.Copy(req.Path, req.Target)
		})
	})
	mux.HandleFunc("POST /api/v2/files/compress", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Path   string `json:"path"`
				Target string `json:"target"`
				Format string `json:"format"`
			}
			if err := httpx.Decode(r, 8192, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.files.Compress(req.Path, req.Target, req.Format)
		})
	})
	mux.HandleFunc("POST /api/v2/files/extract", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Path   string `json:"path"`
				Target string `json:"target"`
			}
			if err := httpx.Decode(r, 8192, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.files.Extract(req.Path, req.Target)
		})
	})
	mux.HandleFunc("GET /api/v2/files/search", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			return a.files.Search(r.URL.Query().Get("path"), r.URL.Query().Get("q"), limit)
		})
	})

	// Terminal (WebSocket)
	mux.HandleFunc("GET /api/v2/terminal/ws", a.handleTerminalWS)

	// Containers / images
	mux.HandleFunc("GET /api/v2/containers", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			list, err := a.listContainers()
			return map[string]any{"items": list, "total": len(list)}, err
		})
	})
	mux.HandleFunc("GET /api/v2/virt/overview", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.virtOverview(), nil })
	})
	mux.HandleFunc("GET /api/v2/kvm/isos", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.kvmIsos(), nil })
	})
	mux.HandleFunc("GET /api/v2/kvm/config", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.kvmConfig(r.URL.Query().Get("name")) })
	})
	mux.HandleFunc("GET /api/v2/kvm/monitor", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.kvmMonitor(r.URL.Query().Get("name")) })
	})
	mux.HandleFunc("POST /api/v2/kvm/create", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req kvmCreateReq
			if err := httpx.Decode(r, 8192, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.kvmCreate(req)
		})
	})
	mux.HandleFunc("GET /api/v2/kvm", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.kvmList(), nil })
	})
	mux.HandleFunc("POST /api/v2/kvm/action", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name   string `json:"name"`
				Action string `json:"action"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.kvmAction(req.Name, req.Action)
		})
	})
	mux.HandleFunc("GET /api/v2/kvm/snapshots", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.kvmSnapshots(r.URL.Query().Get("name")) })
	})
	mux.HandleFunc("POST /api/v2/kvm/snapshots/action", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				VM          string `json:"vm"`
				Snapshot    string `json:"snapshot"`
				Action      string `json:"action"`
				Description string `json:"description"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.kvmSnapshotAction(req.VM, req.Snapshot, req.Action, req.Description)
		})
	})
	mux.HandleFunc("GET /api/v2/lxc", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.lxcList(), nil })
	})
	mux.HandleFunc("POST /api/v2/lxc/action", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name   string `json:"name"`
				Action string `json:"action"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.lxcAction(req.Name, req.Action)
		})
	})
	mux.HandleFunc("POST /api/v2/lxc/create", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name     string `json:"name"`
				Template string `json:"template"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.lxcCreate(req.Name, req.Template)
		})
	})
	mux.HandleFunc("POST /api/v2/containers/action", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				ID     string `json:"id"`
				Action string `json:"action"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return nil, a.containerAction(req.ID, req.Action)
		})
	})
	mux.HandleFunc("GET /api/v2/containers/logs", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			tail := 200
			if v := r.URL.Query().Get("tail"); v != "" {
				if n, err := parseInt(v); err == nil && n > 0 && n <= 5000 {
					tail = n
				}
			}
			out, err := a.containerLogs(r.URL.Query().Get("id"), tail)
			return map[string]any{"logs": out}, err
		})
	})
	mux.HandleFunc("GET /api/v2/images", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			list, err := a.listImages()
			return map[string]any{"items": list, "total": len(list), "dockerAvailable": dockerAvailable()}, err
		})
	})
	mux.HandleFunc("POST /api/v2/images/pull", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Image string `json:"image"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.pullImage(req.Image)
		})
	})
	mux.HandleFunc("POST /api/v2/images/remove", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Image string `json:"image"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.removeImage(req.Image)
		})
	})
	mux.HandleFunc("GET /api/v2/networks", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			list, err := a.listNetworks()
			return map[string]any{"items": list, "total": len(list)}, err
		})
	})
	mux.HandleFunc("POST /api/v2/networks/create", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name   string `json:"name"`
				Driver string `json:"driver"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.createNetwork(req.Name, req.Driver)
		})
	})
	mux.HandleFunc("POST /api/v2/networks/remove", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				ID string `json:"id"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.removeNetwork(req.ID)
		})
	})
	mux.HandleFunc("GET /api/v2/volumes", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			list, err := a.listVolumes()
			return map[string]any{"items": list, "total": len(list)}, err
		})
	})
	mux.HandleFunc("POST /api/v2/volumes/create", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name string `json:"name"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.createVolume(req.Name)
		})
	})
	mux.HandleFunc("POST /api/v2/volumes/remove", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name string `json:"name"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.removeVolume(req.Name)
		})
	})
	mux.HandleFunc("GET /api/v2/compose", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.listCompose() })
	})
	mux.HandleFunc("GET /api/v2/compose/detail", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.composeDetail(r.URL.Query().Get("name")) })
	})
	mux.HandleFunc("POST /api/v2/compose/save", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name    string `json:"name"`
				Content string `json:"content"`
			}
			if err := httpx.Decode(r, int64(composeMaxConfigSize+8192), &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.composeSave(req.Name, req.Content)
		})
	})
	mux.HandleFunc("POST /api/v2/compose/delete", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name string `json:"name"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.composeDelete(req.Name)
		})
	})
	mux.HandleFunc("POST /api/v2/compose/action", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name   string `json:"name"`
				Action string `json:"action"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.composeAction(req.Name, req.Action)
		})
	})
	mux.HandleFunc("GET /api/v2/system/info", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.systemInfo() })
	})
	mux.HandleFunc("GET /api/v2/update/check", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.updateCheck() })
	})
	mux.HandleFunc("POST /api/v2/update/apply", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.updateApply() })
	})
	mux.HandleFunc("GET /api/v2/cyjh/info", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.cyjhInfo(), nil })
	})
	mux.HandleFunc("POST /api/v2/deps/install", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				ID string `json:"id"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.installDependency(req.ID)
		})
	})
	mux.HandleFunc("POST /api/v2/cyjh/run", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Action string   `json:"action"`
				Args   []string `json:"args"`
			}
			if err := httpx.Decode(r, 16384, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.runCyjh(req.Action, req.Args)
		})
	})
	mux.HandleFunc("GET /api/v2/databases", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			list := a.databases()
			items := make([]dbView, 0, len(list))
			for _, p := range list {
				items = append(items, p.view())
			}
			return map[string]any{"items": items, "total": len(items)}, nil
		})
	})
	mux.HandleFunc("POST /api/v2/databases/save", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req dbProfile
			if err := httpx.Decode(r, 16384, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.saveDatabase(req)
		})
	})
	mux.HandleFunc("POST /api/v2/databases/delete", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				ID string `json:"id"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			if err := a.deleteDatabase(req.ID); err != nil {
				return nil, err
			}
			return map[string]any{"deleted": req.ID}, nil
		})
	})
	mux.HandleFunc("POST /api/v2/databases/test", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				ID string `json:"id"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.testDatabase(req.ID)
		})
	})
	mux.HandleFunc("POST /api/v2/databases/query", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				ID      string `json:"id"`
				Command string `json:"command"`
			}
			if err := httpx.Decode(r, 16384, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.queryDatabase(req.ID, req.Command)
		})
	})

	// App catalog
	mux.HandleFunc("GET /api/v2/apps", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.listApps() })
	})
	mux.HandleFunc("GET /api/v2/apps/detail", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.appDetail(r.URL.Query().Get("name")) })
	})
	mux.HandleFunc("POST /api/v2/apps/sync", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.syncDockerStore() })
	})
	mux.HandleFunc("GET /api/v2/apps/icon", a.handleAppIcon)
	mux.HandleFunc("POST /api/v2/apps/install", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name string `json:"name"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.installApp(req.Name)
		})
	})
	mux.HandleFunc("POST /api/v2/apps/uninstall", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name string `json:"name"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.uninstallApp(req.Name)
		})
	})

	// Websites / nginx
	mux.HandleFunc("GET /api/v2/websites", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.listSites() })
	})
	mux.HandleFunc("GET /api/v2/websites/config", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.siteConfig(r.URL.Query().Get("name")) })
	})
	mux.HandleFunc("POST /api/v2/websites", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req Site
			if err := httpx.Decode(r, 8192, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.saveSite(req)
		})
	})
	mux.HandleFunc("POST /api/v2/websites/delete", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name string `json:"name"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.deleteSite(req.Name)
		})
	})

	// Cronjobs
	mux.HandleFunc("GET /api/v2/cronjobs", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return map[string]any{"items": a.cron.List()}, nil })
	})
	mux.HandleFunc("POST /api/v2/cronjobs", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req CronJob
			if err := httpx.Decode(r, 32<<10, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.cron.Add(req)
		})
	})
	mux.HandleFunc("POST /api/v2/cronjobs/delete", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				ID string `json:"id"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return nil, a.cron.Delete(req.ID)
		})
	})
	mux.HandleFunc("POST /api/v2/cronjobs/toggle", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				ID      string `json:"id"`
				Enabled bool   `json:"enabled"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.cron.Toggle(req.ID, req.Enabled)
		})
	})
	mux.HandleFunc("POST /api/v2/cronjobs/run", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				ID string `json:"id"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.cron.RunNow(req.ID)
		})
	})

	// Backups
	mux.HandleFunc("GET /api/v2/backups", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.listBackups() })
	})
	mux.HandleFunc("POST /api/v2/backups/create", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Path string `json:"path"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.createBackup(req.Path)
		})
	})
	mux.HandleFunc("POST /api/v2/backups/restore", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name   string `json:"name"`
				Target string `json:"target"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.restoreBackup(req.Name, req.Target)
		})
	})
	mux.HandleFunc("POST /api/v2/backups/delete", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name string `json:"name"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return nil, a.deleteBackup(req.Name)
		})
	})

	// Firewall
	mux.HandleFunc("GET /api/v2/firewall/ports", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.listListeningPorts() })
	})
	mux.HandleFunc("POST /api/v2/firewall/rule", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Port     int    `json:"port"`
				Protocol string `json:"protocol"`
				Action   string `json:"action"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.applyFirewallRule(req.Port, req.Protocol, req.Action)
		})
	})

	// System services
	mux.HandleFunc("GET /api/v2/services", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return a.listServices() })
	})
	mux.HandleFunc("POST /api/v2/services/action", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) {
			var req struct {
				Name   string `json:"name"`
				Action string `json:"action"`
			}
			if err := httpx.Decode(r, 4096, &req); err != nil {
				return nil, badRequest("invalid request: %v", err)
			}
			return a.serviceAction(req.Name, req.Action)
		})
	})

	// Tasks
	mux.HandleFunc("GET /api/v2/tasks", func(w http.ResponseWriter, r *http.Request) {
		a.route(w, r, func(r *http.Request) (any, error) { return map[string]any{"items": a.tasks.List()}, nil })
	})

	return httpx.Chain(mux, httpx.Recover, httpx.AccessLog, httpx.SecurityHeaders)
}

func parseInt(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
	return n, err
}
