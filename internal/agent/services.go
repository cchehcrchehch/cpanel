package agent

import (
	"regexp"
	"strings"
	"time"

	"qdpanel/internal/execx"
)

var serviceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,127}$`)

type ServiceInfo struct {
	Name        string `json:"name"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
}

func (a *Agent) listServices() (map[string]any, error) {
	if !execx.Available("systemctl") {
		return map[string]any{"items": []ServiceInfo{}, "available": false}, nil
	}
	out, err := execx.Run(15*time.Second, "", "systemctl", "list-units", "--type=service", "--all", "--no-pager", "--plain", "--no-legend")
	if err != nil {
		return nil, err
	}
	items := make([]ServiceInfo, 0, 64)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		desc := ""
		if len(fields) > 4 {
			desc = strings.Join(fields[4:], " ")
		}
		items = append(items, ServiceInfo{Name: fields[0], Load: fields[1], Active: fields[2], Sub: fields[3], Description: desc})
		if len(items) >= 300 {
			break
		}
	}
	return map[string]any{"items": items, "available": true}, nil
}

func (a *Agent) serviceAction(name, action string) (map[string]any, error) {
	if !serviceNamePattern.MatchString(name) {
		return nil, badRequest("invalid service name")
	}
	allowed := map[string]bool{
		"start": true, "stop": true, "restart": true, "reload": true,
		"enable": true, "disable": true, "status": true,
	}
	action = strings.ToLower(strings.TrimSpace(action))
	if !allowed[action] {
		return nil, badRequest("unsupported action %q", action)
	}
	if !execx.Available("systemctl") {
		return nil, badRequest("systemctl is not available on this host")
	}
	out, err := execx.Run(30*time.Second, "", "systemctl", action, name)
	if err != nil {
		return map[string]any{"output": out}, err
	}
	return map[string]any{"name": name, "action": action, "output": out}, nil
}
