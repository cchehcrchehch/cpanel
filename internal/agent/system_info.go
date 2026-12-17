package agent

import (
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// systemInfo exposes read-only host details for the system toolbox page.
func (a *Agent) systemInfo() (map[string]any, error) {
	hostname, _ := os.Hostname()
	osRelease := map[string]string{}
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			osRelease[k] = strings.Trim(v, `"'`)
		}
	}
	kernel := ""
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		kernel = strings.TrimSpace(string(b))
	}
	uptimeSec := int64(0)
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if v, err := strconv.ParseFloat(f[0], 64); err == nil {
				uptimeSec = int64(v)
			}
		}
	}
	mem := readMemInfo()
	dns := []string{}
	if b, err := os.ReadFile("/etc/resolv.conf"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(strings.TrimSpace(line))
			if len(f) >= 2 && f[0] == "nameserver" {
				dns = append(dns, f[1])
				if len(dns) >= 5 {
					break
				}
			}
		}
	}
	return map[string]any{
		"hostname":     hostname,
		"osRelease":    osRelease,
		"kernel":       kernel,
		"arch":         runtime.GOARCH,
		"goVersion":    runtime.Version(),
		"timezone":     time.Now().Format("MST -0700"),
		"timezoneName": func() string { n, _ := time.Now().Zone(); return n }(),
		"uptimeSec":    uptimeSec,
		"memTotal":     mem.total,
		"memAvailable": mem.available,
		"swapTotal":    mem.swapTotal,
		"swapFree":     mem.swapFree,
		"dns":          dns,
		"ssh":          readSSHConfig(),
		"mounts":       readMounts(),
		"interfaces":   readInterfaces(),
	}, nil
}

type sysMemInfo struct {
	total, available, swapTotal, swapFree uint64
}

func readMemInfo() sysMemInfo {
	var m sysMemInfo
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return m
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(f[1], 10, 64)
		switch strings.TrimSuffix(f[0], ":") {
		case "MemTotal":
			m.total = v * 1024
		case "MemAvailable":
			m.available = v * 1024
		case "SwapTotal":
			m.swapTotal = v * 1024
		case "SwapFree":
			m.swapFree = v * 1024
		}
	}
	return m
}

func readSSHConfig() map[string]any {
	out := map[string]any{"available": false, "port": "22", "passwordAuthentication": "未配置", "permitRootLogin": "未配置", "configPath": "/etc/ssh/sshd_config"}
	b, err := os.ReadFile("/etc/ssh/sshd_config")
	if err != nil {
		return out
	}
	out["available"] = true
	port := "22"
	portSet := false
	password := ""
	rootLogin := ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		key := strings.ToLower(f[0])
		// First obtained value wins (sshd_config semantics).
		switch key {
		case "port":
			if !portSet {
				port = f[1]
				portSet = true
			}
		case "passwordauthentication":
			if password == "" {
				password = f[1]
			}
		case "permitrootlogin":
			if rootLogin == "" {
				rootLogin = f[1]
			}
		}
	}
	out["port"] = port
	if password != "" {
		out["passwordAuthentication"] = password
	}
	if rootLogin != "" {
		out["permitRootLogin"] = rootLogin
	}
	return out
}

func readMounts() []map[string]any {
	out := []map[string]any{}
	b, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return out
	}
	pseudo := map[string]bool{"proc": true, "sysfs": true, "tmpfs": true, "devpts": true, "cgroup": true, "cgroup2": true, "mqueue": true, "devtmpfs": true, "debugfs": true, "tracefs": true, "pstore": true, "securityfs": true, "configfs": true, "fusectl": true, "hugetlbfs": true, "autofs": true, "rpc_pipefs": true}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		if pseudo[f[2]] && f[1] != "/" {
			continue
		}
		out = append(out, map[string]any{"device": f[0], "mountpoint": strings.ReplaceAll(f[1], `\040`, " "), "fstype": f[2], "options": f[3]})
		if len(out) >= 50 {
			break
		}
	}
	return out
}

func readInterfaces() []map[string]any {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(ifaces))
	for _, iface := range ifaces {
		addrs, _ := iface.Addrs()
		list := make([]string, 0, len(addrs))
		for _, addr := range addrs {
			list = append(list, addr.String())
		}
		out = append(out, map[string]any{
			"name": iface.Name, "mtu": iface.MTU, "mac": iface.HardwareAddr.String(),
			"flags": iface.Flags.String(), "addrs": list, "up": iface.Flags&net.FlagUp != 0,
		})
	}
	return out
}
