package agent

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"qdpanel/internal/version"
)

type HostMonitor struct {
	mu        sync.Mutex
	prevTotal uint64
	prevIdle  uint64
	havePrev  bool
	lastCPU   float64
	lastAt    time.Time
}

type HostInfo struct {
	Hostname     string  `json:"hostname"`
	OS           string  `json:"os"`
	Kernel       string  `json:"kernel"`
	Arch         string  `json:"arch"`
	CPUCores     int     `json:"cpuCores"`
	CPUPercent   float64 `json:"cpuPercent"`
	UptimeSec    float64 `json:"uptimeSec"`
	Load1        float64 `json:"load1"`
	Load5        float64 `json:"load5"`
	Load15       float64 `json:"load15"`
	MemTotal     uint64  `json:"memTotal"`
	MemUsed      uint64  `json:"memUsed"`
	MemAvailable uint64  `json:"memAvailable"`
	SwapTotal    uint64  `json:"swapTotal"`
	SwapUsed     uint64  `json:"swapUsed"`
	DiskTotal    uint64  `json:"diskTotal"`
	DiskUsed     uint64  `json:"diskUsed"`
	NetRxBytes   uint64  `json:"netRxBytes"`
	NetTxBytes   uint64  `json:"netTxBytes"`
	PanelVersion string  `json:"panelVersion"`
}

func (h *HostMonitor) Snapshot() HostInfo {
	info := HostInfo{
		Arch:         runtime.GOARCH,
		CPUCores:     runtime.NumCPU(),
		PanelVersion: version.Version,
	}
	info.Hostname, _ = os.Hostname()
	info.OS = osPrettyName()
	info.Kernel = readFirstLine("/proc/sys/kernel/osrelease")
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) > 0 {
			info.UptimeSec, _ = strconv.ParseFloat(fields[0], 64)
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) >= 3 {
			info.Load1, _ = strconv.ParseFloat(fields[0], 64)
			info.Load5, _ = strconv.ParseFloat(fields[1], 64)
			info.Load15, _ = strconv.ParseFloat(fields[2], 64)
		}
	}
	info.CPUPercent = h.cpuPercent()
	info.MemTotal, info.MemAvailable, info.SwapTotal, info.SwapUsed = memInfo()
	if info.MemTotal >= info.MemAvailable {
		info.MemUsed = info.MemTotal - info.MemAvailable
	}
	info.DiskTotal, info.DiskUsed = diskUsage("/")
	info.NetRxBytes, info.NetTxBytes = netBytes()
	return info
}

func (h *HostMonitor) cpuPercent() float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	total, idle, ok := readCPUStat()
	if !ok {
		return 0
	}
	now := time.Now()
	if !h.havePrev || now.Sub(h.lastAt) > 5*time.Second {
		// No recent reading: take a short window so the first call is meaningful.
		if h.havePrev && now.Sub(h.lastAt) < 100*time.Millisecond {
			return h.lastCPU
		}
		h.prevTotal, h.prevIdle, h.havePrev, h.lastAt = total, idle, true, now
		time.Sleep(100 * time.Millisecond)
		total, idle, ok = readCPUStat()
		if !ok {
			return h.lastCPU
		}
		now = time.Now()
	}
	dt := total - h.prevTotal
	di := idle - h.prevIdle
	h.prevTotal, h.prevIdle, h.lastAt = total, idle, now
	if dt == 0 {
		return h.lastCPU
	}
	percent := (1 - float64(di)/float64(dt)) * 100
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	h.lastCPU = percent
	return percent
}

func readCPUStat() (total, idle uint64, ok bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	line := strings.SplitN(string(b), "\n", 2)[0]
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	// user nice system idle iowait irq softirq steal (skip guest/guest_nice)
	for i := 1; i < len(fields) && i <= 8; i++ {
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			return 0, 0, false
		}
		total += v
		if i == 4 || i == 5 { // idle + iowait
			idle += v
		}
	}
	return total, idle, true
}

func memInfo() (total, available, swapTotal, swapUsed uint64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return
	}
	defer f.Close()
	vals := map[string]uint64{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		key := line[:idx]
		fields := strings.Fields(line[idx+1:])
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		vals[key] = v * 1024
	}
	total = vals["MemTotal"]
	available = vals["MemAvailable"]
	if available == 0 {
		available = vals["MemFree"] + vals["Buffers"] + vals["Cached"]
	}
	swapTotal = vals["SwapTotal"]
	free := vals["SwapFree"]
	if swapTotal > free {
		swapUsed = swapTotal - free
	}
	return
}

func diskUsage(path string) (total, used uint64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0
	}
	bsize := uint64(st.Bsize)
	total = st.Blocks * bsize
	free := st.Bfree * bsize
	if total > free {
		used = total - free
	}
	return
}

func netBytes() (rx, tx uint64) {
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			first = false
			continue
		}
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		if name == "lo" {
			continue
		}
		fields := strings.Fields(line[idx+1:])
		if len(fields) < 9 {
			continue
		}
		r, _ := strconv.ParseUint(fields[0], 10, 64)
		t, _ := strconv.ParseUint(fields[8], 10, 64)
		rx += r
		tx += t
	}
	return
}

func osPrettyName() string {
	f, err := os.Open("/etc/os-release")
	if err != nil {
		return runtime.GOOS
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			v := strings.TrimPrefix(line, "PRETTY_NAME=")
			return strings.Trim(v, `"`)
		}
	}
	return runtime.GOOS
}

func readFirstLine(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
	return line
}
