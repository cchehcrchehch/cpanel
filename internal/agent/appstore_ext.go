package agent

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
)

const (
	onePanelDefaultURL = "https://apps-assets.fit2cloud.com/stable/1panel.json.zip"
	kPanelDefaultURL   = "https://app.kejilion.sh/"
)

var kpanelCatalogPattern = regexp.MustCompile(`(?s)window\.__APPS__\s*=\s*(\{.*?\});\s*</script>`)

type onePanelAppItem struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Icon        string   `json:"icon"`
	Tags        []string `json:"tags"`
	Properties  struct {
		Key         string   `json:"key"`
		Name        string   `json:"name"`
		ShortDescZh string   `json:"shortDescZh"`
		ShortDescEn string   `json:"shortDescEn"`
		Website     string   `json:"website"`
		Github      string   `json:"github"`
		Tags        []string `json:"tags"`
	} `json:"additionalProperties"`
}

type kPanelCatalogApp struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Slug    string `json:"slug"`
	Token   string `json:"token"`
	NameZh  string `json:"name_zh"`
	NameEn  string `json:"name_en"`
	DescZh  string `json:"desc_zh"`
	DescEn  string `json:"desc_en"`
	Cat     string `json:"cat"`
	URL     string `json:"url"`
	Icon    string `json:"icon"`
	Command string `json:"cmd"`
}

func appstoreSources() map[string]bool {
	raw := strings.TrimSpace(os.Getenv("CPANEL_APPSTORE_SOURCES"))
	if raw == "" {
		raw = "docker,1panel,kpanel"
	}
	out := map[string]bool{}
	for _, s := range strings.Split(raw, ",") {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" {
			out[s] = true
		}
	}
	return out
}

func onePanelStoreURL() string {
	if v := strings.TrimSpace(os.Getenv("CPANEL_1PANEL_STORE_URL")); v != "" {
		return v
	}
	return onePanelDefaultURL
}

func kPanelStoreURL() string {
	if v := strings.TrimSpace(os.Getenv("CPANEL_KPANEL_STORE_URL")); v != "" {
		return v
	}
	return kPanelDefaultURL
}

func trimDescription(s string, max int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if max > 0 {
		if r := []rune(s); len(r) > max {
			s = string(r[:max]) + "…"
		}
	}
	return s
}

func categoryFromTags(tags []string, text string) string {
	joined := strings.ToLower(strings.Join(tags, " ") + " " + text)
	switch {
	case strings.Contains(joined, "database") || strings.Contains(joined, "数据库") || strings.Contains(joined, "mysql") || strings.Contains(joined, "postgres") || strings.Contains(joined, "mongo") || strings.Contains(joined, "redis"):
		if strings.Contains(joined, "redis") || strings.Contains(joined, "memcache") || strings.Contains(joined, "cache") || strings.Contains(joined, "缓存") {
			return "缓存"
		}
		return "数据库"
	case strings.Contains(joined, "web") || strings.Contains(joined, "网站") || strings.Contains(joined, "nginx"):
		return "Web"
	case strings.Contains(joined, "storage") || strings.Contains(joined, "存储") || strings.Contains(joined, "file") || strings.Contains(joined, "文件"):
		return "存储"
	case strings.Contains(joined, "media") || strings.Contains(joined, "媒体") || strings.Contains(joined, "影音") || strings.Contains(joined, "video") || strings.Contains(joined, "audio"):
		return "媒体"
	case strings.Contains(joined, "security") || strings.Contains(joined, "安全") || strings.Contains(joined, "network") || strings.Contains(joined, "网络"):
		return "网络/安全"
	case strings.Contains(joined, "ai") || strings.Contains(joined, "llm") || strings.Contains(joined, "大模型"):
		return "AI"
	case strings.Contains(joined, "monitor") || strings.Contains(joined, "监控"):
		return "监控"
	default:
		return "工具"
	}
}

