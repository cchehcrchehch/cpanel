#!/bin/bash

if [ "$(id -u)" -ne 0 ]; then
    echo "请使用 root 权限运行本脚本" >&2
    exit 1
fi

trim() {
    printf '%s' "$1" | tr -d '[:space:]'
}

gl_hui='\e[37m'
gl_hong='\033[31m'
gl_lv='\033[32m'
gl_huang='\033[33m'
gl_lan='\033[34m'
gl_bai='\033[0m'
gl_zi='\033[35m'
gl_kjlan='\033[96m'
CJ_VERSION="0.9.3"

info() { printf "${gl_lan}[信息]${gl_bai} %s\n" "$*"; }
ok()   { printf "${gl_lv}[完成]${gl_bai} %s\n" "$*"; }
warn() { printf "${gl_huang}[警告]${gl_bai} %s\n" "$*"; }
err()  { printf "${gl_hong}[错误]${gl_bai} %s\n" "$*" >&2; }
ask_yes() {
    local ans
    read -r -p "${gl_huang}$1${gl_bai} (y/N): " ans
    ans=$(trim "$ans")
    [ "$ans" = "y" ] || [ "$ans" = "Y" ]
}
break_end() {
    [ -t 0 ] || return 0
    echo
    read -r -p "按回车键继续..." _
}
local_ip() { hostname -I 2>/dev/null | awk '{print $1}'; }

fix_dpkg() {
    pkill -9 -f 'apt|dpkg' 2>/dev/null
    rm -f /var/lib/dpkg/lock-frontend /var/lib/dpkg/lock
    DEBIAN_FRONTEND=noninteractive dpkg --configure -a
}

