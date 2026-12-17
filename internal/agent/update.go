package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"cpanel/internal/execx"
	"cpanel/internal/version"
)

type updateRelease struct {
	TagName string `json:"tag_name"`
	Name    string `json:"name"`
	HTMLURL string `json:"html_url"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func updateAPIURL() string {
	if v := strings.TrimSpace(os.Getenv("CPANEL_UPDATE_API")); v != "" {
		return v
	}
	return "https://api.github.com/repos/cchehcrchehch/cpanel/releases/latest"
}

func updateAssetName() string {
	if v := strings.TrimSpace(os.Getenv("CPANEL_UPDATE_ASSET")); v != "" {
		return v
	}
	switch runtime.GOARCH {
	case "amd64":
		return "cpanel-linux-amd64"
	case "arm64":
		return "cpanel-linux-arm64"
	default:
		return "cpanel-linux-" + runtime.GOARCH
	}
}

func normalizeVersion(v string) string {
	v = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(v), "v"))
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	return v
}

func compareVersions(a, b string) int {
	pa := strings.Split(normalizeVersion(a), ".")
	pb := strings.Split(normalizeVersion(b), ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
	}
	return 0
}

func fetchLatestRelease() (*updateRelease, error) {
	client := &http.Client{Timeout: 25 * time.Second}
	req, err := http.NewRequest("GET", updateAPIURL(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "cPanel/"+version.Version)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("检查更新失败: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("检查更新失败: HTTP %d", resp.StatusCode)
	}
	var rel updateRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, fmt.Errorf("解析更新信息失败: %v", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return nil, errors.New("更新信息缺少版本号")
	}
	return &rel, nil
}

func (a *Agent) updateCheck() (map[string]any, error) {
	rel, err := fetchLatestRelease()
	if err != nil {
		return nil, badRequest("%s", err.Error())
	}
	latest := normalizeVersion(rel.TagName)
	hasUpdate := compareVersions(latest, version.Version) > 0
	assetName := updateAssetName()
	assetURL := ""
	for _, as := range rel.Assets {
		if as.Name == assetName {
			assetURL = as.BrowserDownloadURL
			break
		}
	}
	return map[string]any{
		"current": version.Version, "latest": latest, "tag": rel.TagName, "hasUpdate": hasUpdate,
		"releaseUrl": rel.HTMLURL, "releaseName": rel.Name, "asset": assetName, "assetAvailable": assetURL != "",
		"checkedAt": time.Now().Unix(),
	}, nil
}

func (a *Agent) updateApply() (map[string]any, error) {
	rel, err := fetchLatestRelease()
	if err != nil {
		return nil, badRequest("%s", err.Error())
	}
	latest := normalizeVersion(rel.TagName)
	if compareVersions(latest, version.Version) <= 0 {
		return map[string]any{"updated": false, "current": version.Version, "latest": latest, "message": "当前已是最新版本"}, nil
	}
	assetName := updateAssetName()
	assetURL := ""
	for _, as := range rel.Assets {
		if as.Name == assetName {
			assetURL = as.BrowserDownloadURL
			break
		}
	}
	if assetURL == "" {
		return nil, badRequest("新版本 %s 未提供当前架构资源 %s", latest, assetName)
	}
	target := strings.TrimSpace(os.Getenv("CPANEL_UPDATE_TARGET"))
	if target == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, badRequest("无法定位当前二进制: %v", err)
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		target = exe
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(assetURL)
	if err != nil {
		return nil, badRequest("下载更新失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, badRequest("下载更新失败: HTTP %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(dir, ".cpanel-update-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()
	const maxBytes = 256 << 20
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, badRequest("下载更新失败: %v", err)
	}
	if n == 0 || n > maxBytes {
		return nil, badRequest("更新包大小异常")
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	f, err := os.Open(tmpName)
	if err != nil {
		return nil, err
	}
	head := make([]byte, 4)
	_, _ = io.ReadFull(f, head)
	_ = f.Close()
	if string(head) != "\x7fELF" {
		return nil, badRequest("更新包不是可执行 ELF 文件")
	}
	if err := os.Chmod(tmpName, 0755); err != nil {
		return nil, err
	}
	backup := target + ".old"
	_ = os.Remove(backup)
	hadOld := false
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, backup); err == nil {
			hadOld = true
		}
	}
	if err := os.Rename(tmpName, target); err != nil {
		if hadOld {
			_ = os.Rename(backup, target)
		}
		return nil, badRequest("替换二进制失败: %v", err)
	}
	restart := strings.TrimSpace(os.Getenv("CPANEL_UPDATE_NO_RESTART")) != "1"
	res := map[string]any{
		"updated": true, "current": version.Version, "latest": latest, "target": target,
		"restartRequired": restart, "message": fmt.Sprintf("已更新到 v%s", latest),
	}
	if restart {
		go func() {
			time.Sleep(1500 * time.Millisecond)
			a.restartAfterUpdate(target)
		}()
	}
	return res, nil
}

func (a *Agent) restartAfterUpdate(target string) {
	defer func() { _ = recover() }()
	if execx.Available("systemctl") {
		if _, err := os.Stat("/etc/systemd/system/cpanel.service"); err == nil {
			_, _ = execx.Run(30*time.Second, "", "systemctl", "restart", "cpanel")
			return
		}
		if _, err := execx.Run(5*time.Second, "", "systemctl", "is-active", "--quiet", "cpanel"); err == nil {
			_, _ = execx.Run(30*time.Second, "", "systemctl", "restart", "cpanel")
			return
		}
	}
	// Standalone mode: start the new binary with the same arguments, then exit.
	exe := target
	if p, err := os.Executable(); err == nil {
		exe = p
	}
	proc, err := os.StartProcess(target, os.Args, &os.ProcAttr{
		Env:   os.Environ(),
		Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
	})
	if err != nil {
		_ = exe
		return
	}
	_ = proc.Release()
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
}