func (a *Agent) fetchOnePanelCatalog(client *http.Client) ([]AppDef, map[string]string, error) {
	rawURL := onePanelStoreURL()
	if err := a.checkSyncURL(rawURL); err != nil {
		return nil, nil, fmt.Errorf("1Panel 商店地址无效: %v", err)
	}
	resp, err := client.Get(rawURL)
	if err != nil {
		return nil, nil, fmt.Errorf("获取 1Panel 商店失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("1Panel 商店 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return nil, nil, err
	}
	jsonBytes := body
	if len(body) >= 4 && bytes.Equal(body[:4], []byte{'P', 'K', '\x03', '\x04'}) {
		zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		if err != nil {
			return nil, nil, fmt.Errorf("解析 1Panel 商店压缩包失败: %v", err)
		}
		found := false
		for _, f := range zr.File {
			if strings.EqualFold(f.Name, "1panel.json") || strings.HasSuffix(strings.ToLower(f.Name), "/1panel.json") {
				rc, err := f.Open()
				if err != nil {
					return nil, nil, err
				}
				jsonBytes, err = io.ReadAll(io.LimitReader(rc, 20<<20))
				rc.Close()
				if err != nil {
					return nil, nil, err
				}
				found = true
				break
			}
		}
		if !found {
			return nil, nil, fmt.Errorf("1Panel 商店压缩包内未找到 1panel.json")
		}
	}
	var payload struct {
		Apps []onePanelAppItem `json:"apps"`
	}
	if err := json.Unmarshal(jsonBytes, &payload); err != nil {
		return nil, nil, fmt.Errorf("解析 1Panel 商店失败: %v", err)
	}
	base, _ := url.Parse(rawURL)
	defs := make([]AppDef, 0, len(payload.Apps))
	icons := map[string]string{}
	seen := map[string]bool{}
	for _, item := range payload.Apps {
		if len(defs) >= 600 {
			break
		}
		rawName := firstNonEmpty(item.Properties.Key, item.ID, item.Name)
		name := safeAppName(rawName)
		if name == "" || seen[name] {
			continue
		}
		title := firstNonEmpty(item.Properties.Name, item.Name, item.Title, rawName)
		desc := firstNonEmpty(item.Properties.ShortDescZh, item.Description, item.Properties.ShortDescEn, item.Title)
		if desc == "" {
			desc = "1Panel 应用商店 · " + title
		}
		tags := append([]string{"1Panel 商店"}, item.Tags...)
		if len(tags) > 6 {
			tags = tags[:6]
		}
		def := AppDef{
			Name: name, Title: title,
			Category: categoryFromTags(append(append([]string{}, item.Tags...), item.Properties.Tags...), title+" "+desc),
			Version:  "1Panel", Description: trimDescription(desc, 220),
			Image:    "1panel/" + name + ":latest",
			Tags:     dedupeStrings(tags),
			Homepage: firstNonEmpty(item.Properties.Website, item.Properties.Github),
		}
		seen[name] = true
		defs = append(defs, def)
		if icon := strings.TrimSpace(item.Icon); icon != "" {
			if u, err := url.Parse(icon); err == nil {
				if !u.IsAbs() && base != nil {
					u = base.ResolveReference(u)
				}
				if u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")) {
					icons[name] = u.String()
				}
			}
		}
	}
	return defs, icons, nil
}

func (a *Agent) fetchKPanelCatalog(client *http.Client) ([]AppDef, map[string]string, error) {
	rawURL := kPanelStoreURL()
	if err := a.checkSyncURL(rawURL); err != nil {
		return nil, nil, fmt.Errorf("kPanel 商店地址无效: %v", err)
	}
	resp, err := client.Get(rawURL)
	if err != nil {
		return nil, nil, fmt.Errorf("获取 kPanel 商店失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("kPanel 商店 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 6<<20))
	if err != nil {
		return nil, nil, err
	}
	m := kpanelCatalogPattern.FindSubmatch(body)
	if len(m) < 2 {
		return nil, nil, fmt.Errorf("kPanel 商店目录格式无效")
	}
	var payload struct {
		Apps []kPanelCatalogApp `json:"apps"`
	}
	if err := json.Unmarshal(m[1], &payload); err != nil {
		return nil, nil, fmt.Errorf("解析 kPanel 商店失败: %v", err)
	}
	base, _ := url.Parse(rawURL)
	catMap := map[string]string{
		"ops": "工具", "ai": "AI", "storage": "存储", "media": "媒体",
		"netsec": "网络/安全", "devprod": "开发", "commtools": "通讯/工具",
	}
	defs := make([]AppDef, 0, len(payload.Apps))
	icons := map[string]string{}
	seen := map[string]bool{}
	for _, item := range payload.Apps {
		if len(defs) >= 600 {
			break
		}
		name := safeAppName(firstNonEmpty(item.Slug, item.Token, item.ID))
		if name == "" || seen[name] {
			continue
		}
		title := firstNonEmpty(item.NameZh, item.NameEn, item.Slug, item.Token, name)
		desc := firstNonEmpty(item.DescZh, item.DescEn)
		if desc == "" {
			desc = "kPanel 应用市场 · " + title
		}
		cat := catMap[strings.ToLower(strings.TrimSpace(item.Cat))]
		if cat == "" {
			cat = categoryFromTags(nil, title+" "+desc)
		}
		tags := []string{"kPanel 商店", "cyjh.sh"}
		if item.Source == "builtin" {
			tags = append(tags, "内置")
		} else if item.Source == "thirdparty" {
			tags = append(tags, "第三方")
		}
		if token := strings.TrimSpace(item.Token); token != "" {
			tags = append(tags, "cyjh.sh · "+token)
		}
		if desc == "" {
			desc = "cyjh.sh 应用 · " + title
		}
		def := AppDef{
			Name: name, Title: title, Category: cat, Version: "kPanel",
			Description: trimDescription(desc, 220),
			Image:       "kpanel/" + name + ":latest",
			Tags:        tags, Homepage: strings.TrimSpace(item.URL),
		}
		seen[name] = true
		defs = append(defs, def)
		if icon := strings.TrimSpace(item.Icon); icon != "" {
			if u, err := url.Parse(icon); err == nil {
				if !u.IsAbs() && base != nil {
					u = base.ResolveReference(u)
				}
				if u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")) {
					icons[name] = u.String()
				}
			}
		}
	}
	return defs, icons, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
