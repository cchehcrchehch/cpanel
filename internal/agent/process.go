package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

type ProcessInfo struct {
	PID     int     `json:"pid"`
	Name    string  `json:"name"`
	State   string  `json:"state"`
	User    string  `json:"user"`
	RSSKB   int64   `json:"rssKb"`
	CPUTime float64 `json:"cpuTimeSec"`
	Command string  `json:"command"`
}

func (a *Agent) listProcesses() ([]ProcessInfo, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	out := make([]ProcessInfo, 0, 256)
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid <= 0 {
			continue
		}
		info, ok := readProcess(pid)
		if ok {
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out, nil
}

func readProcess(pid int) (ProcessInfo, bool) {
	base := filepath.Join("/proc", strconv.Itoa(pid))
	comm, err := os.ReadFile(filepath.Join(base, "comm"))
	if err != nil {
		return ProcessInfo{}, false
	}
	info := ProcessInfo{PID: pid, Name: strings.TrimSpace(string(comm))}
	if b, err := os.ReadFile(filepath.Join(base, "stat")); err == nil {
		s := string(b)
		if i := strings.LastIndex(s, ")"); i >= 0 && i+2 < len(s) {
			fields := strings.Fields(s[i+2:])
			if len(fields) > 1 {
				info.State = fields[0]
			}
			if len(fields) > 13 {
				utime, _ := strconv.ParseInt(fields[11], 10, 64)
				stime, _ := strconv.ParseInt(fields[12], 10, 64)
				info.CPUTime = float64(utime+stime) / 100
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(base, "status")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					info.RSSKB, _ = strconv.ParseInt(fields[1], 10, 64)
				}
			}
			if strings.HasPrefix(line, "Uid:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					uid := fields[1]
					info.User = uid
					if b, err := os.ReadFile(filepath.Join(base, "loginuid")); err == nil {
						_ = b
					}
				}
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(base, "cmdline")); err == nil {
		info.Command = strings.TrimSpace(strings.ReplaceAll(string(b), "\x00", " "))
	}
	if info.Command == "" {
		info.Command = info.Name
	}
	return info, true
}

func (a *Agent) killProcess(pid int, signal string) error {
	if pid <= 1 {
		return badRequest("refusing to signal pid %d", pid)
	}
	if pid == os.Getpid() {
		return badRequest("refusing to signal the panel process")
	}
	sig := syscall.SIGTERM
	switch strings.ToUpper(signal) {
	case "", "TERM", "SIGTERM":
		sig = syscall.SIGTERM
	case "KILL", "SIGKILL":
		sig = syscall.SIGKILL
	case "HUP", "SIGHUP":
		sig = syscall.SIGHUP
	case "INT", "SIGINT":
		sig = syscall.SIGINT
	default:
		return badRequest("unsupported signal %q", signal)
	}
	if err := syscall.Kill(pid, sig); err != nil {
		return fmt.Errorf("kill %d: %w", pid, err)
	}
	return nil
}
