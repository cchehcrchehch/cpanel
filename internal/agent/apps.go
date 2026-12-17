package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"qdpanel/internal/auth"
)

type AppDef struct {
	Name        string            `json:"name"`
	Title       string            `json:"title"`
	Category    string            `json:"category"`
	Version     string            `json:"version"`
	Description string            `json:"description"`
	Image       string            `json:"image"`
	Ports       []string          `json:"ports"`
	Env         map[string]string `json:"env"`
	Volumes     []string          `json:"volumes"`
	Command     []string          `json:"command,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Homepage    string            `json:"homepage,omitempty"`
}

type InstalledApp struct {
	Name        string            `json:"name"`
	Container   string            `json:"container"`
	Image       string            `json:"image"`
	InstalledAt int64             `json:"installedAt"`
	Env         map[string]string `json:"env,omitempty"`
}

var appCatalog = []AppDef{
	{
		Name: "nginx", Title: "Nginx", Category: "Web", Version: "1.27",
		Description: "高性能 Web 服务器与反向代理，适合静态站点、反向代理与负载均衡。",
		Image:       "nginx:1.27-alpine", Ports: []string{"8080:80"},
		Volumes: []string{"cpanel-nginx-conf:/etc/nginx/conf.d"},
		Tags:    []string{"Web", "反向代理"}, Homepage: "https://nginx.org",
	},
	{
		Name: "wordpress", Title: "WordPress", Category: "Web", Version: "6.x",
		Description: "广泛使用的开源内容管理系统，适合博客与企业站点。",
		Image:       "wordpress:6-apache", Ports: []string{"8081:80"},
		Env:     map[string]string{"WORDPRESS_DB_HOST": "host.docker.internal", "WORDPRESS_DB_USER": "wordpress", "WORDPRESS_DB_PASSWORD": "$RANDOM"},
		Volumes: []string{"cpanel-wordpress-data:/var/www/html"},
		Tags:    []string{"CMS", "建站"}, Homepage: "https://wordpress.org",
	},
	{
		Name: "adminer", Title: "Adminer", Category: "Web", Version: "4.x",
		Description: "轻量级数据库管理界面，支持 MySQL、PostgreSQL、SQLite 等。",
		Image:       "adminer:4", Ports: []string{"8082:8080"},
		Tags: []string{"数据库工具", "管理界面"}, Homepage: "https://www.adminer.org",
	},
	{
		Name: "redis", Title: "Redis", Category: "数据库", Version: "7.x",
		Description: "内存键值数据库，适合缓存、会话与消息队列。",
		Image:       "redis:7-alpine", Ports: []string{"6379:6379"},
		Env:     map[string]string{"REDIS_ARGS": "--requirepass $RANDOM"},
		Volumes: []string{"cpanel-redis-data:/data"},
		Tags:    []string{"缓存", "KV"}, Homepage: "https://redis.io",
	},
	{
		Name: "mysql", Title: "MySQL", Category: "数据库", Version: "8.4",
		Description: "主流关系型数据库，适合各类业务系统。",
		Image:       "mysql:8.4", Ports: []string{"3306:3306"},
		Env:     map[string]string{"MYSQL_ROOT_PASSWORD": "$RANDOM", "MYSQL_DATABASE": "app"},
		Volumes: []string{"cpanel-mysql-data:/var/lib/mysql"},
		Tags:    []string{"关系型", "SQL"}, Homepage: "https://mysql.com",
	},
	{
		Name: "postgres", Title: "PostgreSQL", Category: "数据库", Version: "17",
		Description: "功能强大的开源关系型数据库，支持 JSON、GIS 等扩展。",
		Image:       "postgres:17-alpine", Ports: []string{"5432:5432"},
		Env:     map[string]string{"POSTGRES_PASSWORD": "$RANDOM", "POSTGRES_DB": "app"},
		Volumes: []string{"cpanel-postgres-data:/var/lib/postgresql/data"},
		Tags:    []string{"关系型", "SQL"}, Homepage: "https://www.postgresql.org",
	},
	{
		Name: "mongo", Title: "MongoDB", Category: "数据库", Version: "7",
		Description: "文档型 NoSQL 数据库，适合灵活结构的数据存储。",
		Image:       "mongo:7", Ports: []string{"27017:27017"},
		Env:     map[string]string{"MONGO_INITDB_ROOT_USERNAME": "root", "MONGO_INITDB_ROOT_PASSWORD": "$RANDOM"},
		Volumes: []string{"cpanel-mongo-data:/data/db"},
		Tags:    []string{"NoSQL", "文档"}, Homepage: "https://www.mongodb.com",
	},
	{
		Name: "memcached", Title: "Memcached", Category: "缓存", Version: "1.6",
		Description: "高性能分布式内存缓存服务。",
		Image:       "memcached:1.6-alpine", Ports: []string{"11211:11211"},
		Tags: []string{"缓存"}, Homepage: "https://memcached.org",
	},
	{
		Name: "rabbitmq", Title: "RabbitMQ", Category: "缓存", Version: "3.13",
		Description: "可靠的消息队列中间件，自带管理界面。",
		Image:       "rabbitmq:3.13-management-alpine", Ports: []string{"5672:5672", "15672:15672"},
		Env:     map[string]string{"RABBITMQ_DEFAULT_USER": "admin", "RABBITMQ_DEFAULT_PASS": "$RANDOM"},
		Volumes: []string{"cpanel-rabbitmq-data:/var/lib/rabbitmq"},
		Tags:    []string{"消息队列", "AMQP"}, Homepage: "https://www.rabbitmq.com",
	},
	{
		Name: "minio", Title: "MinIO", Category: "存储", Version: "latest",
		Description: "兼容 S3 协议的对象存储服务，适合备份与文件存储。",
		Image:       "minio/minio:latest", Ports: []string{"9000:9000", "9001:9001"},
		Env:     map[string]string{"MINIO_ROOT_USER": "admin", "MINIO_ROOT_PASSWORD": "$RANDOM"},
		Volumes: []string{"cpanel-minio-data:/data"}, Command: []string{"server", "/data", "--console-address", ":9001"},
		Tags: []string{"对象存储", "S3"}, Homepage: "https://min.io",
	},
	{
		Name: "alist", Title: "AList", Category: "存储", Version: "latest",
		Description: "多存储文件列表与网盘聚合工具。",
		Image:       "xhofe/alist:latest", Ports: []string{"5244:5244"},
		Volumes: []string{"cpanel-alist-data:/opt/alist/data"},
		Tags:    []string{"文件管理", "网盘"}, Homepage: "https://alist.nn.ci",
	},
	{
		Name: "portainer", Title: "Portainer", Category: "工具", Version: "CE",
		Description: "Docker 可视化管理工具，管理容器、镜像、网络与卷。",
		Image:       "portainer/portainer-ce:2.21.2", Ports: []string{"9443:9443", "9003:9000"},
		Volumes: []string{"/var/run/docker.sock:/var/run/docker.sock", "cpanel-portainer-data:/data"},
		Tags:    []string{"Docker", "管理"}, Homepage: "https://www.portainer.io",
	},
	{
		Name: "uptime-kuma", Title: "Uptime Kuma", Category: "监控", Version: "1",
		Description: "自托管网站与端口可用性监控，支持多渠道通知。",
		Image:       "louislam/uptime-kuma:1", Ports: []string{"3001:3001"},
		Volumes: []string{"cpanel-uptime-kuma-data:/app/data"},
		Tags:    []string{"监控", "状态页"}, Homepage: "https://github.com/louislam/uptime-kuma",
	},
	{
		Name: "gitea", Title: "Gitea", Category: "开发", Version: "1.22",
		Description: "轻量级自托管 Git 代码托管平台。",
		Image:       "gitea/gitea:1.22", Ports: []string{"3000:3000", "2222:22"},
		Volumes: []string{"cpanel-gitea-data:/data"},
		Tags:    []string{"Git", "代码托管"}, Homepage: "https://gitea.com",
	},
}

// SVG icons are served by /api/v2/apps/icon so the store works without any
// external CDN requests.
var appIcons = map[string]struct{ bg, fg, glyph string }{
	"nginx":       {"#009639", "#ffffff", "N"},
	"wordpress":   {"#21759b", "#ffffff", "W"},
	"adminer":     {"#4b5563", "#ffffff", "A"},
	"redis":       {"#dc382d", "#ffffff", "R"},
	"mysql":       {"#00758f", "#ffffff", "My"},
	"postgres":    {"#336791", "#ffffff", "P"},
	"mongo":       {"#13aa52", "#ffffff", "M"},
	"memcached":   {"#2c3e50", "#ffffff", "Mc"},
	"rabbitmq":    {"#ff6600", "#ffffff", "Rq"},
	"minio":       {"#c72c48", "#ffffff", "Mi"},
	"alist":       {"#3b82f6", "#ffffff", "Al"},
	"portainer":   {"#13b5ea", "#ffffff", "Pt"},
	"uptime-kuma": {"#5cdd8b", "#0b3d2e", "UK"},
	"gitea":       {"#609926", "#ffffff", "G"},
}

func (a *Agent) appIconSVG(name string) []byte {
	ic, ok := appIcons[name]
	if !ok {
		ic = struct{ bg, fg, glyph string }{"#64748b", "#ffffff", strings.ToUpper(name[:min(len(name), 2)])}
	}
	// Use simple rounded tile + bold short glyph; no user input is interpolated
	// into the SVG except a known-safe app name glyph.
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64"><defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="%s"/><stop offset="1" stop-color="%s" stop-opacity=".78"/></linearGradient></defs><rect width="64" height="64" rx="14" fill="url(#g)"/><text x="32" y="41" text-anchor="middle" font-family="system-ui,-apple-system,Segoe UI,Arial,sans-serif" font-size="%d" font-weight="700" fill="%s">%s</text></svg>`,
		ic.bg, ic.bg, map[bool]int{true: 26, false: 22}[len(ic.glyph) <= 2], ic.fg, ic.glyph)
	return []byte(svg)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

