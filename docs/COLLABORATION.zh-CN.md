# AgentMesh 项目协作文档

**状态：** 当前工作分支的可交接基线（2026-11-26）
**工作树：** `C:/Users/17hwliao/Documents/ChatGPT/agent网关/_agentmesh_repo`
**分支 / 生成时 HEAD：** `codex/local-host-privacy` / `43b4b6e`
**基线：** `master` / `6f9ab49`
**适用范围：** 单机控制面、本机资源集成和本地边界模拟；不包含真实局域网、公网或生产发布。

本文用于新协作者或新 Agent 快速接手。它只描述当前工作树里已经有代码、测试或验收记录的能力；设计稿、路线图和“建议下一步”不等于已交付。

## 0. 一句话定位

AgentMesh 是一个 Go 模型网关：数据面继续复用现有 `gateway / router / provider`，新增的 `standalone` 控制面负责在本机管理 Provider、模型、Key、路由、用量、脱敏和本机 Agent 资源，并把配置编译成不可变 Snapshot 热加载。

它不是：

- 对 magpie 的代码复制或 UI 复刻。
- 已完成的公网中转站。
- 订阅 OAuth 账号池。
- 通用 JS 插件运行时。
- 生产级多副本高可用系统。

## 1. 当前可信基线

| 项目 | 当前事实 |
| --- | --- |
| 仓库工作树 | `C:/Users/17hwliao/Documents/ChatGPT/agent网关/_agentmesh_repo`（指向 `.../实习/work/AgentMesh-control-plane`） |
| 分支 | `codex/local-host-privacy` |
| 生成时 HEAD | `43b4b6e feat: add S3.5f-j local workbench capabilities` |
| 上游基线 | `master` / `6f9ab49` |
| 工作树状态 | 本文生成前干净；本文档会形成一次新的 `docs` 提交，实际提交号用 `git log -1 -- docs/COLLABORATION.zh-CN.md` 查看 |
| 远端状态 | 本分支未推送；未创建 PR、标签或 Release |
| 主工作区 | `.../实习/work/AgentMesh` 的 `feat/free-tier-catalog` 免费池改动未提交，**不要触碰、重置或覆盖** |

许可证：AgentMesh 为 GPL-3.0-only。参考项目 magpie 为 MIT；只借鉴产品边界，不复制其代码、UI 或资源文件。

## 2. 系统全貌

### 2.1 两种运行模式

| 模式 | 启动方式 | 存储 | 用途 |
| --- | --- | --- | --- |
| 企业模式 | `go run ./cmd/api` | MySQL + Redis + Casdoor | 原有租户、账本、控制台和部署路径，本分支没有重写 |
| 单机模式 | `go run ./cmd/api --standalone --data-dir .\data` | SQLite + 本地 `master.key` | 无 MySQL/Redis 的本机控制和调用 |

企业模式仍是原有代码路径；本轮能力与验收集中在 standalone。

### 2.2 控制面与数据面

```text
浏览器（loopback）
  → Admin listener 127.0.0.1:18081/admin/
  → Admin API（session + CSRF + Origin）
  → SQLite catalog
  → 校验并编译不可变 Snapshot
  → atomic.Pointer 替换

客户端（Bearer Key）
  → Data listener 127.0.0.1:18080
  → 鉴权 / Principal
  → 中间件改写（模型映射、系统提示）
  → 脱敏
  → 配额 / 路由组 / 冷却
  → Provider Adapter / SSE
  → 用量、审计、冷却记录
```

关键不变量：

1. 控制面写数据库，数据面每请求只读 Snapshot，不在热路径查 SQLite。
2. Snapshot 编译失败时事务回滚，旧 Snapshot 继续服务。
3. 冷却、窗口计数、用量和审计是进程/数据库运行状态，不塞进 Snapshot。
4. 管理面与数据面是两个独立 listener；数据面不挂 `/admin`。
5. 本分支的 listener 校验只接受 loopback。

### 2.3 数据面接口

