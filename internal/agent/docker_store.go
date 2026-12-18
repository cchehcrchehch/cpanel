package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	dockerCatalogKey = "agent.docker_catalog"
	dockerSyncKey    = "agent.docker_sync"
	dockerIconDir    = "app-icons-synced"
)

type dockerSyncState struct {
	Source      string `json:"source"`
	LastSyncAt  int64  `json:"lastSyncAt"`
	Total       int    `json:"total"`
	IconsSynced int    `json:"iconsSynced"`
	IconErrors  int    `json:"iconErrors"`
	LastError   string `json:"lastError,omitempty"`
	LastWarning string `json:"lastWarning,omitempty"`
}

type dockerHubRepo struct {
	Name             string `json:"name"`
	RepoName         string `json:"repo_name"`
	Namespace        string `json:"namespace"`
	Description      string `json:"description"`
	ShortDescription string `json:"short_description"`
	LogoURL          string `json:"logo_url"`
	StarCount        int    `json:"star_count"`
	PullCount        int64  `json:"pull_count"`
	IsOfficial       bool   `json:"is_official"`
	IsAutomated      bool   `json:"is_automated"`
}

var (
	iconSafePattern = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

func init() {
	// Fallback icons for common app catalog entries. Docker
	// Hub repos without a logo (or when offline) resolve to these built-ins.
	extra := map[string]struct{ bg, fg, glyph string }{
		"php": {"#777bb4", "#fff", "Php"}, "node": {"#539e43", "#fff", "Nd"}, "java": {"#f89820", "#fff", "Jv"},
		"python": {"#3776ab", "#fff", "Py"}, "go": {"#00add8", "#fff", "Go"}, "docker": {"#2496ed", "#fff", "Dk"},
		"apache": {"#d22128", "#fff", "Ap"}, "caddy": {"#1f88c9", "#fff", "Cd"}, "traefik": {"#24a1c1", "#fff", "Tf"},
		"homeassistant": {"#41bdf5", "#fff", "HA"}, "nextcloud": {"#0082c9", "#fff", "NC"}, "gitlab": {"#fc6d26", "#fff", "GL"},
		"jenkins": {"#d33833", "#fff", "Jk"}, "ollama": {"#111827", "#fff", "Ol"}, "open-webui": {"#10a37f", "#fff", "OW"},
		"immich": {"#4250af", "#fff", "Im"}, "jellyfin": {"#00a4dc", "#fff", "Jf"}, "qbittorrent": {"#2f67b2", "#fff", "QB"},
		"transmission": {"#d21f1f", "#fff", "Tr"}, "pihole": {"#96060c", "#fff", "PH"}, "adguardhome": {"#68bc71", "#fff", "AG"},
		"vaultwarden": {"#175ddc", "#fff", "VW"}, "frp": {"#3b82f6", "#fff", "Frp"}, "certbot": {"#003a70", "#fff", "Cb"},
		"samba": {"#b71c1c", "#fff", "Sm"}, "openssh": {"#334155", "#fff", "Ssh"}, "btop": {"#16a34a", "#fff", "Bt"},
		"mariadb": {"#003545", "#fff", "Ma"}, "sqlite": {"#0f80cc", "#fff", "Sq"}, "clickhouse": {"#ffcc01", "#111", "CH"},
		"elasticsearch": {"#005571", "#fff", "ES"}, "kafka": {"#231f20", "#fff", "Kf"}, "nacos": {"#2e7bf6", "#fff", "Na"},
		"emqx": {"#00b173", "#fff", "EM"}, "hedgedoc": {"#b51f37", "#fff", "HD"}, "memos": {"#10b981", "#fff", "Me"},
		"lobe-chat": {"#7c3aed", "#fff", "LC"}, "dify": {"#1d4ed8", "#fff", "Df"}, "n8n": {"#ea4b71", "#fff", "n8"},
	}
	for k, v := range extra {
		if _, exists := appIcons[k]; !exists {
			appIcons[k] = v
		}
	}
}

func (a *Agent) syncedApps() []AppDef {
	list := []AppDef{}
	_ = a.store.Get(dockerCatalogKey, &list)
	return list
}

func (a *Agent) allApps() []AppDef {
	builtin := make([]AppDef, len(appCatalog))
	copy(builtin, appCatalog)
	seen := map[string]bool{}
	for _, d := range builtin {
		seen[d.Name] = true
	}
	for _, d := range a.syncedApps() {
		if seen[d.Name] {
			continue
		}
		seen[d.Name] = true
		builtin = append(builtin, d)
	}
	return builtin
}

func (a *Agent) dockerSyncState() dockerSyncState {
	var st dockerSyncState
	_ = a.store.Get(dockerSyncKey, &st)
	if st.Source == "" {
		st.Source = dockerHubBase()
	}
	return st
}

func dockerHubBase() string {
	if v := strings.TrimSpace(os.Getenv("CPANEL_DOCKER_HUB_API")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://hub.docker.com/v2"
}

func dockerHubTimeout() time.Duration {
	if v := strings.TrimSpace(os.Getenv("CPANEL_DOCKER_HUB_TIMEOUT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 5 && n <= 180 {
			return time.Duration(n) * time.Second
		}
	}
	return 15 * time.Second
}

func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "timeout") || strings.Contains(s, "deadline exceeded")
}

