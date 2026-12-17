package agent

import (
	"bufio"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"qdpanel/internal/execx"
)

type PortInfo struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Address  string `json:"address"`
}

func detectFirewallBackend() string {
	for _, name := range []string{"nft", "iptables", "ufw", "firewall-cmd"} {
		if execx.Available(name) {
			switch name {
			case "nft":
				return "nftables"
			case "iptables":
				return "iptables"
			case "ufw":
				return "ufw"
			case "firewall-cmd":
				return "firewalld"
			}
		}
	}
	return ""
}

func (a *Agent) listListeningPorts() (map[string]any, error) {
	seen := map[string]PortInfo{}
	files := []struct{ path, proto string }{
		{"/proc/net/tcp", "tcp"},
		{"/proc/net/tcp6", "tcp"},
		{"/proc/net/udp", "udp"},
		{"/proc/net/udp6", "udp"},
	}
	for _, f := range files {
		file, err := os.Open(f.path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(file)
		first := true
		for sc.Scan() {
			if first {
				first = false
				continue
			}
			fields := strings.Fields(sc.Text())
			if len(fields) < 4 {
				continue
			}
			local := fields[1]
			state := fields[3]
			if f.proto == "tcp" && state != "0A" {
				continue
			}
			if f.proto == "udp" && state != "07" {
				continue
			}
			idx := strings.LastIndexByte(local, ':')
			if idx < 0 {
				continue
			}
			port, err := strconv.ParseInt(local[idx+1:], 16, 32)
			if err != nil || port <= 0 {
				continue
			}
			key := f.proto + "/" + strconv.Itoa(int(port))
			if _, ok := seen[key]; !ok {
				seen[key] = PortInfo{Port: int(port), Protocol: f.proto, Address: local[:idx]}
			}
		}
		file.Close()
	}
	items := make([]PortInfo, 0, len(seen))
	for _, p := range seen {
		items = append(items, p)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Port != items[j].Port {
			return items[i].Port < items[j].Port
		}
		return items[i].Protocol < items[j].Protocol
	})
	return map[string]any{"items": items, "backend": detectFirewallBackend()}, nil
}

func (a *Agent) applyFirewallRule(port int, protocol, action string) (map[string]any, error) {
	if port < 1 || port > 65535 {
		return nil, badRequest("port must be between 1 and 65535")
	}
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	if protocol == "" {
		protocol = "tcp"
	}
	if protocol != "tcp" && protocol != "udp" {
		return nil, badRequest("protocol must be tcp or udp")
	}
	var target string
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "allow":
		target = "ACCEPT"
	case "deny", "drop":
		target = "DROP"
	default:
		return nil, badRequest("action must be allow or deny")
	}
	if execx.Available("iptables") {
		out, err := execx.Run(15*time.Second, "", "iptables", "-I", "INPUT", "-p", protocol, "--dport", strconv.Itoa(port), "-j", target)
		if err != nil {
			return nil, err
		}
		return map[string]any{"backend": "iptables", "output": out}, nil
	}
	if execx.Available("nft") {
		nftTarget := "accept"
		if target == "DROP" {
			nftTarget = "drop"
		}
		out, err := execx.Run(15*time.Second, "", "nft", "add", "rule", "inet", "cpanel", "input", protocol, "dport", strconv.Itoa(port), nftTarget)
		if err != nil {
			return nil, err
		}
		return map[string]any{"backend": "nftables", "output": out}, nil
	}
	return nil, badRequest("no supported firewall backend (iptables/nft) found on this host")
}