| 接口 | 状态 |
| --- | --- |
| `POST /v1/chat/completions` | 已实现，支持流式和非流式 |
| `GET /v1/models` | 已实现，按 Key 白名单过滤 |
| `POST /v1/messages` | Anthropic Messages 兼容子集，供 Claude Code 使用 |
| `POST /v1/messages/count_tokens` | 本地近似计数 |
| `POST /v1/responses` | Responses 子集，不含 tools/previous_response_id 等 |
| `GET /healthz` | 存活检查 |
| `GET /readyz` | 就绪检查，依赖 catalog 和可用模型/路由组 |

### 2.4 管理面接口

| 范围 | 接口 |
| --- | --- |
| 会话与状态 | `POST /admin/session`、`GET /admin/state` |
| 服务商 | `/admin/providers`、`/test`、`/discover` |
| 模型 | `/admin/models` |
| 接入 Key | `/admin/client-keys`、`/rotate` |
| 路由 | `/admin/routing-groups` |
| 用量 | `/admin/usage` |
| 脱敏 | `/admin/privacy`、`/admin/privacy/test` |
| 插件中间件 | `/admin/middleware` |
| 审计 | `/admin/audit` |
| 本机资源 | `/admin/host/agents`、`/admin/host/scan`、`/admin/host/local-models/*` |
| Agent 配置 | `/admin/agents`、`/preview`、`/apply`、`/rollback`、`/backups` |
| 会话索引 | `/admin/sessions`、`/admin/sessions/{source}/{id}` |
| 资源库 | `/admin/library`、`/preview`、`/apply`、`/rollback` |

管理写操作统一要求 session、CSRF 和同源 Origin；默认 loopback 模式自动建立本机会话，不需要手工输入 admin token。`--require-admin-token` 可恢复显式 Token 模式。

## 3. 模块地图

### 3.1 单机控制面

| 模块 | 职责 | 入口 |
| --- | --- | --- |
| `cmd/api` | CLI、两种运行模式、standalone 参数 | `cmd/api/main.go` |
| `internal/standalone` | App、两个 listener、Snapshot、管理 API、UI、请求中间件 | `internal/standalone/` |
| `internal/catalog` | SQLite schema、Provider/模型/Key/路由/用量/隐私/中间件/资源库 | `internal/catalog/` |
| `internal/identity` | Principal、Kind、Scope、context | `internal/identity/` |
| `internal/secrets` | AES-256-GCM、主密钥 keyring、AAD、掩码 | `internal/secrets/` |

### 3.2 数据面复用

| 模块 | 职责 |
| --- | --- |
| `internal/gateway` | HTTP 路由、Chat/Messages、SSE、错误归一化、trace |
| `internal/router` | 首包前尝试、首包后不切换、fallback |
| `internal/provider` | Provider 边界、ChatRequest/Chunk、工具和图片能力 |
| `internal/provider/ark` | OpenAI 兼容 Adapter |
| `internal/provider/ollama` | Ollama Adapter |
| `internal/auth`、`internal/tenant` | 企业模式身份与租户 |
| `internal/reservation`、`internal/billing` | 企业模式配额预留与账本 |
| `internal/ratelimit`、`internal/observability` | 限流与 trace |
| `internal/semanticcache` | 显式开启的语义缓存 |

### 3.3 本机资源与安全

| 模块 | 职责 |
| --- | --- |
| `internal/hostscan` | 只读发现本机 Agent 安装，拒绝 symlink/junction/reparse |
| `internal/localmodels` | 只读发现 loopback 上的 Ollama / LM Studio |
| `internal/agentconfig` | Codex / Claude Code / OpenCode 配置预览、原子写、备份、回滚；Gemini CLI 只读 |
| `internal/agentsessions` | 只读索引 Codex / Claude / Gemini / OpenCode 会话元数据 |
| `internal/privacy` | 规则检测、占位符、流式还原 |
| `internal/library` | instruction 托管块、预览、原子写、回滚 |
| `internal/mockopenai` | 测试用 OpenAI 兼容上游 |

### 3.4 工作台页面

侧栏顺序：概览、Agents、会话、资源库、服务商、模型目录、路由组、用量、脱敏、插件、本机资源、接入 Key。

静态文件位于 `internal/standalone/ui/`，由 `embed` 打包进二进制；没有独立 Node 构建步骤。

## 4. 已交付阶段

