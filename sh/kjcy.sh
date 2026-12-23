#!/usr/bin/env bash
# ============================================================
# kjcy.sh —— 科技创元 / CPanel 轻量运维脚本
# 版本：0.0.1（小版本迭代，不做 1.0）
# 功能：
#   1) 查看系统信息
#   2) 更新系统（发行版全量升级）
#   3) 更新系统软件包（常规软件包升级）
#   4) 安装 Docker（自动配置国内 Docker 镜像源）
#   5) 安装 CPanel 面板
#   6) 安装组网工具服务端（Meshlink 组网工具）
#   7) 安装 c 快捷命令（终端输入 c 调出本脚本）
# 用法：
#   bash kjcy.sh                # 交互菜单
#   bash kjcy.sh info           # 查看系统信息
#   bash kjcy.sh update-system  # 更新系统
#   bash kjcy.sh update-pkgs    # 更新系统软件包
#   bash kjcy.sh install-docker  # 安装 Docker 并配置国内镜像源
#   bash kjcy.sh install-cpanel # 安装 CPanel 面板
#   bash kjcy.sh install-meshlink-server # 安装组网工具服务端（Meshlink）
#   bash kjcy.sh install-c  # 安装终端快捷命令 c（之后输入 c 即可调出菜单）
#   bash kjcy.sh version        # 查看版本
# ============================================================
set -uo pipefail

KJCY_VERSION="0.0.3"
CPANEL_REPO="${KJCY_CPANEL_REPO:-https://gitee.com/Sddccce/cpanel.git}"
CPANEL_DIR="${KJCY_CPANEL_DIR:-/opt/cpanel}"
MESHLINK_REPO="${KJCY_MESHLINK_REPO:-https://gitee.com/Sddccce/meshlink.git}"
MESHLINK_DIR="${KJCY_MESHLINK_DIR:-/opt/meshlink}"
MESHLINK_NETWORK="${KJCY_MESHLINK_NETWORK:-kjcy}"
MESHLINK_SECRET="${KJCY_MESHLINK_SECRET:-}"

c_green() { printf "\033[32m%s\033[0m\n" "$*"; }
c_red()   { printf "\033[31m%s\033[0m\n" "$*"; }
c_yellow(){ printf "\033[33m%s\033[0m\n" "$*"; }
title()   { printf "\n===== %s =====\n" "$*"; }

need_root() {
  if [ "$(id -u)" != "0" ]; then
    c_red "请使用 root 运行本脚本"
    exit 1
  fi
}

pkg_manager() {
  for m in apt-get dnf yum apk; do
    command -v "$m" >/dev/null 2>&1 && { echo "$m"; return; }
  done
  echo ""
}

confirm() {
  local prompt="$1"
  read -r -p "$prompt [y/N]: " ans
  case "$ans" in y|Y|yes|YES) return 0 ;; *) return 1 ;; esac
}

