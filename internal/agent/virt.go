package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"qdpanel/internal/execx"
)

var virtNetworkPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

func (a *Agent) virtOverview() map[string]any {
	kvm := a.kvmList()
	lxc := a.lxcList()
	kvmItems, _ := kvm["items"].([]kvmVM)
	lxcItems, _ := lxc["items"].([]lxcContainer)
	kvmRunning, vcpus := 0, 0
	var memory uint64
	for _, vm := range kvmItems {
		if strings.Contains(strings.ToLower(vm.State), "running") {
			kvmRunning++
		}
		vcpus += vm.CPUs
		memory += vm.Memory
	}
	lxcRunning, lxcFrozen := 0, 0
	for _, c := range lxcItems {
		switch c.State {
		case "running":
			lxcRunning++
		case "frozen":
			lxcFrozen++
		}
	}
	return map[string]any{
		"kvm": map[string]any{"total": len(kvmItems), "running": kvmRunning, "stopped": len(kvmItems) - kvmRunning,
			"vcpus": vcpus, "memory": memory, "installed": kvm["installed"], "compatible": kvm["compatible"], "reason": kvm["reason"]},
		"lxc": map[string]any{"total": len(lxcItems), "running": lxcRunning, "frozen": lxcFrozen,
			"stopped": len(lxcItems) - lxcRunning - lxcFrozen, "installed": lxc["installed"], "compatible": lxc["compatible"], "reason": lxc["reason"]},
		"checkedAt": time.Now().Unix(),
	}
}

func (a *Agent) kvmConfig(name string) (map[string]any, error) {
	if err := kvmValidateName(name); err != nil {
		return nil, err
	}
	if !kvmInstalled() {
		return nil, badRequest("virsh is not available on this host")
	}
	out, err := execx.Run(15*time.Second, "", "virsh", "dumpxml", name)
	if err != nil {
		return nil, badRequest("dumpxml failed: %s", strings.TrimSpace(out+" "+err.Error()))
	}
	return map[string]any{"name": name, "xml": out}, nil
}

func (a *Agent) kvmIsos() map[string]any {
	dirs := []string{"/var/lib/libvirt/images", "/var/lib/vz/template/iso", "/var/lib/vz/template/iso"}
	dirs = dirs[:2]
	if a.cfg != nil {
		dirs = append(dirs, filepath.Join(a.cfg.DataDir, "kvm", "isos"))
	}
	items := []map[string]any{}
	seen := map[string]bool{}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".iso") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			if seen[p] {
				continue
			}
			seen[p] = true
			info, err := e.Info()
			if err != nil {
				continue
			}
			items = append(items, map[string]any{"name": e.Name(), "path": p, "size": info.Size()})
			if len(items) >= 200 {
				break
			}
		}
	}
	return map[string]any{"items": items}
}

type kvmCreateReq struct {
	Name     string `json:"name"`
	VCPUs    int    `json:"vcpus"`
	MemoryMB int    `json:"memoryMB"`
	DiskGB   int    `json:"diskGB"`
	ISO      string `json:"iso"`
	DiskPath string `json:"diskPath"`
	Network  string `json:"network"`
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")
	return r.Replace(s)
}