func safeAppName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "/", "-")
	s = strings.ReplaceAll(s, ":", "-")
	s = iconSafePattern.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-._")
	if len(s) > 80 {
		s = s[:80]
	}
	if s == "" {
		s = "app"
	}
	return s
}

func safeIconName(raw string) string {
	s := iconSafePattern.ReplaceAllString(strings.TrimSpace(raw), "_")
	s = strings.ReplaceAll(s, "..", "_")
	return s
}

func imageRepoBase(img string) string {
	img = strings.TrimSpace(strings.ToLower(img))
	if i := strings.Index(img, "@"); i >= 0 {
		img = img[:i]
	}
	if i := strings.LastIndex(img, ":"); i > strings.LastIndex(img, "/") {
		img = img[:i]
	}
	return img
}

func detectAppContainer(def AppDef, containers []map[string]any) (string, string, bool) {
	targetName := strings.ToLower("cpanel-" + def.Name)
	plainName := strings.ToLower(def.Name)
	targetImage := imageRepoBase(def.Image)
	for _, c := range containers {
		name := strings.TrimPrefix(fmt.Sprint(c["Names"]), "/")
		if name == "" {
			name = strings.TrimPrefix(fmt.Sprint(c["Name"]), "/")
		}
		image := fmt.Sprint(c["Image"])
		state := fmt.Sprint(c["State"])
		ln := strings.ToLower(name)
		nameMatch := ln == targetName || ln == plainName || strings.HasPrefix(ln, targetName+"-")
		imageMatch := targetImage != "" && imageRepoBase(image) == targetImage
		if nameMatch || imageMatch {
			return name, state, true
		}
	}
	_ = plainName
	return "", "", false
}

func (a *Agent) syncedIconDir() string {
	return filepath.Join(a.cfg.DataDir, dockerIconDir)
}

func (a *Agent) localAppIcon(name string) ([]byte, string, bool) {
	safe := safeIconName(name)
	if safe == "" {
		return nil, "", false
	}
	dir := a.syncedIconDir()
	for _, ext := range []struct{ ext, mime string }{{"png", "image/png"}, {"svg", "image/svg+xml"}, {"webp", "image/webp"}, {"jpg", "image/jpeg"}, {"jpeg", "image/jpeg"}, {"gif", "image/gif"}} {
		p := filepath.Join(dir, safe+"."+ext.ext)
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 && len(b) <= 1<<20 {
			return b, ext.mime, true
		}
	}
	// Vendor icon dirs (colon separated).
	var dirs []string
	if env := strings.TrimSpace(os.Getenv("CPANEL_VENDOR_ICON_DIRS")); env != "" {
		dirs = append(dirs, strings.Split(env, string(os.PathListSeparator))...)
	}
	if a.cfg != nil {
		dirs = append(dirs,
			filepath.Join(a.cfg.DataDir, "vendor-icons"),
		)
	}
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		for _, ext := range []struct{ ext, mime string }{{"svg", "image/svg+xml"}, {"png", "image/png"}, {"webp", "image/webp"}, {"jpg", "image/jpeg"}} {
			for _, base := range []string{safe, strings.ToLower(safe)} {
				p := filepath.Join(d, base+"."+ext.ext)
				if b, err := os.ReadFile(p); err == nil && len(b) > 0 && len(b) <= 1<<20 {
					return b, ext.mime, true
				}
			}
		}
	}
	return nil, "", false
}

