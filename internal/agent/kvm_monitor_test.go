package agent

import "testing"

func TestParseDomStats(t *testing.T) {
	out := `state.state=1
state.reason=1
cpu.time=123456789000
cpu.user=90000000000
cpu.system=30000000000
vcpu.maximum=2
vcpu.current=2
vcpu.0.state=1
vcpu.0.time=60000000000
vcpu.1.state=1
vcpu.1.time=63456789000
balloon.current=524288
balloon.maximum=1048576
balloon.available=524288
block.0.name=vda
block.0.path=/var/lib/libvirt/images/web.qcow2
block.0.capacity=21474836480
block.0.allocation=1073741824
block.0.physical=1073741824
block.0.rd.bytes=100000
block.0.wr.bytes=200000
net.0.name=vnet0
net.0.rx.bytes=5000
net.0.tx.bytes=7000
net.0.rx.pkts=10
net.0.tx.pkts=12
`
	res := parseDomStats(out)
	if res["state"] != "running" {
		t.Fatalf("state=%v", res["state"])
	}
	if res["vcpus"] != 2 {
		t.Fatalf("vcpus=%v", res["vcpus"])
	}
	if res["memoryCurrent"] != uint64(524288*1024) || res["memoryMaximum"] != uint64(1048576*1024) {
		t.Fatalf("memory=%v/%v", res["memoryCurrent"], res["memoryMaximum"])
	}
	disks := res["disks"].([]vmDiskStat)
	if len(disks) != 1 || disks[0].Name != "vda" || disks[0].ReadBytes != 100000 || disks[0].WriteBytes != 200000 {
		t.Fatalf("disks=%+v", disks)
	}
	nets := res["nets"].([]vmNetStat)
	if len(nets) != 1 || nets[0].Name != "vnet0" || nets[0].RxBytes != 5000 {
		t.Fatalf("nets=%+v", nets)
	}
	vs := res["vcpuStats"].([]vmVCPUStat)
	if len(vs) != 2 || vs[1].Index != 1 || vs[1].Time != 63456789000 {
		t.Fatalf("vcpuStats=%+v", vs)
	}
}