const installedAppsKey = "agent.apps"

func (a *Agent) installedApps() map[string]InstalledApp {
	out := map[string]InstalledApp{}
	_ = a.store.Get(installedAppsKey, &out)
	if out == nil {
		out = map[string]InstalledApp{}
	}
	return out
}

func (a *Agent) listApps() (map[string]any, error) {
	installed := a.installedApps()
	var containers []map[string]any
	status := map[string]string{}
	if dockerAvailable() {
		if list, err := a.listContainers(); err == nil {
			containers = list
			for _, c := range list {
				name := strings.TrimPrefix(fmt.Sprint(c["Names"]), "/")
				if name == "" {
					name = strings.TrimPrefix(fmt.Sprint(c["Name"]), "/")
				}
				if st, ok := c["State"].(string); ok {
					status[name] = st
				}
			}
		}
	}
	all := a.allApps()
	items := make([]map[string]any, 0, len(all))
	for _, def := range all {
		item := map[string]any{
			"name": def.Name, "title": def.Title, "category": def.Category, "version": def.Version,
			"description": def.Description, "image": def.Image, "icon": "/api/v2/apps/icon?name=" + def.Name,
			"ports": def.Ports, "volumes": def.Volumes, "tags": def.Tags, "homepage": def.Homepage,
			"installed": false, "status": "not_installed",
		}
		if inst, ok := installed[def.Name]; ok {
			item["installed"] = true
			item["container"] = inst.Container
			item["installedAt"] = inst.InstalledAt
			st := status[inst.Container]
			if st == "" {
				st = "unknown"
			}
			item["status"] = st
		} else if cname, st, found := detectAppContainer(def, containers); found {
			item["installed"] = true
			item["detected"] = true
			item["container"] = cname
			item["status"] = st
		}
		items = append(items, item)
	}
	return map[string]any{"items": items, "dockerAvailable": dockerAvailable(), "total": len(items), "sync": a.dockerSyncState()}, nil
}