| 阶段 | 内容 | 证据 |
| --- | --- | --- |
| S0 | 免费池隔离决策、聚焦 Review、可信基线 | [S0](acceptance/S0.md)、[决策 005](../decisions/005-standalone-control-plane.md)、[决策 006](../decisions/006-free-pool-isolation.md) |
| S1a | SQLite catalog、Provider CRUD、模型发现/测试、Snapshot、本机 Key | [S1a](acceptance/S1a.md) |
| S1a 工作台 | 免手工 Token 的 loopback 管理会话、侧栏工作台 | [S1a 工作台](acceptance/S1a-local-workbench.md)、[决策 008](../decisions/008-local-admin-auto-session.md) |
| S1b | 多设备 Key、撤销、轮换、最后使用时间、基础限额字段 | [S1b](acceptance/S1b.md) |
| S2 | 路由组、首包前 fallback、冷却、用量、RPM/白名单 | [S2](acceptance/S2.md) |
| S2.5 | Responses 子集 | [S2.5](acceptance/S2.5.md) |
| S3 | 双实例 Remote AgentMesh、设备 Key 隔离、自签 TLS 的 `tls_insecure` | [S3](acceptance/S3.md) |
| S3.5a | 只读 Agent 扫描、Ollama/LM Studio 发现与导入 | [S3.5a](acceptance/S3.5a.md) |
| S3.5b | 可复制的 OpenCode 接入片段 | [S3.5b](acceptance/S3.5b-config-snippet.md) |
| S3.5c | 占位符基础能力 | [S3.5c](acceptance/S3.5c-placeholders.md) |
| S3.5d | 订阅适配器授权边界调研 | [S3.5d](acceptance/S3.5d-authorization.md) |
| S3.5e | RFC1918 地址校验 | [S3.5e](acceptance/S3.5e-address-validation.md) |
| S3.5f | Codex / Claude Code / OpenCode 配置读写回滚，Anthropic Messages | [S3.5f](acceptance/S3.5f-agent-adapters.md)、[决策 009](../decisions/009-local-agent-adapters.md) |
| S3.5g | 请求脱敏、阻止模式、跨 SSE 事件还原 | [S3.5g](acceptance/S3.5g-privacy-masking.md)、[决策 010](../decisions/010-privacy-masking.md) |
| S3.5h | 只读本机会话索引与恢复命令 | [S3.5h](acceptance/S3.5h-sessions.md)、[决策 011](../decisions/011-local-session-index.md) |
| S3.5i | instruction 资源库、托管块、预览/应用/回滚 | [S3.5i](acceptance/S3.5i-library-instructions.md)、[决策 012](../decisions/012-library-managed-instructions.md) |
| S3.5j | Go 原生请求中间件：模型映射、系统提示 | [S3.5j](acceptance/S3.5j-plugins-middleware.md)、[决策 013](../decisions/013-native-request-middleware.md) |
| S3.6（部分） | 数据目录单写者锁 | [S3.6](acceptance/S3.6-directory-lock.md) |
| S4（本地模拟） | 管理隔离、TLS 包装、IP/并发/体积/日 token 限制、审计、备份恢复 | [S4 本地模拟](acceptance/S4-local-simulation.md) |

完整复验命令见 [阶段复验入口](acceptance/README.md)。每个阶段文档都写明了实际覆盖范围和未覆盖项，引用能力时以文档边界为准。

## 5. 运行与验证

### 5.1 启动 standalone

```powershell
cd "C:\Users\17hwliao\Documents\ChatGPT\agent网关\_agentmesh_repo"
go run ./cmd/api --standalone --data-dir .\data
```

默认地址：

- 数据面：`http://127.0.0.1:18080`
- 管理面：`http://127.0.0.1:18081/admin/`

首次启动：

- 管理页在 loopback 上自动建立本机会话，不打印 admin token。
- `local` Key 只在管理页初始化面板展示一次。
- 重启前未复制 Key 时，可使用 `--rotate-local-key` 生成新 Key。
- 需要显式 Token 时使用 `--require-admin-token`；恢复 Token 使用 `--reset-admin-token`。

数据目录内容：

```text
data/
  catalog.db
  master.key
  agentmesh.lock
  agent-backups/
  library-backups/
```

