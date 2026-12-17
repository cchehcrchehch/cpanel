# cPanel 0.0.1

一个用 Go 标准库编写的服务器管理面板，融合 **1Panel 2.6.1** 与 **kPanel 0.4.0** 的架构思路与功能：控制面/执行面分离、统一响应与审计、会话/CSRF/API Key 多轨认证、统一任务与回滚、文件沙箱、Docker/应用/网站/计划任务/备份/防火墙。

- **零第三方依赖**：`go.mod` 只有 `module cpanel` 与 `go 1.23`，全部功能使用 Go 标准库实现。
- **单个二进制**：`cpanel serve` 同时提供控制面 HTTP 与内嵌 agent（Unix Socket）；也可 `cpanel agent` 独立运行。
- **内置 Web 面板**：`internal/web/assets` 通过 `go:embed` 打入二进制，无外部 CDN 请求。
- **版本**：`v0.0.1`（见 `internal/version/version.go` 与 `CHANGELOG.md`）。

## 功能总览

| 模块 | 能力 | 来源思路 |
|---|---|---|
| 控制面 core | 登录会话、CSRF、安全入口、IP 白名单、登录失败锁定、API Key（HMAC-SHA256 / MD5 签名 + AES-GCM 存储）、操作/登录审计日志、运行时信息 | 1Panel core |
| agent 执行面 | 通过 Unix Socket 提供业务 API，core 以反向代理转发 `/api/v2/*`（`/api/v2/core/*` 由 core 自行处理） | 1Panel core/agent 拆分 |
| 主机监控 | CPU/内存/Swap/磁盘/网络/负载/运行时长，30 秒采样并持久化 7 天历史 | 1Panel monitor + kPanel procstats |
| 文件管理 | 目录浏览/快捷路径/搜索、读取编辑（原子写入并保留权限）、下载上传、新建目录/文件、重命名、权限修改、复制、tar.gz/zip 压缩与解压（防路径穿越与链接）、删除；根目录白名单、受保护路径、符号链接逃逸防护 | 1Panel files + kPanel 安全边界 |
| 终端 | WebSocket + PTY 多标签会话（可新建/切换/关闭/重连、清屏、resize/粘贴/Ctrl 组合键），core 代理透传 Upgrade | 1Panel terminal + kPanel 多会话 |
| Docker/容器 | 容器列表/启停/重启/暂停/删除/日志；镜像列表/拉取/删除；网络列表/创建/删除；卷列表/创建/删除；Compose 项目保存/编辑/启动/停止/重启/删除（数据目录隔离，基于 `docker` CLI） | 1Panel container + kPanel Docker |
| 应用商店 | 内置应用目录（nginx/redis/mysql/postgres/mongo/wordpress），任务化安装/卸载，自动生成随机凭据，失败回滚 | 1Panel app store |
| 网站 | 静态/反向代理站点注册与编辑，nginx 配置生成与 reload；HTTPS 自签证书（ECDSA P-256，SAN 支持多域名/IP，私钥 0600，域名变更自动重签）、强制 HTTP→HTTPS 跳转、配置查看 | 1Panel website |
| 数据库 | 数据库连接档案（MySQL / PostgreSQL / Redis，密码 AES-GCM 加密且不回显）、TCP 连通性测试、通过本机 mysql/psql/redis-cli 执行查询（密码仅通过环境变量传递，不进入 argv） | 1Panel database |
| 计划任务 | 5 字段 Cron 解析（`*`、`*/n`、范围、列表），持久化、启停、立即运行、输出留存 | 1Panel cronjob |
| 备份 | tar.gz 打包/恢复/删除（恢复路径逃逸与符号链接防护），任务化执行 | 1Panel backup |
| 防火墙/服务 | 系统管理页：进程过滤与 TERM/KILL、监听端口发现与 iptables/nft 规则、systemd 服务列表与启停、只读系统信息与工具箱（主机/内存/Swap/DNS/时区、SSH 配置、网卡、挂载点） | 1Panel firewall/host + kPanel SystemCenter |
| 任务引擎 | 子步骤 + 超时 + 失败逆序回滚 + 日志文件，支持同步/异步 | 1Panel task |
| 集群管理 | 本机自动入列；两种接入密钥：**一次性接入密钥**（`cpanel-join-v1.`，5 分钟、仅用一次，失败按 IP 锁定）与 **动态接入密钥**（`cpanel-join-v2.`，可被多个中心重复使用，删除撤销）；均内置节点地址与节点名，中心端只需粘贴一整串密钥；节点令牌哈希鉴权只读遥测；节点资料（显示名称/备注/分组/到期日期/价格）；资源版本乐观锁；10 秒快照缓存与并发合并；online/degraded/offline 状态机；集群汇总（总数/在线率/异常/平均延迟）；授权控制端与动态密钥管理；节点卡片可新窗口打开节点面板；上限 100 节点 / 32 控制端 / 32 动态密钥 | 1Panel frontend + KPanel 集群规范 + qdpanel 动态密钥思路 |
| MCP 网关 | `/mcp` JSON-RPC（initialize / tools/list / tools/call），工具：host_status、process_list、services_list、listening_ports、cluster_hosts、containers_list、files_list、cron_list、backups_list | 1Panel MCP |
| 告警通知（1Panel Pro 等价） | 规则：CPU/内存/磁盘阈值（连续采样、重复间隔、恢复通知）、节点离线、登录失败；渠道：Telegram、飞书、钉钉、企业微信、Webhook（凭据 AES-GCM 加密、不回显）；本地告警历史与逐渠道投递结果；立即检测；后台 30 秒评估 | 1Panel Pro alert + KPanel 通知设计 |
| cyjh.sh 双向互通 | `sh/cyjh.sh --api` 非交互调度层；面板「系统管理」内嵌脚本工具箱（白名单动作：系统信息、BBR、端口、Swap、软件源、软件包、服务、Docker、系统更新/清理），参数严格校验、无 shell 拼接、历史记录；脚本与面板共享 iptables/sysctl/systemd/apt 真实主机状态 | KPanel 与 kejilion.sh 双端互通方法 |
| AI 助手 / AI 网关 | **模型服务**：OpenAI 兼容（chat_completions / responses）、Anthropic、Gemini、Ollama；Base URL 安全校验（公网 HTTPS，内网/HTTP 需显式允许，重定向去鉴权）；API Key AES-GCM 加密仅返回末四位；测试连接与模型发现/同步。**模型池**：启用/停用/默认模型/推理/多模态标记。**AI 工作台**：会话持久化（置顶/搜索/重命名/归档/删除）、固定工具注册表（host_status、process_list、services_list、listening_ports、containers_list、cron_list、backups_list、cluster_hosts、files_list，及写工具 process_kill、service_action、firewall_rule）、读工具自动执行、写工具管理员审批（manual/auto，高风险始终确认）、回复与工具结果中的已知 API Key 脱敏、调用审计。**AI 网关**：`GET /api/v2/ai/gateway/v1/models`、`POST /api/v2/ai/gateway/v1/chat/completions`（OpenAI 兼容，支持 stream=true 合成 SSE，API Key 签名或登录会话鉴权），按 `providerId/modelId` 或唯一模型名路由。 | 1Panel AI 工具/模型服务/MCP + kPanel AI 工作台（工具审批/脱敏） |
| Web 面板 | 1Panel 风格壳层：180px 竖向侧栏、**两级菜单**（概览 → 网站管理 → 数据库 → 应用与容器 → 主机管理 → 集群管理 → AI 助手 → 运维工具 → 日志 → 系统；分组折叠、菜单搜索过滤、当前路径自动展开、收起态图标模式）、卡片页签栏（双击刷新/可关闭）、移动端抽屉、底部栏；深色/浅色主题切换（1Panel 暗色令牌 + kPanel 双色板）；交互：自定义确认/输入/结果弹窗、未保存变更提示与按钮禁用、隐藏页暂停刷新、日志关键词过滤；概览、网站管理、数据库、应用商店、容器、文件管理、终端、系统管理（进程/端口防火墙/服务/系统信息）、集群管理、AI 助手（模型服务/模型池/工作台/网关）、计划任务、备份、日志、设置 | 1Panel 2.6.1 frontend + kPanel 经典菜单顺序与交互风格 |

