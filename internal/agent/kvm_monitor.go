package agent

import (
	"strconv"
	"strings"
	"time"

	"cpanel/internal/execx"
)

type vmDiskStat struct {
	Name       string `json:"name"`
	Path       string `json:"path,omitempty"`
	Capacity   uint64 `json:"capacity"`
	Allocation uint64 `json:"allocation"`
	Physical   uint64 `json:"physical"`
	ReadBytes  uint64 `json:"readBytes"`
	WriteBytes uint64 `json:"writeBytes"`
	ReadReqs   uint64 `json:"readReqs"`
	WriteReqs  uint64 `json:"writeReqs"`
}

type vmNetStat struct {
	Name    string `json:"name"`
	RxBytes uint64 `json:"rxBytes"`
	TxBytes uint64 `json:"txBytes"`
	RxPkts  uint64 `json:"rxPkts"`
	TxPkts  uint64 `json:"txPkts"`
}

type vmVCPUStat struct {
	Index int    `json:"index"`
	State string `json:"state,omitempty"`
	Time  uint64 `json:"time"`
}

func domStateName(code string) string {
	switch strings.TrimSpace(code) {
	case "0":
		return "nostate"
	case "1":
		return "running"
	case "2":
		return "blocked"
	case "3":
		return "paused"
	case "4":
		return "shutdown"
	case "5":
		return "shutoff"
	case "6":
		return "crashed"
	case "7":
		return "pmsuspended"
	default:
		return "unknown"
	}
}

func parseDomStats(out string) map[string]any {
	fields := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '\'' && v[len(v)-1] == '\'') || (v[0] == '"' && v[len(v)-1] == '"')) {
			v = v[1 : len(v)-1]
		}
		fields[k] = v
	}
	u := func(key string) uint64 {
		n, _ := strconv.ParseUint(strings.TrimSpace(fields[key]), 10, 64)
		return n
	}
	stateCode := fields["state.state"]
	state := domStateName(stateCode)
	if state == "unknown" && fields["state.state"] == "" {
		state = "unknown"
	}
	vcpus := make([]vmVCPUStat, 0)
	seenVCPU := map[int]bool{}
	for k := range fields {
		if !strings.HasPrefix(k, "vcpu.") {
			continue
		}
		rest := strings.TrimPrefix(k, "vcpu.")
		idxStr, _, ok := strings.Cut(rest, ".")
		if !ok {
			continue
		}
		idx, err := strconv.Atoi(idxStr)
		if err != nil || idx < 0 || idx > 4096 {
			continue
		}
		if !seenVCPU[idx] {
			seenVCPU[idx] = true
			vcpus = append(vcpus, vmVCPUStat{Index: idx, State: fields["vcpu."+idxStr+".state"], Time: u("vcpu." + idxStr + ".time")})
		}
	}
	maxVCPU := int(u("vcpu.maximum"))
	if maxVCPU == 0 {
		maxVCPU = int(u("vcpu.current"))
	}
	if maxVCPU == 0 {
		maxVCPU = len(vcpus)
	}
	if maxVCPU == 0 {
		maxVCPU = 1
	}
	disks := make([]vmDiskStat, 0)
	diskIdx := map[int]*vmDiskStat{}
	netIdx := map[int]*vmNetStat{}
	netOrder := make([]int, 0)
	for k, v := range fields {
		if strings.HasPrefix(k, "block.") {
			rest := strings.TrimPrefix(k, "block.")
			idxStr, field, ok := strings.Cut(rest, ".")
			if !ok {
				continue
			}
			idx, err := strconv.Atoi(idxStr)
			if err != nil || idx < 0 {
				continue
			}
			d := diskIdx[idx]
			if d == nil {
				d = &vmDiskStat{}
				diskIdx[idx] = d
			}
			switch field {
			case "name":
				d.Name = v
			case "path":
				d.Path = v
			case "capacity":
				d.Capacity = u(k)
			case "allocation":
				d.Allocation = u(k)
			case "physical":
				d.Physical = u(k)
			case "rd.bytes":
				d.ReadBytes = u(k)
			case "wr.bytes":
				d.WriteBytes = u(k)
			case "rd.reqs":
				d.ReadReqs = u(k)
			case "wr.reqs":
				d.WriteReqs = u(k)
			}
		}
		if strings.HasPrefix(k, "net.") {
			rest := strings.TrimPrefix(k, "net.")
			idxStr, field, ok := strings.Cut(rest, ".")
			if !ok {
				continue
			}
			idx, err := strconv.Atoi(idxStr)
			if err != nil || idx < 0 {
				continue
			}
			n := netIdx[idx]
			if n == nil {
				n = &vmNetStat{}
				netIdx[idx] = n
				netOrder = append(netOrder, idx)
			}
			switch field {
			case "name":
				n.Name = v
			case "rx.bytes":
				n.RxBytes = u(k)
			case "tx.bytes":
				n.TxBytes = u(k)
			case "rx.pkts":
				n.RxPkts = u(k)
			case "tx.pkts":
				n.TxPkts = u(k)
			}
		}
	}
	// Keep deterministic ordering by block index.
	for i := 0; i <= len(diskIdx)+64 && len(disks) < len(diskIdx); i++ {
		if d := diskIdx[i]; d != nil {
			if d.Name == "" && d.Path != "" {
				d.Name = d.Path
			}
			disks = append(disks, *d)
		}
	}
	nets := make([]vmNetStat, 0, len(netOrder))
	for _, idx := range netOrder {
		if n := netIdx[idx]; n != nil {
			if n.Name == "" {
				n.Name = "net" + strconv.Itoa(idx)
			}
			nets = append(nets, *n)
		}
	}
	if len(vcpus) > 0 {
		// stable order by index
		for i := 1; i < len(vcpus); i++ {
			for j := i; j > 0 && vcpus[j].Index < vcpus[j-1].Index; j-- {
				vcpus[j], vcpus[j-1] = vcpus[j-1], vcpus[j]
			}
		}
	}
	memCur := u("balloon.current") * 1024
	memMax := u("balloon.maximum") * 1024
	if memMax == 0 {
		memMax = memCur
	}
	return map[string]any{
		"state": state, "stateCode": stateCode,
		"vcpus": maxVCPU, "vcpuCurrent": u("vcpu.current"), "vcpuStats": vcpus,
		"cpuTime": u("cpu.time"), "cpuUser": u("cpu.user"), "cpuSystem": u("cpu.system"),
		"memoryCurrent": memCur, "memoryMaximum": memMax, "memoryAvailable": u("balloon.available") * 1024,
		"disks": disks, "nets": nets,
	}
}

func (a *Agent) kvmMonitor(name string) (map[string]any, error) {
	if err := kvmValidateName(name); err != nil {
		return nil, err
	}
	if !kvmInstalled() {
		return nil, badRequest("virsh is not available on this host")
	}
	out, err := execx.Run(10*time.Second, "", "virsh", "domstats", name)
	if err != nil {
		return nil, badRequest("domstats failed: %s", strings.TrimSpace(out+" "+err.Error()))
	}
	res := parseDomStats(out)
	res["name"] = name
	res["checkedAt"] = time.Now().UnixMilli()
	return res, nil
}