func (a *Agent) kvmCreate(req kvmCreateReq) (map[string]any, error) {
	req.Name = strings.TrimSpace(req.Name)
	if err := kvmValidateName(req.Name); err != nil {
		return nil, err
	}
	if req.VCPUs == 0 {
		req.VCPUs = 1
	}
	if req.MemoryMB == 0 {
		req.MemoryMB = 1024
	}
	if req.DiskGB == 0 {
		req.DiskGB = 10
	}
	if req.VCPUs < 1 || req.VCPUs > 64 {
		return nil, badRequest("vCPU 数量需在 1-64 之间")
	}
	if req.MemoryMB < 64 || req.MemoryMB > 1048576 {
		return nil, badRequest("内存大小需在 64-1048576 MB 之间")
	}
	if req.DiskGB < 1 || req.DiskGB > 2048 {
		return nil, badRequest("磁盘大小需在 1-2048 GB 之间")
	}
	if !kvmInstalled() {
		return nil, badRequest("virsh is not available on this host")
	}
	if !execx.Available("qemu-img") {
		return nil, badRequest("qemu-img is not available on this host")
	}
	baseDir := filepath.Join(a.cfg.DataDir, "kvm")
	allowedDisk := []string{filepath.Join(baseDir, "disks"), "/var/lib/libvirt/images"}
	diskPath := strings.TrimSpace(req.DiskPath)
	if diskPath == "" {
		diskPath = filepath.Join(baseDir, "disks", req.Name+".qcow2")
	}
	absDisk, err := filepath.Abs(diskPath)
	if err != nil {
		return nil, badRequest("磁盘路径无效")
	}
	okDisk := false
	for _, d := range allowedDisk {
		if abs, err := filepath.Abs(d); err == nil && strings.HasPrefix(absDisk, abs+string(filepath.Separator)) {
			okDisk = true
			break
		}
	}
	if !okDisk {
		return nil, badRequest("磁盘必须位于 %s 或 /var/lib/libvirt/images 下", filepath.Join(baseDir, "disks"))
	}
	if _, err := os.Lstat(absDisk); err == nil {
		return nil, badRequest("磁盘文件已存在: %s", absDisk)
	}
	iso := strings.TrimSpace(req.ISO)
	if iso != "" {
		if !filepath.IsAbs(iso) || !strings.EqualFold(filepath.Ext(iso), ".iso") || strings.ContainsAny(iso, "\"'<>&\r\n\x00") {
			return nil, badRequest("ISO 路径无效")
		}
		if info, err := os.Stat(iso); err != nil || !info.Mode().IsRegular() {
			return nil, badRequest("ISO 文件不存在: %s", iso)
		}
	}
	network := strings.TrimSpace(req.Network)
	if network == "" {
		network = "default"
	}
	if !virtNetworkPattern.MatchString(network) {
		return nil, badRequest("网络名称无效")
	}
	if _, err := execx.Run(10*time.Second, "", "virsh", "dominfo", req.Name); err == nil {
		return nil, badRequest("虚拟机 %s 已存在", req.Name)
	}
	if err := os.MkdirAll(filepath.Dir(absDisk), 0750); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(baseDir, 0750); err != nil {
		return nil, err
	}
	diskSize := fmt.Sprintf("%dG", req.DiskGB)
	out, err := execx.Run(120*time.Second, "", "qemu-img", "create", "-f", "qcow2", absDisk, diskSize)
	if err != nil {
		return nil, badRequest("创建磁盘失败: %s", strings.TrimSpace(out+" "+err.Error()))
	}
	rollback := func() {
		_ = os.Remove(absDisk)
	}
	diskType := "qcow2"
	emulator := ""
	for _, cand := range []string{"/usr/bin/qemu-system-x86_64", "/usr/bin/qemu-system-aarch64", "/usr/libexec/qemu-kvm"} {
		if _, err := os.Stat(cand); err == nil {
			emulator = cand
			break
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<domain type='kvm'>\n  <name>%s</name>\n", xmlEscape(req.Name))
	fmt.Fprintf(&b, "  <memory unit='MiB'>%d</memory>\n  <vcpu>%d</vcpu>\n", req.MemoryMB, req.VCPUs)
	b.WriteString("  <os>\n    <type arch='x86_64'>hvm</type>\n    <boot dev='hd'/>\n")
	if iso != "" {
		b.WriteString("    <boot dev='cdrom'/>\n")
	}
	b.WriteString("  </os>\n  <features><acpi/><apic/></features>\n  <devices>\n")
	if emulator != "" {
		fmt.Fprintf(&b, "    <emulator>%s</emulator>\n", xmlEscape(emulator))
	}
	fmt.Fprintf(&b, "    <disk type='file' device='disk'>\n      <driver name='qemu' type='%s'/>\n      <source file='%s'/>\n      <target dev='vda' bus='virtio'/>\n    </disk>\n", diskType, xmlEscape(absDisk))
	if iso != "" {
		fmt.Fprintf(&b, "    <disk type='file' device='cdrom'>\n      <driver name='qemu' type='raw'/>\n      <source file='%s'/>\n      <target dev='hdc' bus='ide'/>\n      <readonly/>\n    </disk>\n", xmlEscape(iso))
	}
	fmt.Fprintf(&b, "    <interface type='network'>\n      <source network='%s'/>\n      <model type='virtio'/>\n    </interface>\n", xmlEscape(network))
	b.WriteString("    <graphics type='vnc' port='-1' autoport='yes' listen='127.0.0.1'/>\n    <video><model type='virtio'/></video>\n  </devices>\n</domain>\n")
	xmlPath := filepath.Join(baseDir, req.Name+".xml")
	if err := os.WriteFile(xmlPath, []byte(b.String()), 0600); err != nil {
		rollback()
		return nil, err
	}
	out, err = execx.Run(120*time.Second, "", "virsh", "define", xmlPath)
	if err != nil {
		_ = os.Remove(xmlPath)
		rollback()
		return nil, badRequest("virsh define 失败: %s", strings.TrimSpace(out+" "+err.Error()))
	}
	return map[string]any{"name": req.Name, "disk": absDisk, "diskSize": diskSize, "xml": xmlPath, "vcpus": req.VCPUs, "memoryMB": req.MemoryMB, "output": strings.TrimSpace(out)}, nil
}