pkg_install() {
    if [ $# -eq 0 ]; then
        echo "未提供软件包参数!"
        return 1
    fi
    for package in "$@"; do
        if command -v "$package" >/dev/null 2>&1; then
            echo "$package 已安装"
            continue
        fi
        echo "正在安装 $package ..."
        if command -v dnf >/dev/null 2>&1; then
            dnf install -y "$package"
        elif command -v yum >/dev/null 2>&1; then
            yum install -y "$package"
        elif command -v apt-get >/dev/null 2>&1; then
            DEBIAN_FRONTEND=noninteractive apt-get update -y
            DEBIAN_FRONTEND=noninteractive apt-get install -y "$package"
        elif command -v apk >/dev/null 2>&1; then
            apk add "$package"
        elif command -v pacman >/dev/null 2>&1; then
            pacman -S --noconfirm "$package"
        elif command -v zypper >/dev/null 2>&1; then
            zypper install -y "$package"
        elif command -v opkg >/dev/null 2>&1; then
            opkg install "$package"
        elif command -v pkg >/dev/null 2>&1; then
            pkg install -y "$package"
        else
            echo "未知的包管理器!"
            return 1
        fi
    done
}

pkg_remove() {
    if [ $# -eq 0 ]; then
        echo "未提供软件包参数!"
        return 1
    fi
    for package in "$@"; do
        echo "正在卸载 $package ..."
        if command -v dnf >/dev/null 2>&1; then
            dnf remove -y "$package"
        elif command -v yum >/dev/null 2>&1; then
            yum remove -y "$package"
        elif command -v apt-get >/dev/null 2>&1; then
            DEBIAN_FRONTEND=noninteractive apt-get purge -y "$package"
        elif command -v apk >/dev/null 2>&1; then
            apk del "$package"
        elif command -v pacman >/dev/null 2>&1; then
            pacman -Rns --noconfirm "$package"
        elif command -v zypper >/dev/null 2>&1; then
            zypper remove -y "$package"
        elif command -v opkg >/dev/null 2>&1; then
            opkg remove "$package"
        elif command -v pkg >/dev/null 2>&1; then
            pkg delete -y "$package"
        else
            echo "未知的包管理器!"
            return 1
        fi
    done
}

system_info() {
    echo "===== 系统信息 ====="
    if [ -r /etc/os-release ]; then
        . /etc/os-release
        echo "系统版本: $PRETTY_NAME"
    fi
    echo "Linux版本: $(uname -r)"
    echo "主机名: $(uname -n)"
    echo "CPU架构: $(uname -m)"
    if command -v lscpu >/dev/null 2>&1; then
        echo "CPU型号: $(lscpu 2>/dev/null | awk -F': +' '/Model name:/ {print $2; exit}')"
    fi
    echo "CPU核心数: $(nproc 2>/dev/null || echo 未知)"
    if command -v free >/dev/null 2>&1; then
        echo "物理内存: $(free -m 2>/dev/null | awk 'NR==2{printf "%dM/%dM", $3, $2}')"
        echo "虚拟内存: $(free -m 2>/dev/null | awk 'NR==3{printf "%dM/%dM", $3, $2}')"
    fi
    echo "硬盘占用: $(df -h 2>/dev/null | awk '$NF=="/"{printf "%s/%s (%s)", $3, $2, $5}')"
    echo "系统负载: $(cat /proc/loadavg 2>/dev/null | awk '{print $1, $2, $3}')"
    echo "TCP拥塞算法: $(sysctl -n net.ipv4.tcp_congestion_control 2>/dev/null)"
    echo "队列算法: $(sysctl -n net.core.default_qdisc 2>/dev/null)"
    echo "IP地址: $(hostname -I 2>/dev/null)"
    echo "DNS地址: $(awk '/^nameserver/{printf "%s ", $2} END {print ""}' /etc/resolv.conf 2>/dev/null)"
    echo "系统时间: $(date '+%Y-%m-%d %H:%M:%S %Z')"
    UPTIME=$(uptime -p 2>/dev/null)
    if [ -z "$UPTIME" ] && [ -r /proc/uptime ]; then
        read -r up _ < /proc/uptime
        up=${up%.*}
        UPTIME="$((up / 3600)) 小时 $(((up % 3600) / 60)) 分钟"
    fi
    if [ -z "$UPTIME" ]; then
        boot=$(who -b 2>/dev/null | awk '{print $3" "$4}')
        if [ -n "$boot" ]; then
            boot_s=$(date -d "$boot" +%s 2>/dev/null)
            now_s=$(date +%s)
            if [ -n "$boot_s" ] && [ "$now_s" -ge "$boot_s" ]; then
                up=$((now_s - boot_s))
                UPTIME="$((up / 3600)) 小时 $(((up % 3600) / 60)) 分钟"
            fi
        fi
    fi
    echo "运行时间: ${UPTIME:-未知}"
    echo "===================="
}

change_mirror() {
    echo "===== 更换软件源 ====="
    echo "1) 阿里云"
    echo "2) 清华大学"
    echo "3) 中科大"
    read -r -p "请选择镜像源 [1-3]: " mirror
    mirror=$(trim "$mirror")
    case "$mirror" in
        1) host="mirrors.aliyun.com" ;;
        2) host="mirrors.tuna.tsinghua.edu.cn" ;;
        3) host="mirrors.ustc.edu.cn" ;;
        *)
            echo "无效选择"
            return
            ;;
    esac
    if command -v apt-get >/dev/null 2>&1; then
        for f in /etc/apt/sources.list /etc/apt/sources.list.d/*.sources /etc/apt/sources.list.d/*.list; do
            [ -f "$f" ] || continue
            [ -f "$f.bak" ] || cp "$f" "$f.bak"
            sed -i -E "s#https?://[^/ ]+/(ubuntu|debian)#http://$host/\1#g" "$f"
        done
        apt-get update
        echo "已更换为 $host"
    else
        echo "当前系统不支持自动换源"
    fi
    echo "========================"
}

update_system() {
    echo "===== 更新系统 ====="
    if command -v dnf >/dev/null 2>&1; then
        dnf -y update
    elif command -v yum >/dev/null 2>&1; then
        yum -y update
    elif command -v apt-get >/dev/null 2>&1; then
        fix_dpkg
        DEBIAN_FRONTEND=noninteractive apt-get update -y
        DEBIAN_FRONTEND=noninteractive apt-get full-upgrade -y
    elif command -v apk >/dev/null 2>&1; then
        apk update && apk upgrade
    elif command -v pacman >/dev/null 2>&1; then
        pacman -Syu --noconfirm
    elif command -v zypper >/dev/null 2>&1; then
        zypper refresh && zypper update -y
    elif command -v opkg >/dev/null 2>&1; then
        opkg update
    else
        echo "未识别的包管理器"
    fi
    echo "===================="
}

clean_system() {
    echo "===== 系统清理 ====="
    if command -v dnf >/dev/null 2>&1; then
        rpm --rebuilddb
        dnf autoremove -y
        dnf clean all
        dnf makecache
    elif command -v yum >/dev/null 2>&1; then
        rpm --rebuilddb
        yum autoremove -y
        yum clean all
        yum makecache
    elif command -v apt-get >/dev/null 2>&1; then
        fix_dpkg
        apt-get autoremove --purge -y
        apt-get clean -y
        apt-get autoclean -y
    elif command -v apk >/dev/null 2>&1; then
        apk cache clean
        rm -rf /var/cache/apk/*
        find /var/log -type f -exec sh -c ': > "$1"' _ {} \; 2>/dev/null
    elif command -v pacman >/dev/null 2>&1; then
        pacman -Rns $(pacman -Qdtq) --noconfirm 2>/dev/null
        pacman -Scc --noconfirm
    elif command -v zypper >/dev/null 2>&1; then
        zypper clean --all
        zypper refresh
    else
        echo "未识别的包管理器"
    fi
    if command -v journalctl >/dev/null 2>&1; then
        journalctl --rotate >/dev/null 2>&1
        journalctl --vacuum-time=1s >/dev/null 2>&1
        journalctl --vacuum-size=500M >/dev/null 2>&1
    fi
    echo "清理完成"
    echo "===================="
}

tools_menu() {
    while true; do
        echo "===== 基础工具 ====="
        echo "1) 安装软件包"
        echo "2) 卸载软件包"
        echo "3) 设置时区"
        echo "0) 返回上一级"
        read -r -p "请选择: " sub
        if [ $? -ne 0 ]; then
            return
        fi
        sub=$(trim "$sub")
        case "$sub" in
            1)
                read -r -p "请输入要安装的软件包(空格分隔多个): " pkgs
                read -ra pkgs_arr <<< "$pkgs"
                pkg_install "${pkgs_arr[@]}"
                ;;
            2)
                read -r -p "请输入要卸载的软件包(空格分隔多个): " pkgs
                read -ra pkgs_arr <<< "$pkgs"
                pkg_remove "${pkgs_arr[@]}"
                ;;
            3)
                read -r -p "请输入时区(如 Asia/Shanghai): " tz
                tz=$(trim "$tz")
                if [ -z "$tz" ] || [ ! -e "/usr/share/zoneinfo/$tz" ]; then
                    echo "无效的时区"
                elif grep -q 'Alpine' /etc/issue 2>/dev/null; then
                    pkg_install tzdata
                    cp "/usr/share/zoneinfo/$tz" /etc/localtime
                    hwclock --systohc 2>/dev/null
                    echo "时区已设置为 $tz"
                elif command -v timedatectl >/dev/null 2>&1; then
                    timedatectl set-timezone "$tz"
                    echo "时区已设置为 $tz"
                else
                    ln -sf "/usr/share/zoneinfo/$tz" /etc/localtime
                    echo "时区已设置为 $tz"
                fi
                ;;
            0)
                return
                ;;
            *)
                echo "无效选项"
                ;;
        esac
    done
}

ip6tables_available() {
    command -v ip6tables >/dev/null 2>&1 && ip6tables -L >/dev/null 2>&1
}

save_iptables_rules() {
    mkdir -p /etc/iptables
    iptables-save > /etc/iptables/rules.v4 2>/dev/null || true
    if ip6tables_available; then
        ip6tables-save > /etc/iptables/rules.v6 2>/dev/null || true
    fi
}

open_port() {
    if [ $# -eq 0 ]; then
        echo "请提供至少一个端口号"
        return 1
    fi
    command -v iptables >/dev/null 2>&1 || pkg_install iptables || return 1
    local ipv6_ready=false
    ip6tables_available && ipv6_ready=true
    local port
    for port in "$@"; do
        iptables -D INPUT -p tcp --dport "$port" -j DROP 2>/dev/null
        iptables -D INPUT -p udp --dport "$port" -j DROP 2>/dev/null
        if ! iptables -C INPUT -p tcp --dport "$port" -j ACCEPT 2>/dev/null; then
            iptables -I INPUT 1 -p tcp --dport "$port" -j ACCEPT || return 1
        fi
        if ! iptables -C INPUT -p udp --dport "$port" -j ACCEPT 2>/dev/null; then
            iptables -I INPUT 1 -p udp --dport "$port" -j ACCEPT || return 1
        fi
        echo "已打开端口 $port"
    done
    if [ "$ipv6_ready" = true ]; then
        for port in "$@"; do
            ip6tables -D INPUT -p tcp --dport "$port" -j DROP 2>/dev/null
            ip6tables -D INPUT -p udp --dport "$port" -j DROP 2>/dev/null
            if ! ip6tables -C INPUT -p tcp --dport "$port" -j ACCEPT 2>/dev/null; then
                ip6tables -I INPUT 1 -p tcp --dport "$port" -j ACCEPT || return 1
            fi
            if ! ip6tables -C INPUT -p udp --dport "$port" -j ACCEPT 2>/dev/null; then
                ip6tables -I INPUT 1 -p udp --dport "$port" -j ACCEPT || return 1
            fi
        done
    fi
    save_iptables_rules
}

close_port() {
    if [ $# -eq 0 ]; then
        echo "请提供至少一个端口号"
        return 1
    fi
    command -v iptables >/dev/null 2>&1 || pkg_install iptables || return 1
    local ipv6_ready=false
    ip6tables_available && ipv6_ready=true
    local port
    for port in "$@"; do
        iptables -D INPUT -p tcp --dport "$port" -j ACCEPT 2>/dev/null
        iptables -D INPUT -p udp --dport "$port" -j ACCEPT 2>/dev/null
        if ! iptables -C INPUT -p tcp --dport "$port" -j DROP 2>/dev/null; then
            iptables -I INPUT 1 -p tcp --dport "$port" -j DROP || return 1
        fi
        if ! iptables -C INPUT -p udp --dport "$port" -j DROP 2>/dev/null; then
            iptables -I INPUT 1 -p udp --dport "$port" -j DROP || return 1
        fi
        echo "已关闭端口 $port"
    done
    iptables -D INPUT -i lo -j ACCEPT 2>/dev/null
    iptables -I INPUT 1 -i lo -j ACCEPT || return 1
    if [ "$ipv6_ready" = true ]; then
        for port in "$@"; do
            ip6tables -D INPUT -p tcp --dport "$port" -j ACCEPT 2>/dev/null
            ip6tables -D INPUT -p udp --dport "$port" -j ACCEPT 2>/dev/null
            if ! ip6tables -C INPUT -p tcp --dport "$port" -j DROP 2>/dev/null; then
                ip6tables -I INPUT 1 -p tcp --dport "$port" -j DROP || return 1
            fi
            if ! ip6tables -C INPUT -p udp --dport "$port" -j DROP 2>/dev/null; then
                ip6tables -I INPUT 1 -p udp --dport "$port" -j DROP || return 1
            fi
        done
        ip6tables -D INPUT -i lo -j ACCEPT 2>/dev/null
        ip6tables -I INPUT 1 -i lo -j ACCEPT || return 1
    fi
    save_iptables_rules
}

port_menu() {
    while true; do
        echo "===== 端口管理 ====="
        echo "1) 开放端口"
        echo "2) 关闭端口"
        echo "3) 查看防火墙规则"
        echo "0) 返回上一级"
        read -r -p "请选择: " sub
        if [ $? -ne 0 ]; then
            return
        fi
        sub=$(trim "$sub")
        case "$sub" in
            1)
                read -r -p "请输入要开放的端口号(空格分隔多个): " ports
                read -ra ports_arr <<< "$ports"
                open_port "${ports_arr[@]}"
                ;;
            2)
                read -r -p "请输入要关闭的端口号(空格分隔多个): " ports
                read -ra ports_arr <<< "$ports"
                close_port "${ports_arr[@]}"
                ;;
            3)
                if command -v iptables >/dev/null 2>&1; then
                    iptables -L INPUT -n --line-numbers
                else
                    echo "未安装 iptables"
                fi
                ;;
            0)
                return
                ;;
            *)
                echo "无效选项"
                ;;
        esac
    done
}

add_swap() {
    local new_swap=$1
    swapoff /swapfile 2>/dev/null
    rm -f /swapfile
    if command -v fallocate >/dev/null 2>&1; then
        fallocate -l "${new_swap}M" /swapfile
    else
        dd if=/dev/zero of=/swapfile bs=1M count="$new_swap" status=none
    fi
    chmod 600 /swapfile
    mkswap /swapfile >/dev/null
    swapon /swapfile
    sed -i '/\/swapfile/d' /etc/fstab
    echo "/swapfile swap swap defaults 0 0" >> /etc/fstab
    echo "虚拟内存大小已调整为 ${new_swap}M"
}

swap_menu() {
    while true; do
        echo "===== 虚拟内存管理 ====="
        echo "当前虚拟内存: $(free -m 2>/dev/null | awk 'NR==3{printf "%dM/%dM", $3, $2}')"
        echo "1) 设置虚拟内存"
        echo "0) 返回上一级"
        read -r -p "请选择: " sub
        if [ $? -ne 0 ]; then
            return
        fi
        sub=$(trim "$sub")
        case "$sub" in
            1)
                read -r -p "请输入虚拟内存大小(MB): " size
                size=$(trim "$size")
                if [[ "$size" =~ ^[0-9]+$ ]] && [ "$size" -gt 0 ]; then
                    add_swap "$size"
                else
                    echo "请输入有效的数字"
                fi
                ;;
            0)
                return
                ;;
            *)
                echo "无效选项"
                ;;
        esac
    done
}

bbr_status() {
    echo "TCP拥塞控制: $(sysctl -n net.ipv4.tcp_congestion_control 2>/dev/null)"
    echo "队列算法: $(sysctl -n net.core.default_qdisc 2>/dev/null)"
}

bbr_on() {
    local conf="/etc/sysctl.d/99-cyjh-bbr.conf"
    mkdir -p /etc/sysctl.d
    printf 'net.core.default_qdisc=fq\nnet.ipv4.tcp_congestion_control=bbr\n' > "$conf"
    sed -i '/net.ipv4.tcp_congestion_control/d;/net.core.default_qdisc/d' /etc/sysctl.conf 2>/dev/null
    sysctl -p "$conf" >/dev/null 2>&1 || sysctl --system >/dev/null 2>&1
}

bbr_off() {
    rm -f /etc/sysctl.d/99-cyjh-bbr.conf
    sed -i '/net.ipv4.tcp_congestion_control/d;/net.core.default_qdisc/d' /etc/sysctl.conf 2>/dev/null
    sysctl --system >/dev/null 2>&1
}

bbr_menu() {
    while true; do
        echo "===== BBR管理 ====="
        bbr_status
        echo "1) 开启BBR"
        echo "2) 关闭BBR"
        echo "0) 返回上一级"
        read -r -p "请选择: " sub
        if [ $? -ne 0 ]; then
            return
        fi
        sub=$(trim "$sub")
        case "$sub" in
            1)
                bbr_on
                bbr_status
                ;;
            2)
                bbr_off
                bbr_status
                ;;
            0)
                return
                ;;
            *)
                echo "无效选项"
                ;;
        esac
    done
}

service_menu() {
    echo "===== 服务管理 ====="
    read -r -p "请输入服务名(如 sshd/nginx): " svc
    svc=$(trim "$svc")
    if [ -z "$svc" ]; then
        return
    fi
    while true; do
        echo "===== 服务管理: $svc ====="
        echo "1) 启动"
        echo "2) 停止"
        echo "3) 重启"
        echo "4) 状态"
        echo "5) 开机自启"
        echo "6) 取消开机自启"
        echo "0) 返回上一级"
        read -r -p "请选择: " sub
        if [ $? -ne 0 ]; then
            return
        fi
        sub=$(trim "$sub")
        case "$sub" in
            1|2|3|4|5|6)
                if ! command -v systemctl >/dev/null 2>&1; then
                    echo "当前系统不支持 systemctl"
                    continue
                fi
                case "$sub" in
                    1) systemctl start "$svc" ;;
                    2) systemctl stop "$svc" ;;
                    3) systemctl restart "$svc" ;;
                    4) systemctl status "$svc" --no-pager ;;
                    5) systemctl enable "$svc" ;;
                    6) systemctl disable "$svc" ;;
                esac
                ;;
            0)
                return
                ;;
            *)
                echo "无效选项"
                ;;
        esac
    done
}

install_docker() {
    if command -v docker >/dev/null 2>&1; then
        echo "Docker 已安装"
        return
    fi
    if command -v apt-get >/dev/null 2>&1; then
        DEBIAN_FRONTEND=noninteractive apt-get update -y
        DEBIAN_FRONTEND=noninteractive apt-get install -y docker.io
    elif command -v dnf >/dev/null 2>&1; then
        dnf install -y docker
    elif command -v yum >/dev/null 2>&1; then
        yum install -y docker
    elif command -v apk >/dev/null 2>&1; then
        apk add docker
        rc-update add docker default 2>/dev/null
    elif command -v pacman >/dev/null 2>&1; then
        pacman -S --noconfirm docker
    else
        echo "当前系统不支持自动安装Docker"
        return 1
    fi
    if command -v systemctl >/dev/null 2>&1; then
        systemctl enable --now docker
    fi
}

docker_menu() {
    while true; do
        echo "===== Docker管理 ====="
        if command -v docker >/dev/null 2>&1; then
            echo "容器数量: $(docker ps -aq 2>/dev/null | wc -l)"
            echo "镜像数量: $(docker images -q 2>/dev/null | wc -l)"
        else
            echo "Docker 未安装"
        fi
        echo "1) 安装Docker"
        echo "2) 查看容器"
        echo "3) 查看镜像"
        echo "4) 清理无用容器/镜像/网络/卷"
        echo "0) 返回上一级"
        read -r -p "请选择: " sub
        if [ $? -ne 0 ]; then
            return
        fi
        sub=$(trim "$sub")
        case "$sub" in
            1)
                install_docker
                ;;
            2)
                docker ps -a 2>/dev/null || echo "Docker 未安装"
                ;;
            3)
                docker images 2>/dev/null || echo "Docker 未安装"
                ;;
            4)
                if command -v docker >/dev/null 2>&1; then
                    docker system prune -af
                else
                    echo "Docker 未安装"
                fi
                ;;
            0)
                return
                ;;
            *)
                echo "无效选项"
                ;;
        esac
    done
}

change_mirror_host() {
    local host="$1"
    case "$host" in
        aliyun) host="mirrors.aliyun.com" ;;
        tuna) host="mirrors.tuna.tsinghua.edu.cn" ;;
        ustc) host="mirrors.ustc.edu.cn" ;;
        *) echo "无效镜像源: $host"; return 2 ;;
    esac
    if ! command -v apt-get >/dev/null 2>&1; then
        echo "当前系统不支持自动换源"
        return 1
    fi
    for f in /etc/apt/sources.list /etc/apt/sources.list.d/*.sources /etc/apt/sources.list.d/*.list; do
        [ -f "$f" ] || continue
        [ -f "$f.bak" ] || cp "$f" "$f.bak"
        sed -i -E "s#https?://[^/ ]+/(ubuntu|debian)#http://$host/\1#g" "$f"
    done
    apt-get update
    echo "已更换为 $host"
}

install_cpanel() {
    local arch asset target data_dir port tmp url
    target="${CPANEL_INSTALL_DIR:-/usr/local/bin}/cpanel"
    data_dir="${CPANEL_DATA_DIR:-/opt/cpanel/data}"
    port="${CPANEL_PORT:-8099}"
    arch="$(uname -m)"
    case "$arch" in
        x86_64|amd64) asset="cpanel-linux-amd64" ;;
        aarch64|arm64) asset="cpanel-linux-arm64" ;;
        *) echo "不支持的 CPU 架构: $arch"; return 1 ;;
    esac
    mkdir -p "$(dirname "$target")" "$data_dir" || return 1
    if [ -n "${CPANEL_BIN_SRC:-}" ] && [ -f "${CPANEL_BIN_SRC}" ]; then
        install -m 755 "$CPANEL_BIN_SRC" "$target" || return 1
    else
        url="${CPANEL_DOWNLOAD_URL:-https://github.com/cchehcrchehch/cpanel/releases/download/v${CPANEL_VERSION:-0.9.3}/${asset}}"
        tmp="$(mktemp /tmp/cpanel-download.XXXXXX)" || return 1
        echo "正在下载 cPanel: $url"
        if command -v curl >/dev/null 2>&1; then
            curl -fL --retry 3 --connect-timeout 15 -o "$tmp" "$url" || { rm -f "$tmp"; echo "下载失败"; return 1; }
        elif command -v wget >/dev/null 2>&1; then
            wget -O "$tmp" "$url" || { rm -f "$tmp"; echo "下载失败"; return 1; }
        else
            rm -f "$tmp"; echo "需要 curl 或 wget 才能下载 cPanel"; return 1
        fi
        chmod 755 "$tmp"
        if ! "$tmp" version >/dev/null 2>&1; then
            rm -f "$tmp"; echo "下载的二进制无法执行（架构不匹配或文件损坏）"; return 1
        fi
        install -m 755 "$tmp" "$target" || { rm -f "$tmp"; return 1; }
        rm -f "$tmp"
    fi
    chmod 755 "$target"
    echo "已安装: $target ($($target version 2>/dev/null))"
    if [ "${CPANEL_SKIP_START:-}" = "1" ]; then
        echo "已跳过服务启动（CPANEL_SKIP_START=1）"
        return 0
    fi
    if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
        cat > /etc/systemd/system/cpanel.service <<UNIT
[Unit]
Description=cPanel server management panel
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$target serve --data "$data_dir" --addr 0.0.0.0:$port
Restart=on-failure
RestartSec=3
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
UNIT
        systemctl daemon-reload
        systemctl enable cpanel >/dev/null 2>&1
        systemctl restart cpanel
        echo "已配置 systemd 服务 cpanel 并启动"
    else
        nohup "$target" serve --data "$data_dir" --addr "0.0.0.0:$port" > /var/log/cpanel.log 2>&1 &
        echo "已后台启动 cPanel，日志: /var/log/cpanel.log"
    fi
    echo "监听地址: http://<服务器IP>:$port/"
    echo "数据目录: $data_dir"
    echo "初始密码见: $data_dir/initial-password.txt"
}

update_cyjh_script() {
    local home_dir target tmp url
    home_dir="${CPANEL_C_HOME:-/usr/local/share/cpanel}"
    target="$home_dir/cyjh.sh"
    mkdir -p "$home_dir" || return 1
    tmp="$(mktemp /tmp/cyjh-update.XXXXXX)" || return 1
    if ! command -v curl >/dev/null 2>&1 && ! command -v wget >/dev/null 2>&1; then
        rm -f "$tmp"; echo "需要 curl 或 wget 才能更新脚本"; return 1
    fi
    for url in "${CYJH_RAW_URL:-https://raw.githubusercontent.com/cchehcrchehch/cpanel/main/sh/cyjh.sh}" "https://gitee.com/Sddccce/cpanel/raw/main/sh/cyjh.sh"; do
        echo "正在更新 cyjh.sh: $url"
        if command -v curl >/dev/null 2>&1; then
            curl -fsSL --connect-timeout 15 -o "$tmp" "$url" && break
        else
            wget -qO "$tmp" "$url" && break
        fi
    done
    if [ ! -s "$tmp" ] || ! bash -n "$tmp" 2>/dev/null; then
        rm -f "$tmp"; echo "脚本下载或校验失败，未修改现有脚本"; return 1
    fi
    chmod 755 "$tmp"
    if [ -f "$target" ]; then
        cp -f "$target" "$target.bak" 2>/dev/null || true
    fi
    mv -f "$tmp" "$target" || { rm -f "$tmp"; return 1; }
    if [ -f "$0" ] && [ "$0" != "$target" ] && [ "$(readlink -f "$0" 2>/dev/null)" != "$(readlink -f "$target" 2>/dev/null)" ]; then
        cp -f "$target" "$0" 2>/dev/null || true
    fi
    install_c_command >/dev/null 2>&1 || true
    echo "脚本已更新到最新版本: $target"
}

uninstall_cpanel() {
    local target data_dir
    target="${CPANEL_INSTALL_DIR:-/usr/local/bin}/cpanel"
    data_dir="${CPANEL_DATA_DIR:-/opt/cpanel/data}"
    if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
        systemctl stop cpanel 2>/dev/null || true
        systemctl disable cpanel 2>/dev/null || true
        rm -f /etc/systemd/system/cpanel.service
        systemctl daemon-reload 2>/dev/null || true
        echo "已停止并移除 systemd 服务 cpanel"
    fi
    pkill -f "$target serve" 2>/dev/null || true
    if [ -f "$target" ]; then
        rm -f "$target" && echo "已删除二进制: $target"
    else
        echo "未找到已安装的二进制: $target"
    fi
    if [ "${CPANEL_PURGE_DATA:-}" = "1" ]; then
        rm -rf "$data_dir" && echo "已删除数据目录: $data_dir"
    else
        echo "已保留数据目录: $data_dir（如需删除请设置 CPANEL_PURGE_DATA=1 后重新执行）"
    fi
    echo "cPanel 面板已卸载"
}

cpanel_install_info() {
    local target data_dir port default_pw ip svc_state listen
    target="${CPANEL_INSTALL_DIR:-/usr/local/bin}/cpanel"
    data_dir="${CPANEL_DATA_DIR:-/opt/cpanel/data}"
    port="${CPANEL_PORT:-8099}"
    default_pw="${CPANEL_DEFAULT_PASSWORD:-password}"
    echo "================ cPanel 安装信息 ================"
    if [ -x "$target" ]; then
        echo "二进制: $target ($("$target" version 2>/dev/null))"
    else
        echo "二进制: 未安装 ($target)"
    fi
    echo "数据目录: $data_dir"
    echo "监听端口: $port"
    ip="$(hostname -I 2>/dev/null | awk '{print $1}')"
    [ -n "$ip" ] || ip="<服务器IP>"
    echo "访问地址: http://$ip:$port/"
    if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
        svc_state="$(systemctl is-active cpanel 2>/dev/null || true)"
        echo "systemd 服务: cpanel (${svc_state:-unknown}, $(systemctl is-enabled cpanel 2>/dev/null || echo unknown))"
    fi
    if command -v ss >/dev/null 2>&1; then
        listen="$(ss -ltnp 2>/dev/null | grep -E "[:.]$port[[:space:]]" | head -1)"
        if [ -n "$listen" ]; then
            echo "进程监听: $listen"
        else
            echo "进程监听: 未检测到端口 $port"
        fi
    fi
    if [ -f "$data_dir/initial-password.txt" ]; then
        echo "初始密码文件: $data_dir/initial-password.txt"
    fi
    if [ -x "$target" ]; then
        mkdir -p "$data_dir" 2>/dev/null || true
        if "$target" reset-password --data "$data_dir" --name admin --password "$default_pw" --force >/dev/null 2>&1; then
            if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet cpanel 2>/dev/null; then
                systemctl restart cpanel >/dev/null 2>&1 || true
            fi
            echo "默认密码: 已配置为 $default_pw (管理员 admin)"
        else
            echo "默认密码: 配置失败（请检查数据目录 $data_dir）"
            return 1
        fi
    else
        echo "默认密码: 面板尚未安装，未配置"
    fi
    echo "================================================"
}

reset_cpanel_password() {
    local target data_dir pw
    target="${CPANEL_INSTALL_DIR:-/usr/local/bin}/cpanel"
    data_dir="${CPANEL_DATA_DIR:-/opt/cpanel/data}"
    if [ ! -x "$target" ]; then
        echo "cPanel 面板尚未安装（$target 不存在）"
        return 1
    fi
    mkdir -p "$data_dir" 2>/dev/null || true
    pw="${1:-${CPANEL_NEW_PASSWORD:-}}"
    if [ -z "$pw" ] && [ -t 0 ]; then
        read -r -s -p "请输入新密码（留空则重置为 password）: " pw
        echo
    fi
    [ -n "$pw" ] || pw="password"
    if "$target" reset-password --data "$data_dir" --name admin --password "$pw" --force >/dev/null 2>&1; then
        if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet cpanel 2>/dev/null; then
            systemctl restart cpanel >/dev/null 2>&1 || true
        fi
        echo "管理员 admin 密码已重置为: $pw"
    else
        echo "重置密码失败（请检查数据目录 $data_dir）"
        return 1
    fi
}

install_c_command() {
    local home_dir bin_dir target marker tmp src
    home_dir="${CPANEL_C_HOME:-/usr/local/share/cpanel}"
    bin_dir="${CPANEL_C_BIN_DIR:-/usr/local/bin}"
    target="$bin_dir/c"
    marker="# cpanel-cyjh-c-shortcut"
    mkdir -p "$home_dir" "$bin_dir" || return 1
    src="$0"
    case "$src" in
        /dev/fd/*|/proc/*/fd/*) src="" ;;
    esac
    if [ -n "$src" ] && [ -f "$src" ]; then
        cp -f "$src" "$home_dir/cyjh.sh" || return 1
    else
        local url="${CYJH_RAW_URL:-https://raw.githubusercontent.com/cchehcrchehch/cpanel/main/sh/cyjh.sh}"
        if command -v curl >/dev/null 2>&1; then
            curl -fsSL -o "$home_dir/cyjh.sh" "$url" || return 1
        elif command -v wget >/dev/null 2>&1; then
            wget -qO "$home_dir/cyjh.sh" "$url" || return 1
        else
            echo "无法保存脚本副本（需要 curl 或 wget）"
            return 1
        fi
    fi
    chmod 755 "$home_dir/cyjh.sh" || return 1
    if [ -f "$target" ] && ! grep -qF "$marker" "$target" 2>/dev/null; then
        cp -f "$target" "$target.bak" 2>/dev/null || true
        echo "已备份原有 $target -> $target.bak"
    fi
    tmp="$(mktemp "${bin_dir}/.c.XXXXXX")" || return 1
    cat > "$tmp" <<WRAP
#!/bin/sh
$marker
# 在终端输入 c 快速调出 cyjh.sh 脚本（支持 c --api <action> [args...]）
exec bash "$home_dir/cyjh.sh" "\$@"
WRAP
    chmod 755 "$tmp" || { rm -f "$tmp"; return 1; }
    mv -f "$tmp" "$target" || { rm -f "$tmp"; return 1; }
    echo "已安装快捷命令: 在终端输入 c 即可调出脚本（$target -> $home_dir/cyjh.sh）"
}

set_docker_mirrors() {
    local target="/etc/docker/daemon.json" mirror_list first m aliyun
    aliyun="${CPANEL_ALIYUN_DOCKER_MIRROR:-}"
    if [ -z "$aliyun" ] && [ -t 0 ]; then
        read -r -p "阿里云个人加速地址（可选，如 https://xxxx.mirror.aliyuncs.com，回车跳过）: " aliyun
    fi
    mirror_list="
https://docker.m.daocloud.io
https://docker.1ms.run
https://docker.1panel.live
https://docker.xuanyuan.me
https://dockerproxy.net
https://docker.mirrors.ustc.edu.cn
https://mirror.ccs.tsinghua.edu.cn
https://docker.mirrors.tuna.tsinghua.edu.cn
https://docker.mirrors.pku.edu.cn
https://mirror.ccs.tencentyun.com
https://hub-mirror.c.163.com
https://mirror.baidubce.com
https://docker.rainbond.cc"
    mkdir -p /etc/docker || return 1
    if [ -f "$target" ]; then
        cp -f "$target" "${target}.bak" 2>/dev/null || true
        info "已备份原配置到 ${target}.bak"
    fi
    first=1
    {
        printf '{\n  "registry-mirrors": [\n'
        for m in $mirror_list; do
            [ -n "$aliyun" ] && { case "$aliyun" in *\"*|*\\*|*' '*) ;; *) [ "$first" = 1 ] || printf ',\n'; printf '    "%s"' "$aliyun"; first=0 ;; esac; aliyun=""; }
            case "$m" in *\"*|*\\*) continue ;; esac
            [ "$first" = 1 ] || printf ',\n'
            printf '    "%s"' "$m"
            first=0
        done
        printf '\n  ]\n}\n'
    } > "$target" || { err "写入 $target 失败"; return 1; }
    ok "已写入 Docker 国内镜像源配置: $target"
    if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1 && systemctl list-unit-files 2>/dev/null | grep -q '^docker\.service'; then
        systemctl daemon-reload
        systemctl restart docker
        ok "已重启 Docker 服务"
    elif command -v service >/dev/null 2>&1; then
        service docker restart >/dev/null 2>&1 || true
        ok "已尝试重启 Docker 服务"
    else
        warn "未检测到 systemd/service，请手动重启 Docker 使配置生效"
    fi
    echo "已配置镜像源：阿里云（可选个人地址）、DaoCloud、1ms、1Panel、USTC、清华、北大、腾讯云、网易、百度等"
}

api_usage() {
    cat <<'EOF'
cPanel API (cyjh.sh --api <action> [args...]):
  list | system_info | update_system | clean_system
  bbr_status | bbr_on | bbr_off
  add_swap <MB>
  open_port <port...> | close_port <port...>
  pkg_install <pkg...> | pkg_remove <pkg...>
  mirror <aliyun|tuna|ustc>
  service <start|stop|restart|status|enable|disable> <name>
  install_docker
  install_cpanel
  install_c
  update_script
  uninstall_cpanel
  cpanel_info
  reset_password [password]
  docker_mirror
EOF
}

run_api() {
    local action="${1:-}"
    shift || true
    case "$action" in
        list) echo "system_info update_system clean_system bbr_status bbr_on bbr_off add_swap open_port close_port pkg_install pkg_remove mirror service install_docker install_cpanel install_c update_script uninstall_cpanel cpanel_info reset_password docker_mirror" ;;
        system_info) system_info ;;
        update_system) update_system ;;
        clean_system) clean_system ;;
        bbr_status) bbr_status ;;
        bbr_on) bbr_on; bbr_status ;;
        bbr_off) bbr_off; bbr_status ;;
        add_swap)
            [ $# -eq 1 ] || { echo "usage: add_swap <MB>"; return 2; }
            add_swap "$1"
            ;;
        open_port)
            [ $# -ge 1 ] || { echo "usage: open_port <port...>"; return 2; }
            open_port "$@"
            ;;
        close_port)
            [ $# -ge 1 ] || { echo "usage: close_port <port...>"; return 2; }
            close_port "$@"
            ;;
        pkg_install)
            [ $# -ge 1 ] || { echo "usage: pkg_install <pkg...>"; return 2; }
            pkg_install "$@"
            ;;
        pkg_remove)
            [ $# -ge 1 ] || { echo "usage: pkg_remove <pkg...>"; return 2; }
            pkg_remove "$@"
            ;;
        mirror)
            [ $# -eq 1 ] || { echo "usage: mirror <aliyun|tuna|ustc>"; return 2; }
            change_mirror_host "$1"
            ;;
        service)
            [ $# -eq 2 ] || { echo "usage: service <action> <name>"; return 2; }
            local act="$1" svc="$2"
            if ! command -v systemctl >/dev/null 2>&1; then
                echo "当前系统不支持 systemctl"
                return 1
            fi
            case "$act" in
                start|stop|restart|status|enable|disable) systemctl "$act" "$svc" --no-pager ;;
                *) echo "无效服务操作: $act"; return 2 ;;
            esac
            ;;
        install_docker) install_docker ;;
        install_cpanel) install_cpanel ;;
        install_c) install_c_command ;;
        update_script) update_cyjh_script ;;
        uninstall_cpanel) uninstall_cpanel ;;
        cpanel_info) cpanel_install_info ;;
        docker_mirror) set_docker_mirrors ;;
        reset_password)
            [ $# -le 1 ] || { echo "usage: reset_password [password]"; return 2; }
            reset_cpanel_password "${1:-}"
            ;;
        help|--help|-h|"") api_usage ;;
        *) echo "未知 API 动作: $action"; api_usage; return 2 ;;
    esac
}

show_menu() {
    printf '\033[H\033[2J\033[3J'
    echo -e "${gl_kjlan}================================================${gl_bai}"
    echo -e "  ${gl_lv}cyjh 运维脚本工具箱${gl_bai}  ${gl_hui}v${CJ_VERSION}${gl_bai}"
    echo -e "  ${gl_hui}输入 c 快速调出脚本 · 输入 q 退出 · --api 支持非交互调用${gl_bai}"
    echo -e "${gl_kjlan}================================================${gl_bai}"
    echo -e "${gl_lan}【系统管理】${gl_bai}"
    echo -e "  ${gl_lv}1${gl_bai}) 系统信息查询       ${gl_lv}2${gl_bai}) 更换软件源"
    echo -e "  ${gl_lv}3${gl_bai}) 更新系统           ${gl_lv}4${gl_bai}) 系统清理"
    echo -e "  ${gl_lv}5${gl_bai}) 基础工具           ${gl_lv}8${gl_bai}) BBR 管理"
    echo -e "  ${gl_lv}9${gl_bai}) 服务管理"
    echo -e "${gl_lan}【网络与连接】${gl_bai}"
    echo -e "  ${gl_lv}6${gl_bai}) 端口管理           ${gl_lv}7${gl_bai}) 虚拟内存管理"
    echo -e "${gl_lan}【容器与应用】${gl_bai}"
    echo -e "  ${gl_lv}10${gl_bai}) Docker 管理"
    echo -e "  17) 配置 Docker 国内镜像源"
    echo -e "${gl_lan}【cPanel 面板】${gl_bai}"
    echo -e "  ${gl_huang}11${gl_bai}) 安装 cPanel 面板   ${gl_huang}12${gl_bai}) 更新脚本"
    echo -e "  ${gl_hong}13${gl_bai}) 卸载 cPanel 面板   ${gl_huang}14${gl_bai}) 安装 c 快捷命令"
    echo -e "  ${gl_huang}15${gl_bai}) 查看面板安装信息   ${gl_huang}16${gl_bai}) 重置面板密码"
    echo -e "${gl_kjlan}================================================${gl_bai}"
    echo -e "  ${gl_hui}q) 退出${gl_bai}"
}
if [ "${1:-}" = "--version" ] || [ "${1:-}" = "-V" ]; then
    echo "cyjh.sh ${CJ_VERSION} (cPanel ${CJ_VERSION})"
    exit 0
fi
if [ "${1:-}" = "--help" ] || [ "${1:-}" = "-h" ]; then
    api_usage
    exit 0
fi
if [ "${CPANEL_SKIP_C_INSTALL:-}" != "1" ]; then
    install_c_command >/dev/null 2>&1 || true
fi

if [ "${1:-}" = "--api" ]; then
    shift
    run_api "$@"
    exit $?
fi

while true; do
    show_menu
    if ! read -r -p "请输入选项: " choice; then
        echo
        exit 0
    fi
    choice=$(trim "$choice")
    case "$choice" in
        1)
            system_info
            ;;
        2)
            change_mirror
            ;;
        3)
            update_system
            ;;
        4)
            clean_system
            ;;
        5)
            tools_menu
            ;;
        6)
            port_menu
            ;;
        7)
            swap_menu
            ;;
        8)
            bbr_menu
            ;;
        9)
            service_menu
            ;;
        10)
            docker_menu
            ;;
        11)
            install_cpanel
            ;;
        12)
            update_cyjh_script
            ;;
        13)
            read -r -p "确认卸载 cPanel 面板及服务？(y/N): " answer
            answer=$(trim "$answer")
            if [ "$answer" = "y" ] || [ "$answer" = "Y" ]; then
                uninstall_cpanel
            else
                echo "已取消"
            fi
            ;;
        14)
            install_c_command
            ;;
        15)
            cpanel_install_info
            ;;
        16)
            reset_cpanel_password
            ;;
        17)
            set_docker_mirrors
            ;;
        c|C)
            if [ -f "$0" ]; then
                exec bash "$0" "$@"
            fi
            printf '\033[H\033[2J\033[3J'
            ;;
        0|q|Q)
            exit 0
            ;;
        "")
            printf '\033[H\033[2J\033[3J'
            ;;
        *)
            echo "无效选项，请重新输入"
            ;;
    esac
done