# ---------- 1) 查看系统信息 ----------
cmd_info() {
  title "系统信息"
  local os_name kernel arch hostname uptime_t cpu_model mem_total mem_used disk_root ip_pub
  os_name=$(. /etc/os-release 2>/dev/null && echo "${PRETTY_NAME:-unknown}")
  kernel=$(uname -r)
  arch=$(uname -m)
  hostname=$(hostname)
  uptime_t=$(uptime -p 2>/dev/null || uptime 2>/dev/null || awk '{printf "已运行 %.1f 小时", $1/3600}' /proc/uptime 2>/dev/null)
  cpu_model=$(grep -m1 'model name' /proc/cpuinfo 2>/dev/null | cut -d: -f2- | sed 's/^ *//')
  [ -z "$cpu_model" ] && cpu_model=$(lscpu 2>/dev/null | awk -F: '/Model name/{gsub(/^ +/,"",$2);print $2;exit}')
  [ -z "$cpu_model" ] && cpu_model="未知"
  mem_total=$(free -h 2>/dev/null | awk '/^Mem:/{print $2}')
  mem_used=$(free -h 2>/dev/null | awk '/^Mem:/{print $3}')
  if [ -z "${mem_total:-}" ] && [ -r /proc/meminfo ]; then
    _mt=$(awk "/MemTotal/{print \$2}" /proc/meminfo)
    _ma=$(awk "/MemAvailable/{print \$2}" /proc/meminfo)
    if [ -n "$_mt" ] && [ -n "$_ma" ]; then
      mem_total=$(awk -v k="$_mt" "BEGIN{printf \"%.1fGiB\", k/1048576}")
      mem_used=$(awk -v t="$_mt" -v a="$_ma" "BEGIN{printf \"%.1fGiB\", (t-a)/1048576}")
    fi
  fi
  disk_root=$(df -h / 2>/dev/null | awk 'NR==2{print $2"（已用 "$3"，可用 "$4"，"$5"）"}')
  ip_pub=$(curl -s -m 5 http://100.100.100.200/latest/meta-data/eipv4 2>/dev/null || curl -s -m 5 ifconfig.me 2>/dev/null || echo "未知")

  echo "主机名     : $hostname"
  echo "操作系统   : $os_name"
  echo "内核版本   : $kernel"
  echo "系统架构   : $arch"
  echo "CPU        : $cpu_model"
  echo "内存       : 已用 $mem_used / 共 $mem_total"
  echo "根分区磁盘 : $disk_root"
  echo "运行时间   : $uptime_t"
  echo "公网 IP    : $ip_pub"
  echo "kjcy.sh    : v$KJCY_VERSION"
  echo "CPanel 状态: $([ -e "$CPANEL_DIR" ] && echo "目录已存在($CPANEL_DIR)" || echo "未安装")"
}

# ---------- 2) 更新系统 ----------
cmd_update_system() {
  need_root
  title "更新系统（发行版全量升级）"
  local pm; pm=$(pkg_manager)
  case "$pm" in
    apt-get)
      confirm "将执行 apt update && apt full-upgrade && apt autoremove，是否继续？" || return 0
      DEBIAN_FRONTEND=noninteractive apt-get update -y || return 1
      DEBIAN_FRONTEND=noninteractive apt-get full-upgrade -y || return 1
      DEBIAN_FRONTEND=noninteractive apt-get autoremove -y || true
      ;;
    dnf) confirm "将执行 dnf update -y，是否继续？" || return 0; dnf update -y ;;
    yum) confirm "将执行 yum update -y，是否继续？" || return 0; yum update -y ;;
    apk) confirm "将执行 apk upgrade，是否继续？" || return 0; apk update && apk upgrade ;;
    *) c_red "未识别的包管理器，无法更新系统"; return 1 ;;
  esac
  c_green "系统更新完成"
}

# ---------- 3) 更新系统软件包 ----------
cmd_update_pkgs() {
  need_root
  title "更新系统软件包（常规升级）"
  local pm; pm=$(pkg_manager)
  case "$pm" in
    apt-get)
      confirm "将执行 apt update && apt upgrade，是否继续？" || return 0
      DEBIAN_FRONTEND=noninteractive apt-get update -y || return 1
      DEBIAN_FRONTEND=noninteractive apt-get upgrade -y || return 1
      ;;
    dnf) confirm "将执行 dnf upgrade -y，是否继续？" || return 0; dnf upgrade -y ;;
    yum) confirm "将执行 yum update -y，是否继续？" || return 0; yum update -y ;;
    apk) confirm "将执行 apk update && apk upgrade，是否继续？" || return 0; apk update && apk upgrade ;;
    *) c_red "未识别的包管理器，无法更新软件包"; return 1 ;;
  esac
  c_green "软件包更新完成"
}