## 架构

```
                  浏览器 (内置单页 Web UI)
                        │  HTTP + Cookie/CSRF  或  API Key 签名
                        ▼
        ┌────────────────────────────────────┐
        │            cpanel (core)           │
        │ auth/session/CSRF/entrance/API Key │
        │ 审计日志 · 设置 · 运行时 · MCP 网关 │
        └───────────────┬────────────────────┘
                        │ /api/v2/*（非 /core）反向代理
                        │ Unix Socket: $CPANEL_DATA/agent.sock (0600)
                        ▼
        ┌────────────────────────────────────┐
        │        agent (同进程内嵌/独立)      │
        │ 主机监控 · 文件 · 终端 · Docker     │
        │ 应用 · 网站 · 定时任务 · 备份       │
        │ 防火墙 · 服务 · 任务            │
        └────────────────────────────────────┘
```

- **响应约定**：HTTP 200 + `{ "code": 200, "message": "", "data": {...} }`（1Panel 风格）；错误码用于区分 400/401/403/404/429/500。
- **认证方式**：
  - 会话 Cookie `cpanel_session`（HttpOnly、SameSite=Lax）+ `X-CSRF-Token`（非安全方法必填）。
  - API Key：`CPanel-Token: hex(HMAC-SHA256(secret, "cpanel:"+timestamp))`，`CPanel-Timestamp`，`CPanel-Key-ID`；同时兼容 `md5("cpanel"+secret+timestamp)`。