`catalog.db` 与 `master.key` 必须一起备份；只备份其中一个会导致 Provider 凭据无法解密。

### 5.2 最小调用闭环

1. 打开 `http://127.0.0.1:18081/admin/`。
2. 在“服务商”添加 OpenAI 兼容上游，执行模型发现。
3. 在“模型目录”启用模型。
4. 在“接入 Key”复制本机 Key。
5. 调用：

```powershell
curl.exe http://127.0.0.1:18080/v1/chat/completions `
  -H "Authorization: Bearer <local-key>" `
  -H "Content-Type: application/json" `
  -d '{"model":"<provider>/<model>","stream":true,"messages":[{"role":"user","content":"hello"}]}'
```

### 5.3 验证命令

```powershell
$env:GOMEMLIMIT='3GiB'
go test -count=1 ./internal/...
go vet ./internal/... ./cmd/api
go build -o $env:TEMP\agentmesh-api.exe ./cmd/api
node --check internal/standalone/ui/app.js
git diff --check
```

最近一次记录（2026-11-21）：`./internal/...` 全部通过；`go vet`、`go build`、`node --check` 通过；`git diff --check` 只有既有 LF/CRLF 警告，无 whitespace error。

已知环境限制：

- Windows 上 `go test ./...` 可能在 `cmd/local-benchmark` 链接阶段因本机内存不足失败；不能把它写成“全仓在 Windows 通过”。
- 当前 Windows 环境无法完成 `go test -race`（cgo 构建失败）；race 需要在有可用 C 工具链的 Linux/CI 执行。
- 所有 Provider 验收使用 `mockopenai` / `httptest`；没有调用真实付费 Provider。

## 6. 协作约定

### 6.1 Git 与工作区

1. 只在本工作树开发；不要修改、重置或清理主工作区 `.../实习/work/AgentMesh` 的 `feat/free-tier-catalog` 未提交改动。
2. 一个连贯任务沿用 `codex/local-host-privacy`；只有需要隔离的独立改动才新建分支。
3. 本地提交可以按任务进行；推送、PR、合并、标签和 Release 必须获得用户明确授权。
4. 不把 `data/`、`catalog.db`、`master.key`、备份目录、日志、exe 或临时测试数据加入 Git。

### 6.2 设计边界

1. 数据面不重写；新增能力优先以控制面、Snapshot 或 Adapter 形式接入。
2. Snapshot 只放不可变配置；冷却、计数、审计、最后使用时间不要放进去。
3. 默认 loopback；真实 LAN/公网需要独立设计、显式开关、管理面隔离和真机验收，不能用本地模拟替代。
4. 默认不引入 Bun/JS 插件运行时；扩展中间件先走 Go 原生实现和评审。
5. Provider 凭据只存密文；UI 和日志只出现掩码；任何验收文档不得包含真实 Key。
6. 不把 mock、loopback、`httptest` TLS 或单机 SQLite 写成真实设备、公网或生产级能力。

### 6.3 新增一个功能切片的流程

1. 若改变架构边界，先写 `decisions/NNN-*.md`。
2. 在 `specs/` 下补范围、不变量和任务清单。
3. 实现代码和最小自动测试；先跑包级测试，再跑 `./internal/...`。
4. 新建 `docs/acceptance/<阶段>.md`，记录实际命令、结果、覆盖边界和未覆盖项。
5. 更新 [文档导航](README.md)、[阶段复验入口](acceptance/README.md) 和 [magpie 功能对照](magpie-feature-parity.zh-CN.md) 中对应状态。
6. 跑完整验证后本地提交；没有授权不推送。

## 7. 已知缺口

| 优先级 | 缺口 | 当前事实 |
| --- | --- | --- |
| P0 | 真实局域网与公网 | 只有 loopback 双实例模拟；没有 `0.0.0.0`/RFC1918 绑定、真实 TLS listener、反代、可信代理、mDNS/二维码 |
| P0 | 企业模式回归 | MySQL/Redis/Casdoor 路径未在本分支重新验收 |
| P1 | 配额硬上限 | RPM 是检查后记录，不是原子 `Reserve → Settle`；并发可能穿透 |
| P1 | 路由策略 | 只有 priority + 首包前 fallback；权重不构成已验收的加权调度，没有 `smart/order/rotate/usage/pace`、嵌套组或 intent routing |
| P1 | 插件系统 | 只有 Go 原生 `onRequest` 的模型映射和系统提示；没有 `onEvent`/`onResponse`、插件 Provider、市场、权限模型 |
| P1 | 资源库 | 只有全局 instruction；没有 MCP server、skill、subagent、per-project 或冲突合并 |
| P2 | 脱敏 | 规则检测；没有 local model、per-Key profile、OCR、`warn` 动作或独立 Responses/Anthropic 专项验收 |
| P2 | 会话 | 只读元数据；没有正文搜索、成本、终端打开或会话粘性 |
| P2 | 用量与成本 | 没有价格表、货币成本、缓存/推理 token 拆分或账单 |
| P2 | 备份 | 目录级 `catalog.db` + `master.key` 备份；没有加密 `.agmbackup`、校验和、原子恢复演练 |
| P3 | 协议与生态 | 没有 Gemini 原生协议、完整 Responses、Anthropic 全字段、SDK 或客户端接入导出 |
| P3 | Provider 生态 | 没有内置预设、订阅 OAuth、models.dev 元数据、每 Key 独立代理 |

## 8. 建议下一步

如果目标是“本机可用”，当前阶段可以收尾；如果要继续推进，建议顺序：

1. **真实部署边界**：显式 LAN 开关、管理面继续 loopback、真实双机验收，再做 TLS/反代/公网。
2. **配额与路由硬化**：原子预留、并发硬限额、真实加权调度和重启后的冷却回归。
3. **插件扩展**：`onResponse`/`onEvent`、Provider 预设与配置导入；第三方运行时单独评审。
4. **资源库扩展**：MCP server、skill、subagent；继续保持预览、托管块和回滚。
5. **成本与备份**：价格表、成本上限、加密 `.agmbackup` 和恢复演练。
6. **S5 协议**：Gemini 原生、完整 Responses、SDK 与客户端导出。

## 9. 第一次接手清单

按顺序执行，约 20–30 分钟：

1. 读本文、[项目 README](../README.md)、[路线图](RELAY-ROADMAP.zh-CN.md) 和 [magpie 功能对照](magpie-feature-parity.zh-CN.md)。
2. `git status` 确认工作树干净；确认当前分支是 `codex/local-host-privacy`。
3. 跑 `go test -count=1 ./internal/standalone`，再跑 `go test -count=1 ./internal/...`。
4. 用临时数据目录启动 standalone，完成“添加 mock 上游 → 发现 → 启用 → local Key → SSE”闭环。
5. 打开工作台，逐页检查：服务商、模型、路由组、用量、脱敏、插件、本机资源、接入 Key。
6. 需要改代码时，先确认它属于哪个阶段，是否需要决策记录和验收文档。
7. 不碰主工作区免费池；不调用真实付费 Provider；不推送未授权分支。

## 10. 文档索引

| 需要了解 | 文档 |
| --- | --- |
| 项目总览与运行 | [README](../README.md) |
| 文档导航 | [docs/README.md](README.md) |
| 阶段路线与边界 | [RELAY-ROADMAP.zh-CN.md](RELAY-ROADMAP.zh-CN.md) |
| 单机架构 | [standalone-control-plane.zh-CN.md](standalone-control-plane.zh-CN.md) |
| S3.5 本机资源设计 | [S3.5-local-host-privacy.zh-CN.md](S3.5-local-host-privacy.zh-CN.md) |
| magpie 差距 | [magpie-feature-parity.zh-CN.md](magpie-feature-parity.zh-CN.md) |
| 逐阶段证据 | [acceptance/README.md](acceptance/README.md) |
| 规格 | [026](../specs/026-standalone-control-plane/spec.md)、[027](../specs/027-local-host-privacy/spec.md) |
| 任务清单 | [027 tasks](../specs/027-local-host-privacy/tasks.md) |
| 架构决策 | [decisions/](../decisions/) |

本文档只做交接索引；运行时行为以代码、自动测试和对应阶段的验收记录为准。
