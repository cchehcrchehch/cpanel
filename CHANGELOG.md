# Changelog

## 0.0.7

### 优化
- 移动端终端节点菜单改为左侧竖排显示（与桌面一致），不再堆叠到终端上方。

## 0.0.6

### 新增
- 终端左侧固定显示「节点」菜单（始终显示，无节点时显示“暂无其他集群节点”），点击节点切换该节点终端连接。

## 0.0.5

### 优化
- 终端显示区下方新增命令输入框（$ 提示符 + 发送按钮）：可输入整行命令回车发送，支持上下方向键快速调出历史命令。
- 移动端/小屏下命令输入框自动换行全宽显示。

## 0.0.4

### 优化
- 终端：工具栏新增字号调整（A-/A+，记忆本地设置）、全屏切换、一键复制输出、粘贴按钮；连接状态改为颜色徽章
- 终端新增快捷命令下拉（htop / df -h / free -h / ip a / docker ps / 失败服务 / 最近日志）
- 终端支持右键直接粘贴、标签页连接状态圆点、消息自动滚动仅在接近底部时跟随
- 移动端增加专用按键栏（Esc / Tab / Ctrl+C / Ctrl+D / 方向键），终端深色背景与聚焦高亮

## 0.0.3

### 优化
- AI 助手页面：新增「磁盘清理」「服务排查」快捷指令；工作台会话列表/消息区可独立滚动，输入框自动高度与发送按钮更清晰，快捷指令按钮悬浮反馈，移动端自适应单列布局。
- AI 网关页面：新增「复制网关地址」「复制请求示例」按钮；统计卡片网格化、API Key 提示更醒目、端点代码自动换行。
- AI 子导航标签改为胶囊样式，当前页高亮更明显；样式整体统一圆角/间距。

## 0.0.1

重新开始小版本迭代（不做 1.0 正式版）。

### 新增
- 新增 `sh/kjcy.sh`（v0.0.1）：查看系统信息、更新系统、更新系统软件包、安装 CPanel 面板、安装组网工具服务端（Meshlink 组网工具）。
- 版本号统一改为 0.0.1 起的小版本迭代体系。

## 0.9.3

首个版本：用 Go 标准库实现的单二进制服务器管理面板。

> 版本号定义为 0.9.3（1.0 正式版之前）；游戏服务器（Minecraft）相关的模块、路由、接口、界面与配置已全部移除。

### 架构

- core / agent 控制面与执行面分离：core 处理 `/api/v2/core/*`，其余 `/api/v2/*` 经 Unix Socket 反向代理到内嵌（或外部）agent。
- 统一响应 envelope `{code,message,data}`、全局 Recover/SecurityHeaders/AccessLog 中间件。
- 原子 JSON 文档存储（临时文件 + fsync + rename，0600 权限），按 `core.json` / `agent.json` 分域持久化。
- 任务引擎：子步骤、超时、失败逆序回滚、任务日志文件与内存列表。

### 认证与安全

- 会话 Cookie + CSRF Token；登录失败 5 次锁定 IP 5 分钟；可配置 IP 白名单（IP/CIDR）。
- 安全入口：配置后隐藏 `/`，通过 `/<entrance>` 登录；登录头校验 `EntranceCode`。
- API Key：随机 Key ID/Secret、AES-GCM 加密存储、HMAC-SHA256 / MD5 签名与时间窗校验、仅创建时返回一次 Secret。
- 操作日志与登录日志持久化；运行时诊断信息。
- 文件管理沙箱：根目录白名单、受保护路径（/proc、/sys、/dev、shadow、sudoers、数据目录等）、符号链接解析后二次校验、上传文件名校验、原子写保留权限。
- 备份恢复防路径穿越与符号链接逃逸；文件写入采用原子替换并保留权限。

### 功能