func (a *Agent) appDetail(name string) (map[string]any, error) {
	def, ok := a.appByName(name)
	if !ok {
		return nil, notFound("unknown app %q", name)
	}
	item := map[string]any{
		"name": def.Name, "title": def.Title, "category": def.Category, "version": def.Version,
		"description": def.Description, "image": def.Image, "icon": "/api/v2/apps/icon?name=" + def.Name,
		"ports": def.Ports, "volumes": def.Volumes, "command": def.Command, "tags": def.Tags,
		"homepage": def.Homepage, "installed": false, "status": "not_installed",
	}
	if inst, ok := a.installedApps()[name]; ok {
		item["installed"] = true
		item["container"] = inst.Container
		item["installedAt"] = inst.InstalledAt
		item["env"] = inst.Env
		item["status"] = "installed"
		if dockerAvailable() {
			if out, err := dockerRun("inspect", "--format", "{{.State.Status}}", inst.Container); err == nil {
				item["status"] = strings.TrimSpace(out)
			}
		}
	} else if dockerAvailable() {
		if containers, err := a.listContainers(); err == nil {
			if cname, st, found := detectAppContainer(def, containers); found {
				item["installed"] = true
				item["detected"] = true
				item["container"] = cname
				item["status"] = st
			}
		}
	}
	item["defaultEnv"] = def.Env
	return item, nil
}

