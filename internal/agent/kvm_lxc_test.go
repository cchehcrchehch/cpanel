package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qdpanel/internal/config"
)

func setupFakeVirt(t *testing.T) (*Agent, string) {
	t.Helper()
	bin := t.TempDir()
	logPath := filepath.Join(bin, "virt.log")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write("virsh", `#!/bin/sh
printf 'virsh %s\n' "$*" >> "$FAKE_VIRT_LOG"
case "$1" in
  list)
    echo " Id   Name   State"
    echo "------------------"
    echo " 1    vm1    running"
    echo " -    vm2    shut off"
    ;;
  dominfo)
    echo "Name:           $2"
    echo "CPU(s):         2"
    echo "Max memory:     1048576 KiB"
    echo "Autostart:      enable"
    ;;
  snapshot-list)
    echo "snap1"
    echo "snap2"
    ;;
  *) echo "ok" ;;
esac
`)
	write("lxc-ls", `#!/bin/sh
printf 'lxc-ls %s\n' "$*" >> "$FAKE_VIRT_LOG"
echo "c1"
echo "c2"
`)
	write("lxc-info", `#!/bin/sh
printf 'lxc-info %s\n' "$*" >> "$FAKE_VIRT_LOG"
case "$*" in
  *"-n c1 -s"*) echo "State: RUNNING" ;;
  *"-n c2 -s"*) echo "State: STOPPED" ;;
  *"-n c1 -iH"*) echo "10.0.3.5" ;;
  *) echo "" ;;
esac
`)
	for _, name := range []string{"lxc-start", "lxc-stop", "lxc-freeze", "lxc-unfreeze", "lxc-destroy", "lxc-create"} {
		write(name, "#!/bin/sh\nprintf '"+name+" %s\\n' \"$*\" >> \"$FAKE_VIRT_LOG\"\necho ok\n")
	}
	t.Setenv("FAKE_VIRT_LOG", logPath)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return &Agent{cfg: &config.Config{DataDir: t.TempDir()}}, logPath
}

func TestKVMManagement(t *testing.T) {
	ag, logPath := setupFakeVirt(t)
	list := ag.kvmList()
	if list["installed"] != true || list["compatible"] != true {
		t.Fatalf("kvm capability = %+v", list)
	}
	vms, _ := list["items"].([]kvmVM)
	if len(vms) != 2 {
		t.Fatalf("vms = %+v", vms)
	}
	if vms[0].Name != "vm1" || vms[0].State != "running" || vms[0].CPUs != 2 || vms[0].Memory != 1073741824 || !vms[0].Autostart {
		t.Fatalf("vm1 = %+v", vms[0])
	}
	if vms[1].Name != "vm2" || vms[1].State != "shut off" || vms[1].ID != "" {
		t.Fatalf("vm2 = %+v", vms[1])
	}
	for _, action := range []string{"start", "shutdown", "destroy", "reboot", "suspend", "resume", "autostart-enable", "autostart-disable", "delete", "delete-storage"} {
		if _, err := ag.kvmAction("vm1", action); err != nil {
			t.Fatalf("action %s: %v", action, err)
		}
	}
	if _, err := ag.kvmAction("bad name", "start"); err == nil {
		t.Fatal("invalid name must fail")
	}
	if _, err := ag.kvmAction("vm1", "exec"); err == nil {
		t.Fatal("invalid action must fail")
	}
	snaps, err := ag.kvmSnapshots("vm1")
	if err != nil {
		t.Fatal(err)
	}
	items, _ := snaps["items"].([]kvmSnapshot)
	if len(items) != 2 || items[0].Name != "snap1" {
		t.Fatalf("snapshots = %+v", items)
	}
	if _, err := ag.kvmSnapshotAction("vm1", "s1", "create", "test"); err != nil {
		t.Fatalf("create snapshot: %v", err)
	}
	if _, err := ag.kvmSnapshotAction("vm1", "s1", "revert", ""); err != nil {
		t.Fatalf("revert snapshot: %v", err)
	}
	if _, err := ag.kvmSnapshotAction("vm1", "s1", "delete", ""); err != nil {
		t.Fatalf("delete snapshot: %v", err)
	}
	if _, err := ag.kvmSnapshotAction("vm1", "", "create", ""); err == nil {
		t.Fatal("empty snapshot name must fail")
	}
	if _, err := ag.kvmSnapshotAction("vm1", "bad snap", "create", ""); err == nil {
		t.Fatal("invalid snapshot name must fail")
	}
	logData, _ := os.ReadFile(logPath)
	log := string(logData)
	for _, want := range []string{"virsh start vm1", "virsh autostart vm1 --disable", "virsh undefine vm1 --remove-all-storage", "virsh snapshot-create-as vm1 s1 --description test", "virsh snapshot-revert vm1 s1", "virsh snapshot-delete vm1 s1"} {
		if !strings.Contains(log, want) {
			t.Fatalf("log missing %q:\n%s", want, log)
		}
	}
}

func TestLXCManagement(t *testing.T) {
	ag, logPath := setupFakeVirt(t)
	list := ag.lxcList()
	if list["installed"] != true {
		t.Fatalf("lxc capability = %+v", list)
	}
	items, _ := list["items"].([]lxcContainer)
	if len(items) != 2 || items[0].Name != "c1" || items[0].State != "running" || items[0].IP != "10.0.3.5" || items[1].State != "stopped" {
		t.Fatalf("lxc items = %+v", items)
	}
	for _, action := range []string{"start", "stop", "freeze", "unfreeze", "destroy", "restart"} {
		if _, err := ag.lxcAction("c1", action); err != nil {
			t.Fatalf("lxc action %s: %v", action, err)
		}
	}
	if _, err := ag.lxcAction("bad name", "start"); err == nil {
		t.Fatal("invalid lxc name must fail")
	}
	if _, err := ag.lxcAction("c1", "hack"); err == nil {
		t.Fatal("invalid lxc action must fail")
	}
	if _, err := ag.lxcCreate("c3", "ubuntu"); err != nil {
		t.Fatalf("lxc create: %v", err)
	}
	if _, err := ag.lxcCreate("c3", "bad template"); err == nil {
		t.Fatal("invalid template must fail")
	}
	logData, _ := os.ReadFile(logPath)
	log := string(logData)
	for _, want := range []string{"lxc-start -n c1 -d", "lxc-stop -n c1", "lxc-freeze -n c1", "lxc-unfreeze -n c1", "lxc-destroy -n c1", "lxc-create -n c3 -t ubuntu"} {
		if !strings.Contains(log, want) {
			t.Fatalf("log missing %q:\n%s", want, log)
		}
	}
}
