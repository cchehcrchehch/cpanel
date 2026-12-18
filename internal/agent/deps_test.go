package agent

import "testing"

func TestDependencyPlan(t *testing.T) {
	cases := []struct {
		id, family, action string
		wantPkg            string
	}{
		{"docker", "debian", "install_docker", ""},
		{"nginx", "debian", "pkg_install", "nginx"},
		{"kvm", "debian", "pkg_install", "libvirt-daemon-system"},
		{"kvm", "rpm", "pkg_install", "libvirt"},
		{"lxc", "debian", "pkg_install", "lxc-templates"},
		{"db-mysql", "debian", "pkg_install", "default-mysql-client"},
		{"db-mysql", "rpm", "pkg_install", "mysql"},
		{"db-postgres", "generic", "pkg_install", "postgresql-client"},
		{"db-redis", "debian", "pkg_install", "redis-tools"},
	}
	for _, tc := range cases {
		p, err := dependencyPlan(tc.id, tc.family)
		if err != nil {
			t.Fatalf("%s/%s: %v", tc.id, tc.family, err)
		}
		if p.Action != tc.action {
			t.Fatalf("%s/%s action=%q want %q", tc.id, tc.family, p.Action, tc.action)
		}
		if tc.wantPkg != "" {
			found := false
			for _, pkg := range p.Packages {
				if pkg == tc.wantPkg {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s/%s packages=%v missing %s", tc.id, tc.family, p.Packages, tc.wantPkg)
			}
		}
	}
	if _, err := dependencyPlan("unknown", "debian"); err == nil {
		t.Fatal("unknown dependency should error")
	}
}
