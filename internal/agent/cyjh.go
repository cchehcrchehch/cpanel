package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"cpanel/internal/execx"
)

const (
	cyjhHistoryKey = "agent.cyjh_history"
	cyjhMaxHistory = 20
)

var (
	cyjhPkgPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+._-]{0,63}$`)
	cyjhActions    = []map[string]any{
		{"id": "system_info", "label": "系统信息查询", "group": "查询", "args": ""},
		{"id": "bbr_status", "label": "BBR 状态", "group": "查询", "args": ""},
		{"id": "bbr_on", "label": "开启 BBR", "group": "网络", "args": ""},
		{"id": "bbr_off", "label": "关闭 BBR", "group": "网络", "args": ""},
		{"id": "open_port", "label": "开放端口", "group": "网络", "args": "端口（空格分隔）"},
		{"id": "close_port", "label": "关闭端口", "group": "网络", "args": "端口（空格分隔）"},
		{"id": "mirror", "label": "更换软件源", "group": "系统", "args": "aliyun|tuna|ustc"},
		{"id": "update_system", "label": "更新系统", "group": "系统", "args": ""},
		{"id": "clean_system", "label": "系统清理", "group": "系统", "args": ""},
		{"id": "add_swap", "label": "设置虚拟内存", "group": "系统", "args": "大小（MB）"},
		{"id": "pkg_install", "label": "安装软件包", "group": "软件包", "args": "包名（空格分隔）"},
		{"id": "pkg_remove", "label": "卸载软件包", "group": "软件包", "args": "包名（空格分隔）"},
		{"id": "service", "label": "服务管理", "group": "服务", "args": "动作 服务名"},
		{"id": "install_docker", "label": "安装 Docker", "group": "Docker", "args": ""},
	}
)

type cyjhRunRecord struct {
	Time       string   `json:"time"`
	Action     string   `json:"action"`
	Args       []string `json:"args,omitempty"`
	OK         bool     `json:"ok"`
	DurationMs int64    `json:"durationMs"`
	OutputTail string   `json:"outputTail,omitempty"`
}

func (a *Agent) findCyjhScript() string {
	var candidates []string
	if p := strings.TrimSpace(os.Getenv("CPANEL_CYJH_SCRIPT")); p != "" {
		candidates = append(candidates, p)
	}
	if a.cfg != nil {
		candidates = append(candidates,
			filepath.Join(a.cfg.DataDir, "cyjh.sh"),
			"/opt/cyjh.sh",
			"/usr/local/bin/cyjh.sh",
			"/usr/local/share/cpanel/cyjh.sh",
			"/root/cyjh.sh",
		)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "cyjh.sh"), filepath.Join(dir, "..", "sh", "cyjh.sh"))
	}
	candidates = append(candidates, "sh/cyjh.sh", "../sh/cyjh.sh", "../../sh/cyjh.sh")
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			if abs, err := filepath.Abs(p); err == nil {
				return abs
			}
			return p
		}
	}
	return ""
}

func cyjhTimeout(action string) time.Duration {
	switch action {
	case "update_system", "clean_system", "pkg_install", "pkg_remove", "install_docker", "mirror":
		return 600 * time.Second
	case "add_swap", "service":
		return 120 * time.Second
	}
	return 60 * time.Second
}

func validateCyjhArgs(action string, args []string) (string, []string, error) {
	clean := make([]string, 0, len(args))
	for _, a := range args {
		a = strings.TrimSpace(a)
		if a == "" || len(a) > 128 || strings.ContainsAny(a, "\r\n\x00") {
			return "", nil, badRequest("参数无效")
		}
		clean = append(clean, a)
	}
	if len(clean) > 32 {
		return "", nil, badRequest("参数过多")
	}
	noArgs := func() error {
		if len(clean) != 0 {
			return badRequest("该动作不接受参数")
		}
		return nil
	}
	switch action {
	case "system_info", "update_system", "clean_system", "bbr_status", "bbr_on", "bbr_off", "install_docker":
		if err := noArgs(); err != nil {
			return "", nil, err
		}
		return action, clean, nil
	case "add_swap":
		if len(clean) != 1 {
			return "", nil, badRequest("add_swap 需要一个 MB 数值")
		}
		n, err := strconv.Atoi(clean[0])
		if err != nil || n < 128 || n > 65536 {
			return "", nil, badRequest("虚拟内存大小需在 128-65536 MB 之间")
		}
		return action, []string{strconv.Itoa(n)}, nil
	case "open_port", "close_port":
		if len(clean) == 0 {
			return "", nil, badRequest("至少需要一个端口")
		}
		ports := make([]string, 0, len(clean))
		for _, p := range clean {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return "", nil, badRequest("端口无效: %s", p)
			}
			ports = append(ports, strconv.Itoa(n))
		}
		return action, ports, nil
	case "pkg_install", "pkg_remove":
		if len(clean) == 0 {
			return "", nil, badRequest("至少需要一个软件包名")
		}
		for _, p := range clean {
			if !cyjhPkgPattern.MatchString(p) {
				return "", nil, badRequest("软件包名无效: %s", p)
			}
		}
		return action, clean, nil
	case "mirror":
		if len(clean) != 1 {
			return "", nil, badRequest("mirror 需要 aliyun / tuna / ustc")
		}
		switch clean[0] {
		case "aliyun", "tuna", "ustc":
			return action, clean, nil
		}
		return "", nil, badRequest("镜像源只能是 aliyun / tuna / ustc")
	case "service":
		if len(clean) != 2 {
			return "", nil, badRequest("service 需要动作与服务名")
		}
		switch clean[0] {
		case "start", "stop", "restart", "status", "enable", "disable":
		default:
			return "", nil, badRequest("服务动作只能是 start/stop/restart/status/enable/disable")
		}
		if !serviceNamePattern.MatchString(clean[1]) {
			return "", nil, badRequest("服务名无效")
		}
		return action, clean, nil
	}
	return "", nil, badRequest("不支持的动作: %s", action)
}

func (a *Agent) cyjhHistory() []cyjhRunRecord {
	list := []cyjhRunRecord{}
	_ = a.store.Get(cyjhHistoryKey, &list)
	return list
}

func (a *Agent) cyjhInfo() map[string]any {
	script := a.findCyjhScript()
	available := script != "" && execx.Available("bash")
	a.cyjhMu.Lock()
	history := a.cyjhHistory()
	a.cyjhMu.Unlock()
	return map[string]any{"available": available, "scriptPath": script, "actions": cyjhActions, "history": history, "bashAvailable": execx.Available("bash")}
}

func (a *Agent) runCyjh(action string, args []string) (map[string]any, error) {
	script := a.findCyjhScript()
	if script == "" {
		return nil, badRequest("未找到 cyjh.sh 脚本，可通过 CPANEL_CYJH_SCRIPT 指定路径")
	}
	if !execx.Available("bash") {
		return nil, badRequest("bash is not available on this host")
	}
	action, cleanArgs, err := validateCyjhArgs(action, args)
	if err != nil {
		return nil, err
	}
	argv := append([]string{script, "--api", action}, cleanArgs...)
	start := time.Now()
	out, runErr := execx.Run(cyjhTimeout(action), "", "bash", argv...)
	dur := time.Since(start).Milliseconds()
	if len(out) > 262144 {
		out = out[:262144] + "\n…（输出已截断）"
	}
	tail := out
	if len(tail) > 2000 {
		tail = tail[len(tail)-2000:]
	}
	rec := cyjhRunRecord{Time: time.Now().Format("2006-01-02 15:04:05"), Action: action, Args: cleanArgs, OK: runErr == nil, DurationMs: dur, OutputTail: tail}
	a.cyjhMu.Lock()
	hist := a.cyjhHistory()
	hist = append(hist, rec)
	if len(hist) > cyjhMaxHistory {
		hist = hist[len(hist)-cyjhMaxHistory:]
	}
	_ = a.store.Set(cyjhHistoryKey, hist)
	a.cyjhMu.Unlock()
	res := map[string]any{"action": action, "args": cleanArgs, "output": out, "ok": runErr == nil, "durationMs": dur}
	if runErr != nil {
		msg := runErr.Error()
		if out != "" {
			msg = out + "\n" + msg
		}
		res["error"] = msg
	}
	return res, nil
}