- **安全入口**：设置后可隐藏 `/`；从 `/<entrance>` 打开页面并登录（登录请求携带 `EntranceCode`）。
- **数据存储**：数据目录下 `core.json`、`agent.json`（原子写入 0600）、`history.json`、`backups/`、`logs/tasks/`、`nginx/sites/`。
- **文件沙箱**：默认根为 `/`（由 `CPANEL_FILE_ROOTS` 配置，冒号分隔）；`/proc`、`/sys`、`/dev`、`/etc/shadow`、`/etc/gshadow`、`/etc/sudoers*`、数据目录与 agent socket 始终受保护；符号链接解析后再次校验。

## 快速开始

```sh
cd cpanel
go build -o cpanel-bin ./cmd/cpanel
./cpanel-bin serve --data ./data --addr 127.0.0.1:9999
```

首次启动会生成随机 admin 密码，输出在控制台、并写入 `data/initial-password.txt`：

```sh
./cpanel-bin user-info --data ./data     # 查看地址、初始密码
./cpanel-bin reset-password --data ./data --password 'your-long-password'
```

打开 `http://127.0.0.1:9999/` 登录。建议首次登录后在「设置」中修改密码、按需配置安全入口与 IP 白名单。

### 子命令

| 命令 | 说明 |
|---|---|
| `cpanel [serve] [--data DIR] [--addr ADDR] [--home DIR] [--external-agent]` | 启动核心与内嵌 agent（`--external-agent` 表示不内嵌，连接已有 socket） |
| `cpanel agent [--data DIR] [--addr 127.0.0.1:8099] [--token TOKEN]` | 独立运行 agent（TCP），设置 `--token` 后请求需带 `X-CPanel-Agent-Token` |
| `cpanel version` | 输出 `cPanel 0.0.1` |
| `cpanel user-info [--data DIR]` | 查看面板信息与尚未修改的初始密码 |
| `cpanel reset-password [--data DIR] [--name admin] [--password PASS]` | 重置密码（为空则随机生成并打印） |
| `cpanel hashpw [--password PASS]` | 生成 PBKDF2-SHA256 密码哈希 |

### 环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `CPANEL_HOME` | `/opt/cpanel` | 基础目录 |
| `CPANEL_DATA` | `$CPANEL_HOME/data` | 数据目录 |
| `CPANEL_ADDR` | `127.0.0.1:9999` | 监听地址 |
| `CPANEL_SOCKET` | `$CPANEL_DATA/agent.sock` | agent Unix Socket |
| `CPANEL_FILE_ROOTS` | `/` | 文件管理允许的根（冒号分隔） |
| `CPANEL_PASSWORD` | （随机生成） | 首次初始化时的 admin 密码 |
| `CPANEL_AGENT_TOKEN` | 空 | 独立 agent 的共享令牌 |

## 主要 API

除登录与 `/mcp` 外，`/api/v2/*` 均需认证；`/api/v2/core/*` 由 core 处理，其余转发 agent。

**core**

- `POST /api/v2/core/auth/login`、`POST /api/v2/core/auth/logout`
- `GET  /api/v2/core/auth/current`、`POST /api/v2/core/auth/password`
- `GET|POST /api/v2/core/settings`
- `GET /api/v2/core/api-keys`、`POST /api/v2/core/api-keys/create`、`POST /api/v2/core/api-keys/delete`
- `GET /api/v2/core/logs/operations`、`GET /api/v2/core/logs/login`
- `GET /api/v2/core/runtime`
- 集群管理：`GET|POST /api/v2/core/cluster/hosts`（`POST` 接受 `key` 一整串接入密钥，`?refresh=1` 强制刷新，返回 `summary` 汇总）、`POST /api/v2/core/cluster/hosts/update`（含 `group`）、`POST /api/v2/core/cluster/hosts/delete`、`POST /api/v2/core/cluster/enroll-code`（一次性密钥）、`GET|POST /api/v2/core/cluster/join-keys`、`POST /api/v2/core/cluster/join-keys/delete`（动态密钥）、`GET /api/v2/core/cluster/tokens`、`POST /api/v2/core/cluster/tokens/delete`；节点侧公开接口：`POST /api/v2/cluster/enroll`（`code` 一次性码或 `accessKey` 动态密钥）、`GET /api/v2/cluster/telemetry`（`X-CPanel-Cluster-Token`）
- AI 助手 / 网关：`GET /api/v2/core/ai/overview`、`GET /api/v2/core/ai/providers`、`POST /api/v2/core/ai/providers/create|update|delete|test|sync`、`GET /api/v2/core/ai/models`、`POST /api/v2/core/ai/models/update|delete`、`GET|POST /api/v2/core/ai/settings`、`GET /api/v2/core/ai/sessions`、`POST /api/v2/core/ai/sessions/create|update|delete`、`GET /api/v2/core/ai/sessions/detail`、`POST /api/v2/core/ai/chat`、`POST /api/v2/core/ai/approvals/action`、`GET /api/v2/core/ai/invocations`；OpenAI 兼容网关：`GET /api/v2/ai/gateway/v1/models`、`POST /api/v2/ai/gateway/v1/chat/completions`（模型按 `providerId/modelId` 或唯一模型名；使用 API Key 签名头或登录会话鉴权）
- `POST /mcp`（JSON-RPC 2.0，API Key 签名认证）