- 主机监控与 7 天历史采样（CPU/内存/Swap/磁盘/网络/负载/运行时长）。
- 文件管理：列表、读取/编辑、上传、下载、新建目录、重命名、删除。
- WebSocket + PTY 终端（Linux），支持 resize、粘贴与常用控制键。
- Docker 容器/镜像管理（CLI 封装，不依赖 Docker socket）。
- 应用商店（nginx、redis、mysql、postgres、mongo、wordpress），任务化安装/卸载，随机凭据生成与失败回滚。
- 网站（静态/反代）nginx 配置生成与 reload。
- 5 字段 Cron 计划任务：解析、持久化、启停、立即运行、调度执行与输出。
- tar.gz 备份创建/恢复/删除。
- 监听端口发现、iptables/nftables 规则添加、systemd 服务列表与操作。
- 内嵌单页 Web 面板（原生 JS/CSS，无外部资源）：页面布局（180px 竖向侧栏、42px 菜单卡片、主色内描边与左侧蓝条、卡片页签栏、移动端抽屉、登录页 1000×415 分栏、底部栏）、**左侧三级多层菜单（概览 → 网站服务 → 应用与容器 → 主机管理（文件与终端/系统管理）→ 集群管理 → AI 助手 → 运维工具 → 日志审计 → 系统；递归分组/折叠/搜索过滤/当前路径自动展开/收起态）**、概览、网站管理、应用商店、容器、文件管理、终端、**系统管理（进程过滤与 TERM/KILL、监听端口与防火墙规则、systemctl 服务启停）**、集群管理、AI 助手（模型服务/模型池/会话工作台/工具调用审批/AI 网关）、计划任务、备份、日志、设置。
- AI 助手与 AI 网关：模型服务支持 OpenAI 兼容（chat_completions/responses）、Anthropic、Gemini、Ollama；Base URL 安全校验（公网 HTTPS，内网/HTTP 需显式允许，重定向去除鉴权头）；API Key AES-GCM 加密存储并仅返回末四位；连接测试、模型发现与同步；模型池启用/停用/默认/推理/多模态标记；AI 设置（默认模型/审批模式/系统提示词/最大工具步数）；会话持久化（置顶/搜索/重命名/归档/删除）；固定工具注册表（只读：host_status、process_list、services_list、listening_ports、containers_list、cron_list、backups_list、cluster_hosts、files_list；写操作：process_kill、service_action、firewall_rule）自动执行读工具、写工具管理员审批（manual/auto，高风险始终确认）、已知 API Key 在回复与工具结果中脱敏、调用审计；OpenAI 兼容 AI 网关 `/api/v2/ai/gateway/v1/models` 与 `/api/v2/ai/gateway/v1/chat/completions`（支持 stream=true 合成 SSE，API Key 签名或会话鉴权）；MCP 扩展 services_list、listening_ports、cluster_hosts 工具。
- 文件管理器增强：快捷路径、递归搜索、新建文件、重命名、八进制权限修改、文件/目录复制、tar.gz/zip 压缩与解压（防路径穿越/符号链接/超限）、原有编辑上传下载删除。
- 终端多标签：新建/切换/关闭标签、分别保持 WebSocket PTY 会话与输出缓冲、重连、清屏；离开页面关闭全部连接。
- 网站 HTTPS：自签 ECDSA P-256 证书（SAN 多域名/IP，私钥 0600，域名变更重签、删除站点清理证书）、HTTPS 配置与强制跳转、站点编辑与配置查看。
- 容器扩展：镜像拉取/删除、网络与卷列表/创建/删除、Compose 项目保存/编辑/启动/停止/重启/删除（数据目录隔离、参数校验、假 docker 测试覆盖）。
- 数据库管理：MySQL/PostgreSQL/Redis 连接档案（密码 AES-GCM 加密、导入导出掩码）、TCP 连通测试、通过本机 CLI 执行 SQL/Redis 命令（密码经环境变量传递），新增 execx.RunEnv。
- 移除「告警通知」功能：删除后端告警引擎/渠道/登录失败告警钩子与接口、菜单与页面入口。
- AI 助手逻辑优化：新增 `/api/v2/core/ai/chat/stream` SSE 流式输出（status/retry/delta/message/tool_call/tool_result/approval/done 事件）；Provider 传输错误（429/502/503/504/超时/断连）自动重试两次并向前端报告；前端流式渲染与「停止」中止（AbortController）；上下文按完整轮次压缩（限制总字符、单消息分角色限额并标注、工具参数截短）；写操作审批在流中即时提示并保留审批卡片。
- 应用商店接入 Docker 商店：`POST /api/v2/apps/sync` 分页全量同步 Docker Hub 官方仓库（可配 `CPANEL_DOCKER_HUB_API` / `CPANEL_DOCKER_SYNC_LIMIT`），自动分类并去重内置应用；下载全部可用图标到 `app-icons-synced/`，无图标时回退内置图标集（并支持 `CPANEL_VENDOR_ICON_DIRS` 图标目录）；本机 Docker 容器自动识别为“本机已部署”并可卸载管理，安装时阻止重复部署；前端增加同步按钮/同步状态/错误提示。
- 虚拟化管理 Proxmox 风格升级：统一资源概览（KVM/LXC 运行数、vCPU/内存汇总）、搜索、新建 KVM 向导（qcow2+XML+可选 ISO，`qemu-img`+`virsh define`）、配置 XML 查看、ISO 列表接口。
- 应用商店完善：目录扩充至 14 个应用（Web/数据库/缓存/存储/工具/监控/开发）及中文描述/版本/标签/官网；新增 `/api/v2/apps/icon` 内置 SVG 应用图标（无外部 CDN）；新增 `/api/v2/apps/detail` 详情与已安装凭据/环境变量；安装时保存生成凭据并可回看，支持容器运行状态映射；前端新增搜索、分类筛选、仅看已安装、应用详情弹窗、图标卡片、安装任务自动刷新。
- 菜单调整：应用商店与 Docker（原容器）改为一级菜单，移除「应用与容器」分组，Docker 菜单名改用 Docker。
- AI 服务商与界面美化：新增常用 API 服务商预设（OpenAI / DeepSeek / 通义千问 / Moonshot / 智谱 / OpenRouter / Groq / 硅基流动 / Anthropic / Gemini / Ollama），自动填充协议与地址；新增手动添加模型 `/api/v2/core/ai/models/create` 及模型池手动模型表单（兼容不提供模型列表接口的服务商）；全局样式美化（卡片层次与标题强调、悬停阴影、表单聚焦环、表格悬浮、统计卡动效、滚动条与移动端适配）。
- AI 助手与 AI 网关拆分：左侧菜单新增「AI」分组（二级：AI 助手 / AI 网关）；AI 助手页增加内部分区页签（工作台 / 模型服务 / AI 设置）；AI 网关成为独立页面，含接口说明、网关开关/仅 API Key/限流、模型别名、调用统计与最近调用；原「面板设置」中的 API Key 管理迁入 AI 网关页（创建后一次性展示 Secret/Bearer、列表、删除），设置页仅保留面板/密码/运行时。
- AI 网关完善：新增 OpenAI 兼容 `/api/v2/ai/gateway/v1/responses`（非流式与 SSE 事件流）；Chat Completions 支持 tools 透传与 tool_calls 返回、真实 usage 估算；Bearer 鉴权 `Authorization: Bearer <keyId>:<secret>`（兼容 CPanel-* 签名头与登录会话）；模型别名范围与管理校验（防冲突）；`requireApiKey` 强制 API Key、按身份每分钟限流（Retry-After）、网关停用开关；调用统计（成功/失败/平均耗时/输入输出 tokens/按模型计数）；前端 AI 网关设置、别名管理与统计卡片。
- 虚拟化：KVM 虚拟机列表/启停/重启/暂停/恢复/强制停止/自启/删除定义与存储/快照 CRUD；LXC 容器列表（状态/IP）/创建/启停/重启/冻结/解冻/销毁；能力探测与前端页面，假 virsh/lxc 测试覆盖。
- 告警通知：规则（CPU/内存/磁盘阈值、连续采样、重复间隔、恢复通知、节点离线、登录失败）；渠道（Telegram/飞书/钉钉/企业微信/Webhook，凭据加密不回显，发送 6s 超时禁重定向）；本地历史与逐渠道投递；后台 30s 评估与立即检测；错误登录异步告警。
- cyjh.sh 双向互通：脚本新增 `--api <action>` 非交互调度与非交互换源；面板新增 `/cyjh/info`、`/cyjh/run` 白名单桥接（参数严格校验、无 shell 拼接、历史记录）；在「系统管理」内嵌脚本工具箱卡片（不单设菜单）；菜单去掉「应用管理」中间层，改为两级。
- 交互改良：自定义确认/输入/结果弹窗替代原生 confirm/prompt/alert（Escape/遮罩取消、Enter 确认）；文件编辑与面板设置表单未保存变更追踪（有修改才启用保存）；仪表盘手动刷新与页面隐藏暂停轮询；日志关键词实时过滤；侧栏菜单搜索；页签双击刷新；移动端抽屉与全局 Esc 关闭。
- 深色/浅色主题切换：独立浅/深色令牌（独立浅/深令牌 + prefers-color-scheme 回退），侧栏底部与登录页可切换并本地持久化。
- 集群管理（深度重写）：单状态文件 + 资源版本 `resourceVersion` 乐观锁；**一次性接入密钥**（`cpanel-join-v1.`）与 **动态接入密钥**（`cpanel-join-v2.`，可重复使用、删除撤销，密钥仅存哈希，展示前缀与最近使用）；均内置节点地址/接入凭据/节点名，中心端仅需粘贴一整串密钥；节点资料新增**分组**；GET hosts 返回**集群汇总**（节点总数/在线/降级/离线/平均延迟）；节点卡片可新窗口**打开面板**；旧 url+code 字段兼容；节点令牌哈希存储与只读遥测鉴权（记录最近使用）；10 秒快照缓存与并发刷新合并；online/degraded/offline 状态机；授权控制端/动态密钥管理；上限 100 节点 / 32 控制端 / 32 动态密钥。
- MCP 网关 `/mcp`：initialize / tools/list / tools/call（host_status、process_list、containers_list、files_list、cron_list、backups_list）。
- CLI：`serve`、`agent`、`version`、`user-info`、`reset-password`、`hashpw`。

### 测试

- 单元测试覆盖 auth、store、agent（文件沙箱/Cron/备份/任务回滚/HTTP）、core（登录/CSRF/API Key/安全入口/IP 锁定/集群接入与遥测）、ws 帧编解码。
- `go vet ./...`、`go build ./...`、`go test ./...` 全部通过。
