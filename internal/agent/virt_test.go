package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVirtOverviewAndCreate(t *testing.T) {
	ag, _ := setupFakeVirt(t)
	bin := filepath.Dir(os.Getenv("FAKE_VIRT_LOG"))
	// qemu-img for VM disk creation and a virsh variant that reports new-vm as absent.
	if err := os.WriteFile(filepath.Join(bin, "qemu-img"), []byte("#!/bin/sh\n: > \"$4\"\necho ok\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "virsh"), []byte(`#!/bin/sh
printf 'virsh %s\n' "$*" >> "$FAKE_VIRT_LOG"
case "$1" in
  list) echo " Id Name State"; echo " 1 vm1 running"; echo " - vm2 shut off" ;;
  dominfo) if [ "$2" = "new-vm" ]; then echo "error: failed to get domain" >&2; exit 1; fi; echo "CPU(s): 2"; echo "Max memory: 1048576 KiB" ;;
  dumpxml) echo "<domain><name>$2</name></domain>" ;;
  *) echo ok ;;
esac
`), 0755); err != nil {
		t.Fatal(err)
	}
	// Fake LXC availability for overview.
	if err := os.WriteFile(filepath.Join(bin, "lxc-ls"), []byte("#!/bin/sh\necho c1\necho c2\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "lxc-info"), []byte("#!/bin/sh\ncase \"$*\" in *\"-n c1 -s\"*) echo 'State: RUNNING';; *\"-n c2 -s\"*) echo 'State: FROZEN';; *) echo '';; esac\n"), 0755); err != nil {
		t.Fatal(err)
	}
	ov := ag.virtOverview()
	k, _ := ov["kvm"].(map[string]any)
	l, _ := ov["lxc"].(map[string]any)
	if k["total"] != 2 || k["running"] != 1 || k["vcpus"] != 4 || l["total"] != 2 || l["running"] != 1 || l["frozen"] != 1 {
		t.Fatalf("overview = %+v / %+v", k, l)
	}
	isoDir := filepath.Join(ag.cfg.DataDir, "kvm", "isos")
	_ = os.MkdirAll(isoDir, 0755)
	_ = os.WriteFile(filepath.Join(isoDir, "ubuntu.iso"), []byte("iso"), 0644)
	isos := ag.kvmIsos()
	items, _ := isos["items"].([]map[string]any)
	if len(items) != 1 || items[0]["name"] != "ubuntu.iso" {
		t.Fatalf("isos = %+v", items)
	}
	if _, err := ag.kvmCreate(kvmCreateReq{Name: "bad name", VCPUs: 1}); err == nil {
		t.Fatal("invalid vm name must fail")
	}
	if _, err := ag.kvmCreate(kvmCreateReq{Name: "new-vm", VCPUs: 999}); err == nil {
		t.Fatal("invalid vcpu must fail")
	}
	res, err := ag.kvmCreate(kvmCreateReq{Name: "new-vm", VCPUs: 2, MemoryMB: 1024, DiskGB: 5, ISO: filepath.Join(isoDir, "ubuntu.iso")})
	if err != nil {
		t.Fatalf("create vm: %v", err)
	}
	xmlPath := res["xml"].(string)
	xmlData, err := os.ReadFile(xmlPath)
	if err != nil || !strings.Contains(string(xmlData), "<name>new-vm</name>") || !strings.Contains(string(xmlData), "ubuntu.iso") {
		t.Fatalf("xml = %s err=%v", xmlData, err)
	}
	cfgRes, err := ag.kvmConfig("new-vm")
	if err != nil || !strings.Contains(cfgRes["xml"].(string), "new-vm") {
		t.Fatalf("config = %+v err=%v", cfgRes, err)
	}
}