# ---------- 4) 安装 Docker（国内镜像源） ----------
cmd_install_docker() {
  need_root
  title "安装 Docker（自动配置国内镜像源）"
  local pm; pm=$(pkg_manager)
  if ! command -v docker >/dev/null 2>&1; then
    confirm "未检测到 Docker，是否现在安装？" || return 0
    case "$pm" in
      apt-get)
        apt-get update -y || return 1
        DEBIAN_FRONTEND=noninteractive apt-get install -y ca-certificates curl gnupg docker.io docker-compose-v2 >/dev/null 2>&1 || \
        DEBIAN_FRONTEND=noninteractive apt-get install -y docker.io || return 1
        ;;
      dnf) dnf install -y docker docker-compose-plugin || dnf install -y docker || return 1 ;;
      yum) yum install -y docker docker-compose-plugin || yum install -y docker || return 1 ;;
      apk) apk add docker docker-cli-compose || apk add docker || return 1 ;;
      *) c_red "未识别的包管理器，请手动安装 Docker"; return 1 ;;
    esac
  else
    c_yellow "检测到 Docker 已安装：$(docker --version 2>/dev/null)"
  fi
  systemctl enable --now docker >/dev/null 2>&1 || true

  mkdir -p /etc/docker
  [ -f /etc/docker/daemon.json ] && cp -a /etc/docker/daemon.json "/etc/docker/daemon.json.bak.$(date +%Y%m%d%H%M%S)"
  cat > /etc/docker/daemon.json <<'EOF'
{
  "registry-mirrors": [
    "https://docker.1ms.run",
    "https://docker.m.daocloud.io",
    "https://docker.1panel.live",
    "https://dockerproxy.net",
    "https://docker.xuanyuan.me"
  ],
  "log-driver": "json-file",
  "log-opts": {"max-size": "10m", "max-file": "3"},
  "live-restore": true,
  "userland-proxy": false
}
EOF
  systemctl daemon-reload
  systemctl restart docker || { c_red "Docker 重启失败，请检查 /etc/docker/daemon.json"; return 1; }
  sleep 1
  c_green "Docker 已安装并配置国内镜像源："
  docker info --format '{{range .RegistryConfig.Mirrors}}  - {{.}}{{"\n"}}{{end}}' 2>/dev/null || true
  echo "常用命令：docker ps / docker pull <镜像> / docker compose up -d"
}

# ---------- 5) 安装 CPanel 面板 ----------
cmd_install_cpanel() {
  need_root
  title "安装 CPanel 面板"
  if [ -f "$CPANEL_DIR/install.sh" ] && [ "${KJCY_FORCE_CLONE:-0}" != "1" ]; then
    c_yellow "检测到已存在 $CPANEL_DIR/install.sh，直接执行安装"
  else
    if ! command -v git >/dev/null 2>&1; then
      local pm; pm=$(pkg_manager)
      confirm "未安装 git，是否自动安装？" || return 1
      case "$pm" in
        apt-get) apt-get update -y && apt-get install -y git ;;
        dnf|yum) "$pm" install -y git ;;
        apk) apk add git ;;
        *) c_red "请手动安装 git"; return 1 ;;
      esac
    fi
    confirm "将克隆 CPanel 仓库到 $CPANEL_DIR，是否继续？" || return 0
    mkdir -p "$(dirname "$CPANEL_DIR")"
    if [ -d "$CPANEL_DIR/.git" ]; then
      git -C "$CPANEL_DIR" pull --ff-only || return 1
    else
      git clone --depth 1 "$CPANEL_REPO" "$CPANEL_DIR" || return 1
    fi
  fi

  if [ -f "$CPANEL_DIR/install.sh" ]; then
    bash "$CPANEL_DIR/install.sh" || { c_red "CPanel install.sh 执行失败"; return 1; }
    c_green "CPanel 安装流程已执行完成"
  elif [ -f "$CPANEL_DIR/deploy/install.sh" ]; then
    bash "$CPANEL_DIR/deploy/install.sh" || { c_red "CPanel deploy/install.sh 执行失败"; return 1; }
    c_green "CPanel 安装流程已执行完成"
  else
    c_yellow "仓库已克隆到 $CPANEL_DIR，但未找到 install.sh / deploy/install.sh"
    echo "请查看 $CPANEL_DIR/README.md 按项目说明启动，或后续版本补充一键安装逻辑。"
    return 0
  fi
}


