package agent

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"qdpanel/internal/execx"
)

var kvmNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

type kvmVM struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	State     string `json:"state"`
	CPUs      int    `json:"cpus"`
	Memory    uint64 `json:"memory"`
	Autostart bool   `json:"autostart"`
}

type kvmSnapshot struct {
	Name string `json:"name"`
}

func kvmInstalled() bool { return execx.Available("virsh") }

func kvmCompatible() bool {
	if kvmInstalled() {
		return true
	}
	if _, err := os.Stat("/dev/kvm"); err == nil {
		return true
	}
	b, _ := os.ReadFile("/proc/cpuinfo")
	return strings.Contains(string(b), "vmx") || strings.Contains(string(b), "svm")
}

func (a *Agent) kvmList() map[string]any {
	res := map[string]any{"compatible": kvmCompatible(), "installed": kvmInstalled(), "items": []kvmVM{}, "reason": ""}
	if !kvmInstalled() {
		res["reason"] = "未检测到 virsh（KVM/libvirt 未安装）"
		return res
	}
	out, err := execx.Run(10*time.Second, "", "virsh", "list", "--all")
	if err != nil {
		res["reason"] = strings.TrimSpace(out) + " " + err.Error()
		return res
	}
	vms := make([]kvmVM, 0)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if fields[0] == "Id" || fields[0] == "---" || fields[0] == "" {
			continue
		}
		id := fields[0]
		if id == "-" {
			id = ""
		}
		name := fields[1]
		if !kvmNamePattern.MatchString(name) {
			continue
		}
		vm := kvmVM{ID: id, Name: name, State: strings.Join(fields[2:], " ")}
		a.kvmEnrich(&vm)
		vms = append(vms, vm)
	}
	res["items"] = vms
	return res
}

func (a *Agent) kvmEnrich(vm *kvmVM) {
	out, err := execx.Run(5*time.Second, "", "virsh", "dominfo", vm.Name)
	if err != nil {
		return
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "CPU(s):"):
			vm.CPUs, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "CPU(s):")))
		case strings.HasPrefix(line, "Max memory:"):
			f := strings.Fields(strings.TrimPrefix(line, "Max memory:"))
			if len(f) > 0 {
				if kb, err := strconv.ParseUint(f[0], 10, 64); err == nil {
					vm.Memory = kb * 1024
				}
			}
		case strings.HasPrefix(line, "Autostart:"):
			vm.Autostart = strings.Contains(strings.ToLower(line), "enable")
		}
	}
}

func kvmValidateName(name string) error {
	if !kvmNamePattern.MatchString(name) {
		return badRequest("invalid vm name")
	}
	return nil
}

func (a *Agent) kvmAction(name, action string) (map[string]any, error) {
	if err := kvmValidateName(name); err != nil {
		return nil, err
	}
	if !kvmInstalled() {
		return nil, badRequest("virsh is not available on this host")
	}
	var args []string
	switch action {
	case "start", "shutdown", "destroy", "reboot", "suspend", "resume":
		args = []string{action, name}
	case "autostart-enable":
		args = []string{"autostart", name, "--enable"}
	case "autostart-disable":
		args = []string{"autostart", name, "--disable"}
	case "delete":
		args = []string{"undefine", name}
	case "delete-storage":
		args = []string{"undefine", name, "--remove-all-storage"}
	default:
		return nil, badRequest("unsupported kvm action")
	}
	out, err := execx.Run(60*time.Second, "", "virsh", args...)
	if err != nil {
		return nil, badRequest("virsh failed: %s", strings.TrimSpace(out+" "+err.Error()))
	}
	return map[string]any{"name": name, "action": action}, nil
}

func (a *Agent) kvmSnapshots(name string) (map[string]any, error) {
	if err := kvmValidateName(name); err != nil {
		return nil, err
	}
	if !kvmInstalled() {
		return nil, badRequest("virsh is not available on this host")
	}
	out, err := execx.Run(10*time.Second, "", "virsh", "snapshot-list", name, "--name")
	if err != nil {
		return nil, badRequest("snapshot list failed: %s", strings.TrimSpace(out+" "+err.Error()))
	}
	items := make([]kvmSnapshot, 0)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "Name" {
			continue
		}
		items = append(items, kvmSnapshot{Name: line})
	}
	return map[string]any{"name": name, "items": items}, nil
}

func (a *Agent) kvmSnapshotAction(vmName, snapName, action, desc string) (map[string]any, error) {
	if err := kvmValidateName(vmName); err != nil {
		return nil, err
	}
	if snapName != "" {
		if err := kvmValidateName(snapName); err != nil {
			return nil, badRequest("invalid snapshot name")
		}
	}
	if !kvmInstalled() {
		return nil, badRequest("virsh is not available on this host")
	}
	var args []string
	switch action {
	case "create":
		if snapName == "" {
			return nil, badRequest("snapshot name is required")
		}
		args = []string{"snapshot-create-as", vmName, snapName}
		if strings.TrimSpace(desc) != "" {
			if len(desc) > 200 || strings.ContainsAny(desc, "\r\n\x00") {
				return nil, badRequest("invalid snapshot description")
			}
			args = append(args, "--description", strings.TrimSpace(desc))
		}
	case "revert":
		if snapName == "" {
			return nil, badRequest("snapshot name is required")
		}
		args = []string{"snapshot-revert", vmName, snapName}
	case "delete":
		if snapName == "" {
			return nil, badRequest("snapshot name is required")
		}
		args = []string{"snapshot-delete", vmName, snapName}
	default:
		return nil, badRequest("unsupported snapshot action")
	}
	out, err := execx.Run(120*time.Second, "", "virsh", args...)
	if err != nil {
		return nil, badRequest("virsh snapshot failed: %s", strings.TrimSpace(out+" "+err.Error()))
	}
	return map[string]any{"name": vmName, "snapshot": snapName, "action": action}, nil
}