**agent（经 core 代理访问）**

- 主机：`GET /api/v2/hosts/monitor`、`GET /api/v2/hosts/history?metric=cpu&hours=1`
- 进程：`GET /api/v2/processes`、`POST /api/v2/processes/kill`
- 文件：`GET /api/v2/files/list|read|download|roots`、`POST /api/v2/files/write|mkdir|rename|delete|upload`
- 终端：`GET /api/v2/terminal/ws`（WebSocket，二进制输出）
- 容器：`GET /api/v2/containers`、`POST /api/v2/containers/action`、`GET /api/v2/containers/logs`、`GET /api/v2/images`
- 应用：`GET /api/v2/apps`、`POST /api/v2/apps/install|uninstall`
- 网站：`GET|POST /api/v2/websites`、`POST /api/v2/websites/delete`
- 计划任务：`GET|POST /api/v2/cronjobs`、`POST /api/v2/cronjobs/delete|toggle|run`
- 备份：`GET /api/v2/backups`、`POST /api/v2/backups/create|restore|delete`
- 防火墙/服务：`GET /api/v2/firewall/ports`、`POST /api/v2/firewall/rule`、`GET /api/v2/services`、`POST /api/v2/services/action`
- 任务：`GET /api/v2/tasks`

## 目录结构

```
cpanel/
├── cmd/cpanel/main.go          # CLI 与服务启动、内嵌 agent socket
├── internal/
│   ├── version/                # 名称与版本 0.0.1
│   ├── config/                 # 环境变量/路径
│   ├── store/                  # 原子 JSON 文档存储
│   ├── httpx/                  # 统一响应、中间件（Recover/Headers/AccessLog）
│   ├── auth/                   # PBKDF2 密码、令牌、API Key 签名与 AES-GCM
│   ├── core/                   # 控制面：路由、认证、会话、审计、代理、MCP、Web
│   ├── agent/                  # 执行面：主机/文件/终端/Docker/应用/网站/定时/备份/防火墙/任务
│   ├── ws/                     # 最小 RFC6455 WebSocket 服务端实现
│   ├── ptyx/                   # Linux PTY
│   ├── execx/                  # 带超时的命令执行
│   └── web/assets/             # 内嵌单页 Web 面板
├── Makefile
├── CHANGELOG.md
└── README.md
```

## 开发与测试

```sh
make test    # go test ./...
make vet     # go vet ./...
make build   # 生成 cpanel-bin
```

测试覆盖：密码哈希与策略、API Key 签名/加密、JSON 存储持久化与原子写、文件沙箱（遍历/受保护路径/符号链接逃逸/上传文件名）、Cron 表达式与任务生命周期、行级备份/恢复及恶意归档拦截、任务回滚、WebSocket 帧编解码、core 登录/CSRF/API Key/安全入口/IP 锁定、集群接入密钥编码解析/遥测鉴权/版本冲突/节点资料/降级状态/缓存/接入限流、agent HTTP 路由（监控/文件）。

## v0.0.1 范围说明

- 所有功能以单机单管理员（admin）为模型；集群管理为只读概要联邦（中心端主动轮询节点），不包含多主机远程终端/文件代理与通知中心（后续版本可基于现有集群状态与授权模型扩展）。
- Web 界面采用 1Panel 2.6.1 的布局与视觉规范（浅色/深色双色板），纯原生 JS/CSS 内嵌实现，无前端构建链与外部 CDN。
- Docker / systemd / nginx / iptables 能力按宿主可用性探测，缺失时返回明确提示而不是假装成功。
- 终端 PTY 仅 Linux 支持；Windows/macOS 构建时终端会返回不支持提示。
- 密码哈希使用标准库实现的 PBKDF2-SHA256（120000 次），未引入 argon2 依赖。
- 建议部署在回环地址或 VPN/内网之后；面向公网前请配置安全入口、强密码与 TLS 反向代理。
