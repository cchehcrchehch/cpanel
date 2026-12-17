package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const historyMaxPoints = 7 * 24 * 60 * 2 // 7 days at 30 s

type Sample struct {
	T         int64   `json:"t"`
	CPU       float64 `json:"cpu"`
	MemUsed   uint64  `json:"memUsed"`
	MemTotal  uint64  `json:"memTotal"`
	DiskUsed  uint64  `json:"diskUsed"`
	DiskTotal uint64  `json:"diskTotal"`
	NetRx     uint64  `json:"netRx"`
	NetTx     uint64  `json:"netTx"`
}

type Point struct {
	T     int64   `json:"t"`
	Value float64 `json:"value"`
}

type History struct {
	mu      sync.Mutex
	path    string
	samples []Sample
	monitor *HostMonitor
	stop    chan struct{}
}

func NewHistory(path string, monitor *HostMonitor) *History {
	h := &History{path: path, monitor: monitor, stop: make(chan struct{})}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &h.samples)
		if len(h.samples) > historyMaxPoints {
			h.samples = h.samples[len(h.samples)-historyMaxPoints:]
		}
	}
	return h
}

func (h *History) Run() {
	h.Add(h.take())
	persistEvery := 0
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-ticker.C:
			h.Add(h.take())
			persistEvery++
			if persistEvery >= 10 {
				persistEvery = 0
				h.save()
			}
		}
	}
}

func (h *History) Stop() {
	select {
	case <-h.stop:
	default:
		close(h.stop)
	}
	h.save()
}

func (h *History) take() Sample {
	info := h.monitor.Snapshot()
	return Sample{
		T:         time.Now().Unix(),
		CPU:       round1(info.CPUPercent),
		MemUsed:   info.MemUsed,
		MemTotal:  info.MemTotal,
		DiskUsed:  info.DiskUsed,
		DiskTotal: info.DiskTotal,
		NetRx:     info.NetRxBytes,
		NetTx:     info.NetTxBytes,
	}
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}

func (h *History) Add(s Sample) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.samples = append(h.samples, s)
	if len(h.samples) > historyMaxPoints {
		h.samples = h.samples[len(h.samples)-historyMaxPoints:]
	}
}

func (h *History) save() {
	h.mu.Lock()
	b, err := json.Marshal(h.samples)
	h.mu.Unlock()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0700); err != nil {
		return
	}
	tmp := h.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return
	}
	_ = os.Rename(tmp, h.path)
}

func (h *History) Series(metric string, since int64) []Point {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Point, 0, 256)
	for _, s := range h.samples {
		if s.T < since {
			continue
		}
		var v float64
		switch metric {
		case "cpu":
			v = s.CPU
		case "mem":
			v = float64(s.MemUsed)
		case "disk":
			v = float64(s.DiskUsed)
		case "netRx":
			v = float64(s.NetRx)
		case "netTx":
			v = float64(s.NetTx)
		default:
			return out
		}
		out = append(out, Point{T: s.T, Value: v})
	}
	return out
}
