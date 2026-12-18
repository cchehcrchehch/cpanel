package agent

import (
	"os"
	"strings"
	"time"

	"cpanel/internal/execx"
)

type depPlan struct {
	ID       string
	Label    string
	Action   string
	Packages []string
	Service  string
}

func detectPkgFamily() string {
	b, _ := os.ReadFile("/etc/os-release")
	s := strings.ToLower(string(b))
	if strings.Contains(s, "debian") || strings.Contains(s, "ubuntu") {
		return "debian"
	}
	if strings.Contains(s, "rhel") || strings.Contains(s, "centos") || strings.Contains(s, "fedora") || strings.Contains(s, "rocky") || strings.Contains(s, "almalinux") || strings.Contains(s, "anolis") || strings.Contains(s, "openEuler") {
		return "rpm"
	}
	if strings.Contains(s, "alpine") {
		return "alpine"
	}
	return "generic"
}

func dependencyPlan(id, family string) (depPlan, error) {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "docker":
		return depPlan{ID: "docker", Label: "Docker", Action: "install_docker"}, nil
	case "nginx":
		return depPlan{ID: "nginx", Label: "Nginx", Action: "pkg_install", Packages: []string{"nginx"}, Service: "nginx"}, nil
	case "kvm":
		if family == "rpm" {
			return depPlan{ID: "kvm", Label: "KVM / libvirt", Action: "pkg_install", Packages: []string{"qemu-kvm", "libvirt", "libvirt-client", "virt-install", "qemu-img"}, Service: "libvirtd"}, nil
		}
		if family == "alpine" {
			return depPlan{ID: "kvm", Label: "KVM / libvirt", Action: "pkg_install", Packages: []string{"qemu", "libvirt", "virt-install", "qemu-img"}, Service: "libvirtd"}, nil
		}
		return depPlan{ID: "kvm", Label: "KVM / libvirt", Action: "pkg_install", Packages: []string{"qemu-kvm", "libvirt-daemon-system", "libvirt-clients", "virtinst", "qemu-utils"}, Service: "libvirtd"}, nil
	case "lxc":
		if family == "rpm" {
			return depPlan{ID: "lxc", Label: "LXC", Action: "pkg_install", Packages: []string{"lxc", "lxc-templates", "lxc-libs"}}, nil
		}
		if family == "alpine" {
			return depPlan{ID: "lxc", Label: "LXC", Action: "pkg_install", Packages: []string{"lxc", "lxc-templates"}}, nil
		}
		return depPlan{ID: "lxc", Label: "LXC", Action: "pkg_install", Packages: []string{"lxc", "lxc-templates"}}, nil
	case "db-mysql":
		if family == "rpm" {
			return depPlan{ID: "db-mysql", Label: "MySQL 客户端", Action: "pkg_install", Packages: []string{"mysql"}}, nil
		}
		if family == "alpine" {
			return depPlan{ID: "db-mysql", Label: "MySQL 客户端", Action: "pkg_install", Packages: []string{"mariadb-client"}}, nil
		}
		return depPlan{ID: "db-mysql", Label: "MySQL 客户端", Action: "pkg_install", Packages: []string{"default-mysql-client"}}, nil
	case "db-postgres":
		return depPlan{ID: "db-postgres", Label: "PostgreSQL 客户端", Action: "pkg_install", Packages: []string{"postgresql-client"}}, nil
	case "db-redis":
		if family == "rpm" {
			return depPlan{ID: "db-redis", Label: "Redis 客户端", Action: "pkg_install", Packages: []string{"redis"}}, nil
		}
		return depPlan{ID: "db-redis", Label: "Redis 客户端", Action: "pkg_install", Packages: []string{"redis-tools"}}, nil
	}
	return depPlan{}, badRequest("不支持的依赖项: %s", id)
}

func (a *Agent) installDependency(id string) (map[string]any, error) {
	plan, err := dependencyPlan(id, detectPkgFamily())
	if err != nil {
		return nil, err
	}
	if a.findCyjhScript() == "" {
		return nil, badRequest("未找到 cyjh.sh 脚本，无法执行一键安装")
	}
	res, err := a.runCyjh(plan.Action, plan.Packages)
	if err != nil {
		return nil, err
	}
	ok, _ := res["ok"].(bool)
	if !ok {
		out, _ := res["output"].(string)
		return nil, badRequest("安装 %s 失败: %s", plan.Label, strings.TrimSpace(out))
	}
	if plan.Service != "" && execx.Available("systemctl") {
		_, _ = execx.Run(30*time.Second, "", "systemctl", "enable", "--now", plan.Service)
	}
	msg := plan.Label + " 安装完成"
	if plan.Action == "install_docker" {
		msg = "Docker 安装完成"
	}
	return map[string]any{
		"id": plan.ID, "label": plan.Label, "packages": plan.Packages, "service": plan.Service,
		"output": res["output"], "ok": true, "message": msg, "action": plan.Action,
	}, nil
}