# ---------- 6) 安装组网工具服务端（Meshlink） ----------
cmd_install_meshlink_server() {
  need_root
  title "安装组网工具服务端（Meshlink 组网工具 Server）"

  if [ ! -x /usr/local/bin/meshlink ]; then
    local bin=""
    if [ -x "$MESHLINK_DIR/meshlink" ]; then
      bin="$MESHLINK_DIR/meshlink"
    else
      if ! command -v git >/dev/null 2>&1; then
        local pm; pm=$(pkg_manager)
        confirm "未安装 git，是否自动安装？" || return 1
        case "$pm" in
          apt-get) apt-get update -y && apt-get install -y git ;;
          dnf|yum) "$pm" install -y git ;;
          apk) apk add git ;;
          *) c_red "请手动安装 git"; return 1 ;;
        esac
      fi
      confirm "将克隆 Meshlink 仓库到 $MESHLINK_DIR，是否继续？" || return 0
      mkdir -p "$(dirname "$MESHLINK_DIR")"
      if [ -d "$MESHLINK_DIR/.git" ]; then
        git -C "$MESHLINK_DIR" pull --ff-only || true
      else
        git clone --depth 1 "$MESHLINK_REPO" "$MESHLINK_DIR" || { c_red "克隆失败：$MESHLINK_REPO"; return 1; }
      fi
      if [ -x "$MESHLINK_DIR/dist/meshlink-linux-amd64" ] && [ "$(uname -m)" = "x86_64" ]; then
        bin="$MESHLINK_DIR/dist/meshlink-linux-amd64"
      elif [ -x "$MESHLINK_DIR/dist/meshlink-linux-arm64" ] && [ "$(uname -m)" = "aarch64" ]; then
        bin="$MESHLINK_DIR/dist/meshlink-linux-arm64"
      elif [ -x "$MESHLINK_DIR/meshlink" ]; then
        bin="$MESHLINK_DIR/meshlink"
      elif command -v go >/dev/null 2>&1; then
        c_yellow "未找到现成二进制，使用 Go 现场编译..."
        (cd "$MESHLINK_DIR" && go build -o meshlink ./cmd/meshlink) || { c_red "编译失败"; return 1; }
        bin="$MESHLINK_DIR/meshlink"
      fi
    fi
    if [ -z "$bin" ] || [ ! -x "$bin" ]; then
      c_red "未找到可用的 Meshlink 二进制（$MESHLINK_DIR）"
      return 1
    fi
    install -m 0755 "$bin" /usr/local/bin/meshlink
    c_green "Meshlink 已安装到 /usr/local/bin/meshlink"
  else
    c_yellow "检测到 /usr/local/bin/meshlink 已存在，跳过安装"
  fi

  mkdir -p /etc/meshlink
  cat > /etc/meshlink/server.env <<EOF
MESHLINK_NETWORK=$MESHLINK_NETWORK
MESHLINK_SECRET=$MESHLINK_SECRET
MESHLINK_PORT=7800
EOF
  chmod 600 /etc/meshlink/server.env

  cat > /etc/systemd/system/meshlink-server.service <<'EOF'
[Unit]
Description=Meshlink Server (Signaling + Relay)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=/etc/meshlink/server.env
ExecStart=/usr/local/bin/meshlink -mode server -name relay -listen :${MESHLINK_PORT:-7800} -network ${MESHLINK_NETWORK} -network-secret ${MESHLINK_SECRET}
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload
  systemctl enable meshlink-server >/dev/null 2>&1 || true
  systemctl restart meshlink-server || { c_red "Meshlink Server 启动失败"; journalctl -u meshlink-server -n 10 --no-pager; return 1; }
  sleep 1
  if systemctl is-active meshlink-server >/dev/null 2>&1; then
    c_green "Meshlink Server 已启动（TCP/UDP 7800，网络名：$MESHLINK_NETWORK）"
    echo "提示：请在防火墙/安全组放行 7800 的 TCP 与 UDP；建议设置 KJCY_MESHLINK_SECRET 网络密钥。"
  else
    c_red "Meshlink Server 未运行"
    return 1
  fi
}


