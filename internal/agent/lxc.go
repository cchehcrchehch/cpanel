package agent

import (
	"os"
	"regexp"
	"strings"
	"time"

	"qdpanel/internal/execx"
)

var lxcTemplatePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

type lxcContainer struct {
	Name  string `json:"name"`
	State string `json:"state"`
	IP    string `json:"ip,omitempty"`
}

func lxcInstalled() bool {
	return execx.Available("lxc-ls") || execx.Available("lxc-start")
}

func lxcCompatible() bool {
	if lxcInstalled() {
		return true
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return false
	}
	b, _ := os.ReadFile("/proc/1/cgroup")
	s := string(b)
	if strings.Contains(s, "docker") || strings.Contains(s, "lxc") || strings.Contains(s, "kubepods") || strings.Contains(s, "containerd") {
		return false
	}
	return true
}

func (a *Agent) lxcList() map[string]any {
	res := map[string]any{"compatible": lxcCompatible(), "installed": lxcInstalled(), "items": []lxcContainer{}, "reason": ""}
	if !lxcInstalled() {
		res["reason"] = "未检测到 lxc-ls / lxc-start（LXC 未安装）"
		return res
	}
	out, err := execx.Run(10*time.Second, "", "lxc-ls", "-1")
	if err != nil {
		res["reason"] = strings.TrimSpace(out + " " + err.Error())
		return res
	}
	items := make([]lxcContainer, 0)
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		if name == "" || !kvmNamePattern.MatchString(name) {
			continue
		}
		item := lxcContainer{Name: name, State: "stopped"}
		if info, err := execx.Run(5*time.Second, "", "lxc-info", "-n", name, "-s"); err == nil {
			up := strings.ToUpper(info)
			switch {
			case strings.Contains(up, "RUNNING"):
				item.State = "running"
			case strings.Contains(up, "FROZEN"):
				item.State = "frozen"
			case strings.Contains(up, "STOPPED"):
				item.State = "stopped"
			}
		}
		if ip, err := execx.Run(5*time.Second, "", "lxc-info", "-n", name, "-iH"); err == nil {
			item.IP = strings.TrimSpace(strings.Split(strings.TrimSpace(ip), "\n")[0])
		}
		items = append(items, item)
	}
	res["items"] = items
	return res
}

func (a *Agent) lxcAction(name, action string) (map[string]any, error) {
	if !kvmNamePattern.MatchString(name) {
		return nil, badRequest("invalid container name")
	}
	if !lxcInstalled() {
		return nil, badRequest("LXC is not available on this host")
	}
	var args []string
	var bin string
	switch action {
	case "start":
		bin, args = "lxc-start", []string{"-n", name, "-d"}
	case "stop":
		bin, args = "lxc-stop", []string{"-n", name}
	case "freeze":
		bin, args = "lxc-freeze", []string{"-n", name}
	case "unfreeze":
		bin, args = "lxc-unfreeze", []string{"-n", name}
	case "destroy":
		bin, args = "lxc-destroy", []string{"-n", name}
	case "restart":
		if out, err := execx.Run(60*time.Second, "", "lxc-stop", "-n", name); err != nil {
			return nil, badRequest("lxc-stop failed: %s", strings.TrimSpace(out+" "+err.Error()))
		}
		bin, args = "lxc-start", []string{"-n", name, "-d"}
	default:
		return nil, badRequest("unsupported lxc action")
	}
	if !execx.Available(bin) {
		return nil, badRequest("%s is not available", bin)
	}
	out, err := execx.Run(90*time.Second, "", bin, args...)
	if err != nil {
		return nil, badRequest("%s failed: %s", bin, strings.TrimSpace(out+" "+err.Error()))
	}
	return map[string]any{"name": name, "action": action}, nil
}

func (a *Agent) lxcCreate(name, template string) (map[string]any, error) {
	name = strings.TrimSpace(name)
	template = strings.TrimSpace(template)
	if !kvmNamePattern.MatchString(name) {
		return nil, badRequest("invalid container name")
	}
	if template == "" {
		template = "ubuntu"
	}
	if !lxcTemplatePattern.MatchString(template) {
		return nil, badRequest("invalid lxc template name")
	}
	if !execx.Available("lxc-create") {
		return nil, badRequest("lxc-create is not available on this host")
	}
	out, err := execx.Run(600*time.Second, "", "lxc-create", "-n", name, "-t", template)
	if err != nil {
		return nil, badRequest("lxc-create failed: %s", strings.TrimSpace(out+" "+err.Error()))
	}
	return map[string]any{"name": name, "template": template, "output": strings.TrimSpace(out)}, nil
}