func (a *Agent) dockerHubPage(base string, page, pageSize int) ([]dockerHubRepo, error) {
	timeout := dockerHubTimeout()
	client := &http.Client{Timeout: timeout}
	fetch := func(withOrder bool) ([]dockerHubRepo, error) {
		endpoint := fmt.Sprintf("%s/repositories/library/?page=%d&page_size=%d", base, page, pageSize)
		if withOrder {
			endpoint += "&ordering=pull_count"
		}
		if err := a.checkSyncURL(endpoint); err != nil {
			return nil, err
		}
		resp, err := client.Get(endpoint)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("docker hub HTTP %d", resp.StatusCode)
		}
		var out struct {
			Results []dockerHubRepo `json:"results"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, fmt.Errorf("解析 Docker 商店响应失败: %v", err)
		}
		return out.Results, nil
	}
	repos, err := fetch(true)
	if err != nil {
		if isTimeoutError(err) {
			return nil, fmt.Errorf("Docker Hub 请求超时（%s）: %v", timeout, err)
		}
		return fetch(false)
	}
	return repos, nil
}

func (a *Agent) checkSyncURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return fmt.Errorf("Docker 商店地址无效")
	}
	host := u.Hostname()
	loop := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if u.Scheme == "http" && !loop {
		return fmt.Errorf("Docker 商店地址必须使用 HTTPS")
	}
	return nil
}

func hubCategory(name, desc string) string {
	s := strings.ToLower(name + " " + desc)
	switch {
	case strings.Contains(s, "mysql") || strings.Contains(s, "maria") || strings.Contains(s, "postgres") || strings.Contains(s, "mongo") || strings.Contains(s, "sqlite") || strings.Contains(s, "database") || strings.Contains(s, "sql"):
		return "数据库"
	case strings.Contains(s, "redis") || strings.Contains(s, "cache") || strings.Contains(s, "memcache") || strings.Contains(s, "rabbit") || strings.Contains(s, "kafka") || strings.Contains(s, "queue"):
		return "缓存"
	case strings.Contains(s, "nginx") || strings.Contains(s, "web") || strings.Contains(s, "http") || strings.Contains(s, "cms") || strings.Contains(s, "wordpress") || strings.Contains(s, "site") || strings.Contains(s, "blog"):
		return "Web"
	case strings.Contains(s, "minio") || strings.Contains(s, "storage") || strings.Contains(s, "s3") || strings.Contains(s, "nfs") || strings.Contains(s, "backup"):
		return "存储"
	case strings.Contains(s, "git") || strings.Contains(s, "ci") || strings.Contains(s, "build") || strings.Contains(s, "code") || strings.Contains(s, "dev"):
		return "开发"
	case strings.Contains(s, "monitor") || strings.Contains(s, "prometheus") || strings.Contains(s, "grafana") || strings.Contains(s, "metric") || strings.Contains(s, "uptime"):
		return "监控"
	default:
		return "工具"
	}
}

func hubRepoToDef(r dockerHubRepo) (AppDef, bool) {
	repo := strings.TrimSpace(r.RepoName)
	if repo == "" {
		repo = strings.TrimSpace(r.Name)
		if repo != "" && r.Namespace != "" && r.Namespace != "library" && !strings.Contains(repo, "/") {
			repo = r.Namespace + "/" + repo
		}
	}
	repo = strings.TrimPrefix(repo, "/")
	if repo == "" || strings.ContainsAny(repo, " \r\n\x00") {
		return AppDef{}, false
	}
	name := safeAppName(repo)
	desc := strings.TrimSpace(r.ShortDescription)
	if desc == "" {
		desc = strings.TrimSpace(r.Description)
	}
	desc = strings.Join(strings.Fields(desc), " ")
	if desc == "" {
		desc = "Docker Hub 镜像 " + repo
	}
	if nr := []rune(desc); len(nr) > 220 {
		desc = string(nr[:220]) + "…"
	}
	image := repo + ":latest"
	tags := []string{"Docker 商店"}
	if r.IsOfficial {
		tags = append(tags, "官方")
	}
	if r.IsAutomated {
		tags = append(tags, "自动构建")
	}
	home := "https://hub.docker.com/r/" + repo
	if r.IsOfficial && !strings.Contains(repo, "/") {
		home = "https://hub.docker.com/_/" + repo
	}
	version := "latest"
	if r.PullCount > 0 {
		version = fmt.Sprintf("%d pulls", r.PullCount)
	}
	return AppDef{
		Name: name, Title: repo, Category: hubCategory(repo, desc), Version: version, Description: desc,
		Image: image, Tags: tags, Homepage: home,
	}, true
}

func (a *Agent) downloadSyncIcon(base, name, logoURL string, client *http.Client) (bool, error) {
	logoURL = strings.TrimSpace(logoURL)
	if logoURL == "" {
		return false, nil
	}
	if strings.HasPrefix(logoURL, "/") {
		if u, err := url.Parse(base); err == nil {
			logoURL = u.Scheme + "://" + u.Host + logoURL
		}
	}
	if err := a.checkSyncURL(logoURL); err != nil {
		return false, err
	}
	resp, err := client.Get(logoURL)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, fmt.Errorf("icon HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil {
		return false, err
	}
	if len(data) == 0 || len(data) > 1<<20 {
		return false, fmt.Errorf("icon too large or empty")
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	ext := ""
	switch ct {
	case "image/png":
		ext = "png"
	case "image/jpeg", "image/jpg":
		ext = "jpg"
	case "image/webp":
		ext = "webp"
	case "image/svg+xml":
		ext = "svg"
	case "image/gif":
		ext = "gif"
	}
	if ext == "" {
		trim := strings.TrimSpace(string(data))
		switch {
		case strings.HasPrefix(trim, "<svg"), strings.HasPrefix(trim, "<?xml"):
			ext = "svg"
		case len(data) > 4 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G':
			ext = "png"
		default:
			return false, fmt.Errorf("unsupported icon content type %q", ct)
		}
	}
	dir := a.syncedIconDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return false, err
	}
	// Remove other extensions for the same app to avoid stale cached icons.
	safe := safeIconName(name)
	for _, e := range []string{"png", "svg", "webp", "jpg", "jpeg", "gif"} {
		if e != ext {
			_ = os.Remove(filepath.Join(dir, safe+"."+e))
		}
	}
	if err := os.WriteFile(filepath.Join(dir, safe+"."+ext), data, 0644); err != nil {
		return false, err
	}
	return true, nil
}

// syncDockerStore pulls the official Docker Hub library catalog plus icons
// (falling back to built-in icons for repos without a logo).
func (a *Agent) syncDockerStore() (map[string]any, error) {
	a.appsSyncMu.Lock()
	defer a.appsSyncMu.Unlock()
	base := dockerHubBase()
	sources := appstoreSources()
	start := time.Now()
	limit := 2000
	if v := strings.TrimSpace(os.Getenv("CPANEL_DOCKER_SYNC_LIMIT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 10000 {
			limit = n
		}
	}
	const pageSize = 100
	var repos []dockerHubRepo
	var dockerErr error
	if sources["docker"] {
		if err := a.checkSyncURL(base); err != nil {
			dockerErr = err
		} else {
			seen := map[string]bool{}
			for page := 1; page <= 50 && len(repos) < limit; page++ {
				batch, err := a.dockerHubPage(base, page, pageSize)
				if err != nil {
					dockerErr = fmt.Errorf("同步 Docker 商店失败: %v", err)
					break
				}
				if len(batch) == 0 {
					break
				}
				for _, r := range batch {
					repoName := r.RepoName
					if repoName == "" {
						repoName = r.Name
					}
					if repoName == "" || seen[repoName] {
						continue
					}
					seen[repoName] = true
					repos = append(repos, r)
					if len(repos) >= limit {
						break
					}
				}
				if len(batch) < pageSize {
					break
				}
			}
		}
	}
	// Keep logo URLs keyed by app name and newly built catalog entries.
	type iconJob struct{ name, logo string }
	var jobs []iconJob
	logoByName := map[string]string{}
	for _, r := range repos {
		def, ok := hubRepoToDef(r)
		if !ok {
			continue
		}
		if r.LogoURL != "" {
			logoByName[def.Name] = r.LogoURL
		}
	}
	// Also attempt icons for builtin catalog entries if present in results.
	for _, b := range appCatalog {
		if r, ok := findHubRepo(repos, b); ok && r.LogoURL != "" {
			logoByName[b.Name] = r.LogoURL
		}
	}
	for name, logo := range logoByName {
		jobs = append(jobs, iconJob{name: name, logo: logo})
	}
	client := &http.Client{Timeout: 20 * time.Second}
	extraDefs := []AppDef{}
	extraInfo := map[string]any{}
	if sources["1panel"] {
		defs, icons, err := a.fetchOnePanelCatalog(client)
		if err != nil {
			extraInfo["1panelError"] = err.Error()
		} else {
			extraInfo["1panel"] = len(defs)
			extraDefs = append(extraDefs, defs...)
			for name, logo := range icons {
				logoByName[name] = logo
			}
		}
	}
	if sources["kpanel"] {
		defs, icons, err := a.fetchKPanelCatalog(client)
		if err != nil {
			extraInfo["kpanelError"] = err.Error()
		} else {
			extraInfo["kpanel"] = len(defs)
			extraDefs = append(extraDefs, defs...)
			for name, logo := range icons {
				logoByName[name] = logo
			}
		}
	}
	if len(repos) == 0 && len(extraDefs) == 0 {
		var firstErr error
		firstMsg := ""
		if dockerErr != nil {
			firstErr = dockerErr
			firstMsg = dockerErr.Error()
		} else if v, ok := extraInfo["1panelError"]; ok {
			firstMsg = fmt.Sprintf("同步 1Panel 商店失败: %v", v)
		} else if v, ok := extraInfo["kpanelError"]; ok {
			firstMsg = fmt.Sprintf("同步 kPanel 商店失败: %v", v)
		} else {
			firstMsg = "没有启用可用的应用商店来源"
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("%s", firstMsg)
		}
		a.recordSyncError(base, firstErr)
		return nil, badRequest("%s", firstMsg)
	}
	if dockerErr != nil {
		extraInfo["dockerError"] = dockerErr.Error()
	}
	// Rebuild jobs in case extra catalogs added icon URLs.
	jobs = jobs[:0]
	for name, logo := range logoByName {
		jobs = append(jobs, iconJob{name: name, logo: logo})
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	sem := make(chan struct{}, 8)
	syncedIcons, iconErrs := 0, 0
	for _, job := range jobs {
		wg.Add(1)
		go func(job iconJob) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ok, err := a.downloadSyncIcon(base, job.name, job.logo, client)
			mu.Lock()
			if ok {
				syncedIcons++
			}
			if err != nil {
				iconErrs++
			}
			mu.Unlock()
		}(job)
	}
	wg.Wait()
	// Build catalog entries (dedupe builtin names, keep builtin metadata).
	builtin := map[string]bool{}
	for _, b := range appCatalog {
		builtin[b.Name] = true
	}
	out := make([]AppDef, 0, len(repos))
	added := map[string]bool{}
	for _, r := range repos {
		def, ok := hubRepoToDef(r)
		if !ok || builtin[def.Name] || added[def.Name] {
			continue
		}
		added[def.Name] = true
		out = append(out, def)
	}
	for _, def := range extraDefs {
		if def.Name == "" || builtin[def.Name] || added[def.Name] {
			continue
		}
		added[def.Name] = true
		out = append(out, def)
	}
	if err := a.store.Set(dockerCatalogKey, out); err != nil {
		return nil, err
	}
	st := dockerSyncState{Source: base, LastSyncAt: time.Now().Unix(), Total: len(out), IconsSynced: syncedIcons, IconErrors: iconErrs}
	if dockerErr != nil {
		st.LastWarning = "Docker Hub 不可达，已自动使用 1Panel / kPanel 国内源完成同步"
	}
	_ = a.store.Set(dockerSyncKey, st)
	return map[string]any{
		"source": base, "total": len(out), "dockedRepos": len(repos), "iconsSynced": syncedIcons,
		"iconErrors": iconErrs, "durationMs": time.Since(start).Milliseconds(), "lastSyncAt": st.LastSyncAt,
		"extra": extraInfo, "warning": st.LastWarning,
	}, nil
}

func findHubRepo(repos []dockerHubRepo, def AppDef) (dockerHubRepo, bool) {
	want := imageRepoBase(def.Image)
	for _, r := range repos {
		repo := r.RepoName
		if repo == "" {
			repo = r.Name
		}
		if imageRepoBase(repo) == want {
			return r, true
		}
	}
	return dockerHubRepo{}, false
}

func (a *Agent) recordSyncError(base string, err error) {
	st := a.dockerSyncState()
	st.Source = base
	st.LastError = err.Error()
	_ = a.store.Set(dockerSyncKey, st)
}