# ---------- 7) 安装 c 快捷命令 ----------
cmd_install_c() {
  need_root
  title "安装 c 快捷命令"
  local self_dir="/usr/local/share/kjcy"
  local self_path="$self_dir/kjcy.sh"
  local bin_dir="/usr/local/bin"
  mkdir -p "$self_dir" "$bin_dir"
  cp -f "$0" "$self_path" 2>/dev/null || cp -f /root/kjcy.sh "$self_path"
  chmod 755 "$self_path"
  cat > "$bin_dir/c" <<'EOF'
#!/usr/bin/env bash
exec bash /usr/local/share/kjcy/kjcy.sh "$@"
EOF
  chmod 755 "$bin_dir/c"
  c_green "已安装快捷命令：c"
  echo "现在在任意终端输入 c 即可调出 kjcy.sh 菜单；也支持 c info / c update-pkgs 等子命令。"
}

auto_install_c() {
  if [ "${KJCY_SKIP_C_INSTALL:-0}" = "1" ]; then return 0; fi
  if [ "$(id -u)" != "0" ]; then return 0; fi
  if [ -x /usr/local/bin/c ] && [ -f /usr/local/share/kjcy/kjcy.sh ]; then return 0; fi
  mkdir -p /usr/local/share/kjcy /usr/local/bin 2>/dev/null || return 0
  cp -f "$0" /usr/local/share/kjcy/kjcy.sh 2>/dev/null && chmod 755 /usr/local/share/kjcy/kjcy.sh || return 0
  cat > /usr/local/bin/c <<'EOF'
#!/usr/bin/env bash
exec bash /usr/local/share/kjcy/kjcy.sh "$@"
EOF
  chmod 755 /usr/local/bin/c 2>/dev/null || true
}

usage() {
  cat <<EOF
kjcy.sh v$KJCY_VERSION
用法：bash $0 <命令>
命令：
  info            查看系统信息
  update-system   更新系统（发行版全量升级）
  update-pkgs     更新系统软件包
  install-docker  安装 Docker（自动配置国内镜像源）
  install-cpanel  安装 CPanel 面板
  install-meshlink-server  安装组网工具服务端（Meshlink 组网工具）
  install-c       安装 c 快捷命令（输入 c 调出脚本）
  menu            交互菜单（默认）
  version         查看脚本版本
EOF
}

menu() {
  while true; do
    cat <<EOF

========================================
  kjcy.sh  v$KJCY_VERSION  （科技创元运维脚本）
========================================
  1) 查看系统信息
  2) 更新系统
  3) 更新系统软件包
  4) 安装 Docker（国内镜像源）
  5) 安装 CPanel 面板
  6) 安装组网工具服务端（Meshlink 组网工具）
  7) 安装 c 快捷命令
  0) 退出
EOF
    read -r -p "请选择功能: " choice
    case "$choice" in
      1) cmd_info ;;
      2) cmd_update_system ;;
      3) cmd_update_pkgs ;;
      4) cmd_install_docker ;;
      5) cmd_install_cpanel ;;
      6) cmd_install_meshlink_server ;;
      7) cmd_install_c ;;
      0|q|Q) echo "退出"; break ;;
      *) c_red "无效选项：$choice" ;;
    esac
    echo
    read -r -p "按回车返回主菜单..." _
  done
}

auto_install_c

case "${1:-menu}" in
  info) cmd_info ;;
  update-system) cmd_update_system ;;
  update-pkgs) cmd_update_pkgs ;;
  install-docker) cmd_install_docker ;;
  install-cpanel) cmd_install_cpanel ;;
  install-meshlink-server) cmd_install_meshlink_server ;;
  install-c) cmd_install_c ;;
  menu) menu ;;
  version|-v|--version) echo "kjcy.sh v$KJCY_VERSION" ;;
  help|-h|--help) usage ;;
  *) usage ;;
esac
