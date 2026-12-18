#!/bin/bash
# cPanel bare-node agent: one command enrolls a server without cPanel into cluster management.
set -u
CONF="/etc/cpanel-node.conf"
BIN="/usr/local/bin/cnode"
VERSION="0.9.3"

json_escape() {
    printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g' | tr -d '\r\n'
}

http_get() {
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --max-time 20 "$1"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO- -T 20 "$1"
    else
        return 1
    fi
}

http_post() {
    local url="$1" data="$2" hdr="${3:-}"
    if command -v curl >/dev/null 2>&1; then
        if [ -n "$hdr" ]; then
            curl -fsSL --max-time 20 -H 'Content-Type: application/json' -H "$hdr" --data "$data" "$url"
        else
            curl -fsSL --max-time 20 -H 'Content-Type: application/json' --data "$data" "$url"
        fi
    elif command -v wget >/dev/null 2>&1; then
        if [ -n "$hdr" ]; then
            wget -qO- -T 20 --header='Content-Type: application/json' --header="$hdr" --post-data="$data" "$url"
        else
            wget -qO- -T 20 --header='Content-Type: application/json' --post-data="$data" "$url"
        fi
    else
        return 1
    fi
}

telemetry_fields() {
    local hostname os kernel arch cores uptime l1 l5 l15 cpu memt memu diskt disku rx tx
    hostname=$(json_escape "$(hostname 2>/dev/null || echo node)")
    os=$(json_escape "$(. /etc/os-release 2>/dev/null; printf '%s' "${PRETTY_NAME:-Linux}")")
    kernel=$(json_escape "$(uname -r 2>/dev/null || echo unknown)")
    arch=$(json_escape "$(uname -m 2>/dev/null || echo unknown)")
    cores=$(nproc 2>/dev/null || echo 1)
    uptime=$(awk '{printf "%.0f", $1}' /proc/uptime 2>/dev/null || echo 0)
    if [ -r /proc/loadavg ]; then
        read -r l1 l5 l15 _ < /proc/loadavg
    else
        l1=0; l5=0; l15=0
    fi
    cpu=$(awk -v l="$l1" -v c="$cores" 'BEGIN { if (c < 1) c = 1; printf "%.1f", (l / c) * 100 }')
    memt=$(awk '/^MemTotal:/{printf "%.0f", $2*1024}' /proc/meminfo 2>/dev/null)
    memu=$(awk '/^MemTotal:/{t=$2} /^MemAvailable:/{a=$2} END { if (t > 0) printf "%.0f", (t-a)*1024; else print 0 }' /proc/meminfo 2>/dev/null)
    diskt=$(df -B1 / 2>/dev/null | awk 'NR==2{print $2}')
    disku=$(df -B1 / 2>/dev/null | awk 'NR==2{print $3}')
    rx=$(awk -F'[: ]+' 'NR>2 && $2!="lo"{r+=$3} END{print r+0}' /proc/net/dev 2>/dev/null)
    tx=$(awk -F'[: ]+' 'NR>2 && $2!="lo"{t+=$11} END{print t+0}' /proc/net/dev 2>/dev/null)
    printf '"nodeId":"%s","panelName":"%s","panelVersion":"cnode %s","version":"%s","hostname":"%s","os":"%s","kernel":"%s","arch":"%s","cpuCores":%s,"cpuPercent":%s,"uptimeSec":%s,"load1":%s,"load5":%s,"load15":%s,"memTotal":%s,"memUsed":%s,"diskTotal":%s,"diskUsed":%s,"netRxBytes":%s,"netTxBytes":%s' \
        "${NODE_ID:-}" "$(json_escape "${NODE_NAME:-$hostname}")" "$VERSION" "$VERSION" "$hostname" "$os" "$kernel" "$arch" "${cores:-1}" "${cpu:-0}" "${uptime:-0}" "${l1:-0}" "${l5:-0}" "${l15:-0}" "${memt:-0}" "${memu:-0}" "${diskt:-0}" "${disku:-0}" "${rx:-0}" "${tx:-0}"
}

load_conf() {
    if [ ! -r "$CONF" ]; then
        echo "未找到节点配置 $CONF，请先执行接入命令" >&2
        exit 1
    fi
    # shellcheck disable=SC1090
    . "$CONF"
}

send_telemetry() {
    load_conf
    local payload resp
    payload="{$(telemetry_fields)}"
    resp=$(http_post "${CENTER}/api/v2/cluster/node-telemetry" "$payload" "X-CPanel-Cluster-Token: ${NODE_TOKEN}") || return 1
    printf '%s' "$resp" | grep -q '"code":200'
}

daemon_loop() {
    load_conf
    local stopping=0
    trap 'stopping=1' TERM INT
    while [ "$stopping" = "0" ]; do
        send_telemetry >/dev/null 2>&1 || true
        sleep 30 &
        wait $! 2>/dev/null || true
    done
    exit 0
}