func (a *Agent) appByName(name string) (AppDef, bool) {
	for _, d := range a.allApps() {
		if d.Name == name {
			return d, true
		}
	}
	return AppDef{}, false
}

func (a *Agent) setInstalled(name string, inst InstalledApp) error {
	return a.store.Update(installedAppsKey, func(raw json.RawMessage) (json.RawMessage, error) {
		m := map[string]InstalledApp{}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &m)
		}
		m[name] = inst
		return json.Marshal(m)
	})
}

func (a *Agent) deleteInstalled(name string) error {
	return a.store.Update(installedAppsKey, func(raw json.RawMessage) (json.RawMessage, error) {
		m := map[string]InstalledApp{}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &m)
		}
		delete(m, name)
		return json.Marshal(m)
	})
}

func (a *Agent) installApp(name string) (map[string]any, error) {
	def, ok := a.appByName(name)
	if !ok {
		return nil, notFound("unknown app %q", name)
	}
	if !dockerAvailable() {
		return nil, badRequest("docker is not available on this host")
	}
	installed := a.installedApps()
	if _, exists := installed[name]; exists {
		return nil, badRequest("app %s is already installed", name)
	}
	if containers, err := a.listContainers(); err == nil {
		if cname, _, found := detectAppContainer(def, containers); found {
			return nil, badRequest("本机已存在该应用的容器 %s，请先卸载或到 Docker 页面管理", cname)
		}
	}
	container := "cpanel-" + def.Name
	envArgs := []string{}
	generated := map[string]string{}
	resolved := map[string]string{}
	for k, v := range def.Env {
		if v == "$RANDOM" {
			v = auth.RandomToken(12)
			generated[k] = v
		}
		resolved[k] = v
		envArgs = append(envArgs, "-e", k+"="+v)
	}
	runArgs := []string{"run", "-d", "--name", container, "--restart", "unless-stopped"}
	for _, p := range def.Ports {
		runArgs = append(runArgs, "-p", p)
	}
	runArgs = append(runArgs, envArgs...)
	for _, v := range def.Volumes {
		runArgs = append(runArgs, "-v", v)
	}
	runArgs = append(runArgs, def.Image)
	runArgs = append(runArgs, def.Command...)

	inst := InstalledApp{Name: name, Container: container, Image: def.Image, InstalledAt: time.Now().Unix(), Env: resolved}
	steps := []Step{
		{Name: "pull " + def.Image, Action: func() error {
			_, err := dockerRunTimeout(600, "pull", def.Image)
			return err
		}},
		{Name: "start container " + container, Action: func() error {
			_, err := dockerRun(runArgs...)
			return err
		}, Rollback: func() error {
			_, err := dockerRun("rm", "-f", container)
			return err
		}},
		{Name: "record installation", Action: func() error {
			return a.setInstalled(name, inst)
		}, Rollback: func() error {
			return a.deleteInstalled(name)
		}},
	}
	task := a.tasks.Run("Install "+def.Title, "App", steps)
	return map[string]any{"taskId": task.ID, "container": container, "generatedEnv": generated}, nil
}

func (a *Agent) uninstallApp(name string) (map[string]any, error) {
	def, ok := a.appByName(name)
	if !ok {
		return nil, notFound("unknown app %q", name)
	}
	installed := a.installedApps()
	inst, found := installed[name]
	if !found {
		if containers, err := a.listContainers(); err == nil {
			if cname, _, ok := detectAppContainer(def, containers); ok {
				inst = InstalledApp{Name: name, Container: cname, Image: def.Image}
				found = true
			}
		}
	}
	if !found {
		return nil, badRequest("app %s is not installed", name)
	}
	if !dockerAvailable() {
		return nil, badRequest("docker is not available on this host")
	}
	steps := []Step{
		{Name: "remove container " + inst.Container, Action: func() error {
			_, err := dockerRun("rm", "-f", inst.Container)
			return err
		}},
		{Name: "remove installation record", Action: func() error {
			return a.deleteInstalled(name)
		}},
	}
	task := a.tasks.Run("Uninstall "+name, "App", steps)
	return map[string]any{"taskId": task.ID}, nil
}

func (a *Agent) handleAppIcon(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if data, mime, ok := a.localAppIcon(name); ok {
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(data)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(a.appIconSVG(name))
}