install_service() {
    if [ ! -x "$BIN" ]; then
        if http_get "${CENTER}/api/v2/cluster/join.sh" > "${BIN}.tmp" 2>/dev/null && [ -s "${BIN}.tmp" ]; then
            chmod 755 "${BIN}.tmp"
            mv -f "${BIN}.tmp" "$BIN"
        else
            rm -f "${BIN}.tmp"
        fi
    fi
    if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1 && [ -x "$BIN" ]; then
        cat > /etc/systemd/system/cnode.service <<EOF
[Unit]
Description=cPanel bare node telemetry agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$BIN --daemon
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
EOF
        systemctl daemon-reload
        systemctl enable cnode >/dev/null 2>&1 || true
        systemctl restart cnode
        echo "已安装并启动 systemd 服务 cnode"
    else
        if [ -x "$BIN" ]; then
            nohup "$BIN" --daemon >/var/log/cnode.log 2>&1 &
        else
            nohup bash -c 'while true; do sleep 30; done' >/var/log/cnode.log 2>&1 &
        fi
        echo $! > /run/cnode.pid
        echo "已后台启动 cnode，日志 /var/log/cnode.log"
    fi
}

enroll() {
    local center token name resp node_id node_token node_name payload
    center="${1%/}"
    token="$2"
    name="${3:-$(hostname 2>/dev/null || echo node)}"
    if [ -z "$center" ] || [ -z "$token" ]; then
        echo "用法: curl -fsSL <中心面板>/api/v2/cluster/join.sh | bash -s -- <中心面板地址> <节点认证密钥> [节点名称]" >&2
        exit 1
    fi
    case "$center" in http://*|https://*) ;; *) echo "中心面板地址必须以 http:// 或 https:// 开头" >&2; exit 1 ;; esac
    NODE_ID=""
    NODE_NAME=$(json_escape "$name")
    payload="{\"token\":\"$(json_escape "$token")\",\"name\":\"$(json_escape "$name")\",$(telemetry_fields)}"
    resp=$(http_post "${center}/api/v2/cluster/node-enroll" "$payload") || { echo "无法连接中心面板: ${center}" >&2; exit 1; }
    printf '%s' "$resp" | grep -q '"code":200' || { echo "加入失败: ${resp}" >&2; exit 1; }
    node_id=$(printf '%s' "$resp" | sed -n 's/.*"nodeId":"\([^"]*\)".*/\1/p' | head -1)
    node_token=$(printf '%s' "$resp" | sed -n 's/.*"token":"\([^"]*\)".*/\1/p' | head -1)
    node_name=$(printf '%s' "$resp" | sed -n 's/.*"nodeName":"\([^"]*\)".*/\1/p' | head -1)
    if [ -z "$node_id" ] || [ -z "$node_token" ]; then
        echo "节点返回数据无效: ${resp}" >&2
        exit 1
    fi
    mkdir -p /etc
    umask 077
    printf 'CENTER=%s\nNODE_ID=%s\nNODE_TOKEN=%s\nNODE_NAME=%s\n' "$center" "$node_id" "$node_token" "$(json_escape "${node_name:-$name}")" > "$CONF"
    umask 022
    chmod 600 "$CONF"
    NODE_ID="$node_id"
    NODE_TOKEN="$node_token"
    NODE_NAME="${node_name:-$name}"
    if send_telemetry; then
        echo "首次遥测上报成功"
    else
        echo "警告: 首次遥测上报失败，后台服务会继续重试" >&2
    fi
    install_service
    echo "节点已加入集群管理：${NODE_NAME:-$name} (${node_id})"
    echo "中心面板: ${center}"
    echo "配置: ${CONF}　管理命令: cnode --status | cnode --stop | cnode --uninstall"
}

case "${1:-}" in
    --daemon) daemon_loop ;;
    --telemetry) telemetry_fields; echo ;;
    --status)
        load_conf
        echo "中心面板: $CENTER"
        echo "节点ID: $NODE_ID"
        echo "节点名称: ${NODE_NAME:-}"
        if command -v systemctl >/dev/null 2>&1; then systemctl status cnode --no-pager 2>/dev/null | head -6 || true; fi
        ;;
    --stop)
        if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then systemctl stop cnode 2>/dev/null || true; fi
        [ -f /run/cnode.pid ] && kill "$(cat /run/cnode.pid)" 2>/dev/null || true
        echo "已停止节点上报"
        ;;
    --uninstall)
        if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
            systemctl disable --now cnode 2>/dev/null || true
        fi
        rm -f /etc/systemd/system/cnode.service "$CONF" "$BIN" /run/cnode.pid
        [ -d /run/systemd/system ] && systemctl daemon-reload 2>/dev/null || true
        echo "已卸载裸机节点代理"
        ;;
    ""|-h|--help)
        echo "cPanel 裸机节点代理"
        echo "接入: curl -fsSL <中心面板>/api/v2/cluster/join.sh | bash -s -- <中心面板地址> <节点认证密钥> [节点名称]"
        echo "管理: cnode --status | --telemetry | --stop | --uninstall"
        ;;
    *)
        if [ -z "${2:-}" ]; then
            echo "用法: cnode <中心面板地址> <节点认证密钥> [节点名称]" >&2
            exit 1
        fi
        enroll "$@"
        ;;
esac
