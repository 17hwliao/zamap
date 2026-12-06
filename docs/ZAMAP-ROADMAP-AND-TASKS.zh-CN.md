# Zamap（单机版 AI Agent 统一网关）全量开发路线图与任务清单

**文档日期：** 2026-12-06  
**目标仓库：** `https://github.com/17hwliao/zamap.git`（已由 `codex/local-host-privacy` @ `482a373` 迁移至 `main` 与 `codex/local-host-privacy`）  
**对标对象：** [`yetone/magpie`](https://github.com/yetone/magpie) 开源单机软件全部功能及内部全部 AI-Agent 接入实现方法  
**基线验证：** `go vet ./internal/... ./cmd/api` 通过；`go test -count=1 ./internal/...` 全部 39 个内部包通过

---

## 1. 项目总目标与架构不变量

将当前 `AgentMesh` 的单机控制面分支演进为独立单机软件 **Zamap**：单二进制/桌面化交付，统一聚合所有 API Provider、本地模型与订阅账号，提供四协议双向互转网关，覆盖 Magpie 开源项目中的**全部功能模块**与**全部 AI-Agent 接入方式**。

### 核心架构不变量（贯穿全部阶段）
1. **控制面 / 数据面分离**：控制面负责配置持久化（SQLite + 加密凭据）并构建不可变 `Snapshot`；数据面热路径只读 `Snapshot`，无锁或低争用路由；用量、冷却、亲和、审计走独立运行态。
2. **安全配置改写**：所有本机 Agent 配置文件写入必须经过 `Preview`（diff）→ `Backup/Stash` → 原子替换 → 回读校验 → 记录 `applied.json`；严格拒绝 symlink / Windows junction / reparse point；`Disconnect` 必须按 stash 精准还原，不破坏用户注释、键序与缩进。
3. **Fail-Closed 隐私边界**：脱敏默认关闭；一旦开启，任何检测器或还原器异常必须受控拒绝（503），禁止静默明文透传；敏感明文仅驻留内存，绝不落盘到 `catalog.db`、日志或备份。
4. **管理面与局域网隔离**：管理面默认并强制绑定 `127.0.0.1`；局域网共享必须显式开启 `AllowLANListen` 且走独立设备 Key 与限额策略。
5. **诚实验收口径**：单元测试与集成测试统一使用 loopback/mock，不调用真实付费 Provider；本地模拟与真实环境联调严格区分记录。

---

## 2. Magpie 全量功能对标与差距总表（12 大模块）

| # | 模块 | Zamap 当前基线（HEAD `482a373`） | Magpie 目标全量能力 | 关键缺口与建设重点 |
| :-: | --- | --- | --- | --- |
| 1 | **四协议网关与互转** | OpenAI Chat、OpenAI Responses（含 Codex 扩展）、Anthropic Messages | OpenAI Chat / Responses / Anthropic Messages / **Gemini 原生**，4×4 双向互转（流式、工具调用、推理/思考、结构化输出、多模态） | 补齐 Gemini 原生协议端点（`/v1beta/models/{m}:generateContent` / `:streamGenerateContent` / `:countTokens`）与四协议完整双向转换矩阵 |
| 2 | **AI-Agent 接入引擎** | 4 个 Agent（Codex / Claude Code / OpenCode 可写，Gemini CLI 只读）；基础 JSON/TOML 编辑与备份 | **102 个内置 Agent** + 4 类动态多 Profile 工厂 + **WSL 跨环境** + **Plugin Agent** + 15 个被动 UA 客户端 + **Profiles 方案一键切换** + 每 Agent 模型短列表 + CLI 版本检测与升级 | 重构 `internal/agentconfig` 为声明式+插件化接入引擎，补齐 JSONC/YAML/`.env`/SQLite/本地 API/Import Link 编辑器，分批落地全部 Agent 适配与 Profiles |
| 3 | **供应商、预设与订阅** | Provider CRUD、`/models` 发现、AES-256-GCM 加密、Ollama/LM Studio、WorkBuddy 双站、Remote AgentMesh | 40+ 厂商预设、`models.dev` 元数据补全、配置导入（CC Switch/Claude Code/Codex/Alma）、一键导入链接、多账号订阅桥接（Claude/Codex-ChatGPT/Copilot/Gemini/Antigravity/Grok/Devin/Cursor/Qoder/WorkBuddy）、Daily Warm-up、每 Key 独立代理 | 内置预设注册表、`models.dev` 同步、多来源导入器、实验性订阅桥接框架（默认关闭/local-only 可控）、每 Key 代理配置、每日预热调度 |
| 4 | **智能路由与意图路由** | 路由组、priority/weight、首包前 fallback、401/429/5xx 冷却、每 Key RPM/白名单 | `smart`/`order`/`rotate`/`usage`/`pace`/`weight`/`free`/`fast`/`cheap`/`expiring`/`fit` 策略；**嵌套路由组**；**Prompt-Cache 会话亲和**（`auto`/`session`/`turn`/`strict`）；**小模型 Intent Routing** & 规则路由；实时路由追踪 UI | 扩展路由决策引擎与亲和状态机、支持嵌套组与条件规则、接入轻量分类器意图路由、补齐实时 Trace 流 |
| 5 | **资源库 Library** | Instruction 资产托管块写入、预览、备份、回滚（4 个 Agent） | **Instructions + MCP Servers + Skills + Subagents + Hooks/Commands + RTK** 多格式同步到全部支持 Agent；Per-Project 资产；**Memory 记忆提炼与 MCP Server** | 扩展 `internal/library` 支持 MCP/Skill/Subagent/Hook 四类新资产与多 Agent 格式转换、项目级路径、记忆提炼与本地 Memory MCP |
| 6 | **插件与网关中间件** | Go 原生 `onRequest`（`model-map`、`system-prompt`），三协议生效 | 完整 Hook 链（`onRequest`/`onProvider`/`onAccount`/`onEvent`/`onResponse`）；5 个标准中间件（`model-map`/`system-prompt`/`param-override`/`word-guard`/`think-tags`）；进程内 JS 中间件引擎（`moejs` 级）；可选外部 Bun Provider 插件宿主与插件市场 | 先补齐 Go 原生全生命周期 Hook 与 5 大内置中间件，再引入安全沙箱 JS 中间件运行时与可选外部 Provider 插件宿主 |
| 7 | **隐私与脱敏引擎** | 全局规则检测、`mask`/`block`、Chat SSE 跨事件还原、Try it、命中记录 | `mask`/`warn`/`block` 三模式；**Never-Mask 列表**；**Per-Key Profile**；上游实际请求对照视图；跨四协议流式还原；可选**本地小模型 PII 检测器**与图片 OCR | 补齐 `warn`、Never-Mask、Per-Key Profile、对照视图及 Responses/Anthropic/Gemini 流式还原专项验证；本地小模型/OCR 作为可选增强模块 |
| 8 | **用量、成本与配额** | 分钟/日请求与 token、按 Key/Provider/模型聚合、WorkBuddy 配额接口 | 价格表与自定义定价（USD/CNY）、缓存读写/推理 token 单列、上下文窗口占比、套餐余额与窗口重置提醒、按账号/Key 账单、**OTLP 导出** | 建立价格与账单引擎、细化 token 维度统计、配额窗口监控与提醒、OTLP Metrics/Traces 导出 |
| 9 | **会话与转录** | 4 个 Agent 只读会话索引与恢复命令 | 扩展至全部主流 Agent + WSL 会话、跨会话全文检索（可选索引）、单会话成本归因、一键在终端/桌面打开恢复、与路由亲和联动 | 扩展 `internal/agentsessions` 解析器矩阵、关联用量账单、提供本机终端唤起与 WSL 会话读取 |
| 10 | **搜索/图片/视频 MCP 工具** | 未实现 | 多引擎联网搜索聚合（Tavily/Brave/Exa/Firecrawl/You/DeepSeek/Ollama/Doubao/Yuanbao/Jina/SearXNG 等）+ 多 Key 轮询/降级 + `web_search`/`web_fetch` MCP Server；图片与视频生成 MCP 工具 | 新增 `internal/gwtool`、`internal/searchmcp`、`internal/mediamcp`，提供统一内置 MCP 端点与 CLI 调用 |
| 11 | **共享、远程与备份同步** | 本地目录备份/恢复、WAL 与单写者锁、LAN/TLS 本地模拟 | 显式 `AllowLANListen` 真实局域网、mDNS/二维码、Remote Zamap 级联、版本化认证加密 `.zmb`/`.agmbackup`、**WebDAV / S3 / 加密 GitHub 同步**、Docker 镜像 | 落地真实 LAN 开关与管理面隔离、加密快照归档格式、云同步引擎（WebDAV/S3/Git）、Docker 构建发行 |
| 12 | **独立单机软件形态** | Go 单体服务 + 内嵌 12 页 Web 工作台（黑红 Neon 风格） | 完整 **CLI**（`zamap claude`/`codex`/`provider`/`group`/`save`/`use`/`quota`/`tool`）、**TUI**（Bubble Tea 终端交互）、**桌面单文件应用**（Wails/WebView2 + 系统托盘/菜单栏 + 开机自启 + Keep Awake + 自更新 + 多主题/i18n） | 拆分统一核心库，构建 `zamap` CLI、TUI 与桌面托盘壳层（复用现有 Web 工作台 UI），打通 Windows/macOS/Linux 单机发行 |

---

## 3. Magpie 内部全部 AI-Agent 接入实现方法体系

对照 `yetone/magpie` 的 `internal/agent/agents.go`（102 个内置 Agent + 4 类动态 Profile 工厂 + WSL 代理 + Plugin Agent + 15 个被动 UA 客户端），所有 Agent 接入统一归约为 **8 种核心实现模式**，避免为每个 Agent 重复造轮子：

### 3.1 核心接入引擎抽象（`internal/agentengine`）
- **统一元数据模型 (`AgentSpec`)**：`ID`、`Name`、`Aliases`、`Icon`、`Protocol`（`openai-chat` / `openai-responses` / `anthropic-messages` / `gemini`）、`UA` 前缀、`Bin`、`Dir`、`ConfigPaths`（跨 Windows/macOS/Linux/WSL 解析）、`Detect` 策略（严格区分“真实安装”与“残留登录目录”）、`Fields`（`model` / `small_model` / `effort` / `subagent` / `tier` 等可调字段，支持 `Quiet` / `Live` / `Own` / `Follows` 语义）、`SyncCatalog`（模型列表同步）、`Notice`（重启提示）。
- **统一生命周期**：`Detect` → `Read` → `Preview(Diff)` → `Stash(保存用户原值)` → `Apply(原子写 + 回读验证 + 写 applied.json)` → `Drift(对比当前文件与 applied.json)` → `Disconnect(按 stash 精准还原，不猜默认值)`。

### 3.2 八大接入实现模式与全部 Agent 归类

| 模式 | 底层实现机制 | 覆盖的 Magpie 内置 Agent 清单 |
| --- | --- | --- |
| **模式 A：JSON / JSONC 精确改写** | 保留注释、缩进与键序的字节级 JSON/JSONC 编辑器（升级 `jsonedit.go` 支持 JSONC 注释与尾逗号保留） | **Wave 1（核心）**：Claude Code、OpenCode、Gemini CLI（`settings.json`）、Cline、Droid、Pi、oh-my-pi、Qwen Code、MiniMax Code、WorkBuddy、CodeBuddy、Zed、VS Code Chat / Insiders / VSCodium Chat、Zoo Code、Copilot CLI、GitHub Copilot、Copilot (JetBrains)、Crush、Command Code<br>**Wave 2（扩展）**：OpenChamber、MiMo Code、DevEco Code、Aside、OmO、MothX、Prime Agent、mu、Feynman、fx、Muse Code、oi、Empryo、nanobot、miniQ、Paimon、Ante、Bub、OpenBot、OpenPencil、T3 Code、Orca、Avibe、Kun、OpenHanako、AtomCode、Open Code Review、Snow CLI、cc-haha、Cursor CLI |
| **模式 B：TOML 精确改写 + 目录同步** | 保留注释与 table 结构的 TOML 编辑器 + 配套 JSON 模型目录文件同步（`codexcatalog` 通用化） | **Wave 1**：Codex（`config.toml` + `model_catalog_json`）、Kimi Code<br>**Wave 2**：StepCode、PenguinHarness、Reasonix、Mistral Vibe、jcode、Grok Build、Kigi |
| **模式 C：YAML 精确改写** | 保留注释、锚点与缩进的 YAML AST 局部改写器（`yamledit.go`） | **Wave 1**：Goose、DeepSeek Harness（`dsh` / `dsbot`）、Hermes Agent<br>**Wave 2**：Devin、Mister Morph、AstrBot、QwenPaw、OpenClaw |
| **模式 D：`.env` / 环境变量 / 启动包装** | 安全编辑 `.env` 键值 + 可选 CLI 包装启动器（`Launch` / `Start`）注入 `OPENAI_BASE_URL` / `ANTHROPIC_BASE_URL` / `GOOGLE_GEMINI_BASE_URL` | Gemini CLI（`.env`）、Reasonix（`.env`）、Antigravity CLI（`agy`）、Antigravity App、Dim、Cursor Private Inference（`cursorLocal`） |
| **模式 E：桌面端 / IDE 专属配置与 SQLite** | 安全读写应用数据目录 JSON/SQLite（加文件锁、仅改受控表/键、支持运行态检测与重启提示） | Claude Desktop（含隔离/网关模式）、Claude Science、JetBrains Air & Air (JetBrains IDEs)、Qoder、Qoder CN、Grok App、ZCode、WorkBuddy AI、Pencil、Paseo、Craft Agents、Obsidian、Tuanjie Cowork、NewMax、PopAgent、PI-Desktop、LiveAgent、Raycast、Tinycast、Kiro Crew、Alma、Cindy、AionUi、Cherry Studio、Nowledge Mem |
| **模式 F：本地 API / Socket / Daemon 协同** | 通过本地 HTTP/Unix Socket/Named Pipe 与目标 Agent 同步模型或检测 daemon 路由变化并优雅重启 | Codex Desktop App（`app-server` 路由监控与 thread retag）、Dim Daemon、OpenMausBot、Shelley、Lody |
| **模式 G：被动识别与导入链接（Import Link）** | 不改写对方内部数据库，通过 `User-Agent`、专属 Key（`zamap-<client>`）或路由路径 `/agent/<id>/v1` 在 Usage/Routing 中识别并展示 | LobeHub、FlowDown、Bob、DimCode、Kimi Code Desktop、Kettu、Raft、Amp、CatPaw、Infinitary、Proval、Hindsight、curl、Memory、Zamap 自身 |
| **模式 H：跨环境、动态工厂与插件化 Agent** | 1) Windows WSL 发行版发现（异步不阻塞主启动）+ `\\wsl$\` / 桥接回环地址映射；2) 多 Profile 动态实例（`ompProfiles` / `qwenpawAgents` / `hermesProfileAgents` / `claudeDirAgents`）；3) 声明式 Plugin Agent（`agentplug`，支持用户/社区零编译新增任意 Agent） | 全部 WSL 内 Agent、全部多目录/多 Profile 实例、以及任意第三方插件 Agent |

---

## 4. 分阶段开发任务拆解（Phase 0 → Phase 9）

> 遵循“垂直切片、每阶段可独立构建与全量自动化验收”的原则推进。

### Phase 0：仓库迁移、品牌重构与工程基线（已完成迁移，待收尾）
- [x] **T0.1** 将 `codex/local-host-privacy`（HEAD `482a373`）迁移推送至 `https://github.com/17hwliao/zamap.git`（`main` 与 `codex/local-host-privacy`），保持原 `origin` 不动。
- [x] **T0.2** 完成基线验证：`go vet ./internal/... ./cmd/api` 与 `go test -count=1 ./internal/...` 全通过。
- [ ] **T0.3** 建立 Zamap 独立配置/数据目录规范（兼容旧 `.agentmesh` 数据迁移）、CLI 入口 `cmd/zamap` 骨架与版本号注入。
- **验收标准**：`go build ./cmd/zamap` 成功；旧数据目录无损启动；全部既有 39 个包测试全绿。

---

### Phase 1：四协议完整网关与双向互转引擎
> 解决“任何协议的 Agent 都能调用任何协议的上游 Provider”的底座问题。
- [ ] **T1.1** 实现 **Gemini 原生协议入口与上游适配器**：`/v1beta/models/{model}:generateContent`、`:streamGenerateContent`（SSE）、`:countTokens`、模型列表。
- [ ] **T1.2** 补全 **4×4 协议双向转换矩阵**（OpenAI Chat ↔ OpenAI Responses ↔ Anthropic Messages ↔ Gemini）：统一内部 IR（消息、多模态、Tool Call / Tool Result、Reasoning/Thinking、Structured Outputs、Cache Control、Usage 细分字段）。
- [ ] **T1.3** 强化流式转换稳定性：断流检测、首包前错误透传触发 fallback、跨 chunk 工具参数与思考块完整性测试。
- [ ] **T1.4** 解锁 `gemini-cli` 适配器为 `full` 可写模式（写入 `~/.gemini/settings.json` 与 `.env`）。
- **验收标准**：4×4 协议组合在 loopback mock 上游下流式+工具调用+思考块全通；`gemini-cli` 预览/写入/校验/回滚测试通过。

---

### Phase 2：统一 AI-Agent 接入引擎、Profiles 与核心 Agent 矩阵（Wave 1）
> 将 `internal/agentconfig` 升级为 Magpie 级别的声明式接入框架，落地高频核心 Agent。
- [ ] **T2.1** 编辑器升级：实现保留注释/缩进/键序的 **JSONC 编辑器**、**YAML 编辑器**（`yamledit.go`）、**`.env` 编辑器**与通用 **SQLite 安全键值编辑辅助**。
- [ ] **T2.2** 生命周期引擎：引入 `applied.json` 写入账本、`stash.json` 原值暂存、`Drift` 漂移检测、每 Agent 模型短列表（`Picks`）、以及 **Profiles**（保存/切换/删除全部 Agent 的模型与入口配置）。
- [ ] **T2.3** 严格安装检测：实现跨平台 `Bin` + `Dir` + 特征文件组合判定（排除仅含登录目录或浏览器插件目录的误判），以及 CLI 版本检测与升级命令建议。
- [ ] **T2.4** 落地 **Wave 1 核心 25 个 Agent 适配器**（覆盖全部 6 种主力配置格式）：
  - CLI/Terminal：Claude Code（增强 tier/subagent/effort）、Codex（增强多 profile/catalog）、Gemini CLI、OpenCode、Cline、Droid、Pi、oh-my-pi、Goose、Qwen Code、Kimi Code、MiniMax Code、DeepSeek Harness、Hermes Agent、Cursor CLI、Copilot CLI、Crush、Command Code、WorkBuddy、CodeBuddy、Antigravity CLI（`agy`）
  - IDE/Desktop：Zed、VS Code Chat / Insiders / VSCodium Chat、Claude Desktop
- [ ] **T2.5** 管理 API 与工作台 Agents 页升级：支持一键切模型、Profile 切换、Drift 警告、Disconnect 还原、重启提示。
- **验收标准**：25 个 Agent 全部具备 fixture 级的 `Detect / Preview / Apply / Drift / Disconnect` 单元测试与原样还原字节比对测试。

---

### Phase 3：全量 AI-Agent 生态补齐（Wave 2–3 + WSL + Plugin Agent）
> 完成 Magpie 剩余全部内置 Agent、动态多 Profile 工厂、WSL 与插件化 Agent 扩展。
- [ ] **T3.1** 落地 **Wave 2（JSONC/TOML/YAML 生态，~35 个 Agent）**：OpenChamber、MiMo Code、DevEco Code、Aside、OmO、MothX、Prime Agent、mu、Feynman、StepCode、PenguinHarness、Reasonix、Mistral Vibe、jcode、fx、Devin、Mister Morph、Muse Code、oi、Empryo、nanobot、miniQ、Paimon、Ante、Bub、AstrBot、QwenPaw、OpenClaw、Grok Build、Kigi、OpenBot、OpenPencil、T3 Code、Orca、Avibe、Kun、OpenHanako、AtomCode、Open Code Review、Snow CLI、cc-haha、Zoo Code、GitHub Copilot、Copilot (JetBrains)。
- [ ] **T3.2** 落地 **Wave 3（桌面端/IDE/本地 API 生态，~40 个 Agent）**：Claude Science、Antigravity App、Dim（含 Daemon）、Cursor Private Inference、JetBrains Air & Air (JetBrains IDEs)、Qoder、Qoder CN、Grok App、ZCode、WorkBuddy AI、Pencil、Paseo、Craft Agents、Obsidian、Tuanjie Cowork、NewMax、PopAgent、PI-Desktop、LiveAgent、Raycast、Tinycast、Kiro Crew、Alma、Shelley、Cindy、AionUi、Cherry Studio、Lody、OpenMausBot、Nowledge Mem、Codex App 路由协同。
- [ ] **T3.3** 落地 **动态多 Profile 工厂**（`ompProfiles`、`qwenpawAgents`、`hermesProfileAgents`、`claudeDirAgents`）与 **15 个被动 UA 客户端识别**（LobeHub/FlowDown/Bob/DimCode/Kettu/CatPaw/Infinitary/Proval/Hindsight 等）。
- [ ] **T3.4** 落地 **Windows WSL 跨环境发现与接线**：异步探测已安装发行版（不阻塞主启动）、自动映射 WSL 内 Agent 配置与网关回环/桥接地址、WSL 会话读取。
- [ ] **T3.5** 落地 **声明式 Plugin Agent（`agentplug`）**：允许通过 JSON/YAML/JS 声明新增自定义 Agent（格式、路径、字段映射、connect/disconnect 逻辑），无需重新编译。
- **验收标准**：全部内置 Agent 注册表完备且通过表驱动契约测试；WSL mock 测试通过；Plugin Agent 热加载与还原测试通过。

---

### Phase 4：供应商预设、配置导入与订阅账号桥接
> 实现“一次接入所有付费计划、API Key 与本地模型”。
- [ ] **T4.1** **40+ 内置供应商预设注册表**：Anthropic、OpenAI、Google Gemini、Vertex AI、Amazon Bedrock（Runtime/Mantle）、DeepSeek、Kimi、Zhipu GLM、MiniMax、StepFun、LongCat、Qwen、Baidu Qianfan、Tencent Cloud、Huawei MaaS、Volcengine Ark、Mistral、Voyage AI、Groq、Nous、Meta、xAI、OpenRouter、Vercel AI Gateway、Nebius、Together、Fireworks、SiliconFlow、NVIDIA NIM、ModelScope、Ollama、LM Studio 等。
- [ ] **T4.2** **`models.dev` 目录元数据同步**：自动补全上下文窗口、定价、多模态、思考强度、fast mode 等能力标签；离线缓存降级。
- [ ] **T4.3** **多来源导入器与一键导入链接**：支持从 CC Switch、Claude Code、Codex、Alma 导入 Provider；支持 `zamap://import?...` 一键导入链接校验与确认弹窗；支持每 Key / 每账号独立 HTTP/SOCKS5 代理。
- [ ] **T4.4** **实验性订阅账号桥接框架（`--enable-subscription-adapters` 可控，默认遵守 local-only 安全边界）**：
  - 统一账号池抽象（多账号轮换、单飞 token 刷新、撤销、失败冷却、额度窗口查询）。
  - 逐一实现主流订阅桥接：Codex/ChatGPT 后端、Claude 本地 CLI + MCP 工具桥接、GitHub Copilot、Gemini Code Assist、Antigravity（`agy`）、Grok、WorkBuddy（已具备基础，纳入统一账号框架）、Qoder。
  - **Daily Warm-up**：定时唤醒订阅 5 小时额度窗口调度器。
- **验收标准**：预设注册、元数据合并、导入器解析、单飞刷新与 local-only 隔离测试全绿。

---

### Phase 5：高级路由组、Prompt-Cache 亲和与意图路由
> 实现“额度用完自动无缝切下一个，且尽量保住 Prompt Cache”。
- [ ] **T5.1** **完整路由策略集**：在现有路由组上实现 `smart`（最快重置优先）、`order`（顺序降级）、`rotate`（轮询）、`usage`（最少使用）、`pace`（周剩余速率平衡）、`weight`（真实加权）、`free`、`fast`、`cheap`、`expiring`、`fit`。
- [ ] **T5.2** **嵌套路由组**：支持 Group 包含子 Group，带环路检测与扁平化候选计划展开。
- [ ] **T5.3** **会话亲和（Prompt-Cache Affinity）**：实现 `auto` / `session` / `turn` / `off` / `strict` 五种亲和模式，同会话在缓存有效期内粘在同一账号/Key，失败时平滑降级。
- [ ] **T5.4** **规则路由与 Intent Routing（意图路由）**：支持按 Agent、Token 长度、是否含图片、思考模式、工作目录等条件分流；支持指定轻量小模型对新轮次做意图分类并路由至目标模型/组。
- [ ] **T5.5** **实时路由追踪视图**：记录每次请求的候选计划、命中规则、亲和/降级原因并在工作台实时展示。
- **验收标准**：全部路由策略、嵌套环检测、亲和粘性/降级、意图分类 mock 闭环测试全绿。

---

### Phase 6：资源库 Library 全面扩展与 Memory 记忆系统
> “一次编写，同步到所有 Agent，且只删自己写的内容”。
- [ ] **T6.1** **MCP Servers 资产**：定义统一 MCP Server 配置（stdio/SSE/HTTP、env、telemetry 关闭开关 `DO_NOT_TRACK=1`），实现多 Agent 格式转换（Claude Code / Codex / OpenCode / Gemini CLI / Cursor / Zed / VS Code 等）、预览、原子写与精准回滚。
- [ ] **T6.2** **Skills、Subagents 与 Hooks/Commands 资产**：统一目录托管、冲突检测、安全扫描（防路径穿越/恶意 symlink）、多 Agent 同步与撤销。
- [ ] **T6.3** **Per-Project 资产与 RTK 钩子支持**：支持按项目目录作用域写入与回滚。
- [ ] **T6.4** **内置 Memory 记忆系统**：本地 SQLite 记忆存储、可选模型提炼（Memory Distillation）、以及内建 Memory MCP Server 供所有 Agent 查询/写入。
- **验收标准**：四类新资产预览/应用/手工修改冲突保护/回滚测试通过；Memory MCP 工具调用闭环通过。

---

### Phase 7：完整插件中间件、隐私脱敏增强与内置 MCP 工具
> 打通可扩展网关管线、企业级本机隐私保护与跨 Agent 工具能力。
- [ ] **T7.1** **全生命周期中间件 Hook 链**：在 Go 原生管线中补齐 `onRequest` → `onProvider` → `onAccount` → `onEvent` → `onResponse`，内置 `model-map`、`system-prompt`、`param-override`、`word-guard`、`think-tags` 五大标准中间件（超时/异常 fail-open）。
- [ ] **T7.2** **插件运行时扩展**：支持安全沙箱进程内 JS 中间件（`moejs` 类，无文件系统/网络逃逸）及可选外部 Bun Provider 插件宿主（显式开启 + 权限声明 + 进程超时隔离）。
- [ ] **T7.3** **隐私脱敏增强**：补齐 `warn` 模式、Never-Mask 白名单、Per-Key `privacy_profiles`、Responses/Anthropic/Gemini 全协议流式还原专项验收、工作台“上游实际收到内容”逐请求对照视图；预留本地小模型 PII 检测器与图片 OCR 接口。
- [ ] **T7.4** **内置搜索、图片与视频 MCP 工具**：
  - `internal/searchmcp`：多搜索引擎聚合并支持多 Key 轮询/顺序/冷却（Tavily/Brave/Exa/Firecrawl/You/DeepSeek/Ollama/Doubao/Yuanbao/Jina/SearXNG），暴露 `web_search` 与 `web_fetch`（阻止内网 SSRF）。
  - `internal/mediamcp`：图片生成/视觉理解与视频生成统一工具接口，可作为 MCP Server 挂载给任意 Agent，并支持 CLI `zamap tool` 调用。
- **验收标准**：5 大中间件全协议测试、脱敏全协议 SSE 还原与对照视图测试、搜索/fetch SSRF 防护与多 Key 降级测试通过。

---

### Phase 8：用量成本、配额账单、会话增强与共享同步
> 补齐可观测性、多机协同与加密云同步。
- [ ] **T8.1** **成本与账单引擎**：结合 `models.dev` 价格表与用户自定义定价，统计输入/输出/缓存读/缓存写/推理 token 及 USD/CNY 成本、上下文窗口占用率、按账号/Key 生成账单，支持 **OTLP** 导出。
- [ ] **T8.2** **配额硬化与提醒**：原子 `Reserve → Settle` 配额扣减、并发硬限额、套餐余额与重置窗口前未用完提醒。
- [ ] **T8.3** **会话系统升级**：扩展多 Agent + WSL 会话解析、关联成本与标题、支持工作台/TUI 一键打开本机终端恢复会话。
- [ ] **T8.4** **真实局域网、Remote Zamap 与加密同步**：
  - 显式 `AllowLANListen` 启动开关与管理面强制 loopback 隔离，支持 mDNS 发现与连接二维码。
  - 版本化认证加密备份（`.zmb` / `.agmbackup`：AES-256-GCM + manifest + 离线预检/原子恢复 + 兼容旧明文导入）。
  - **云同步引擎**：WebDAV（坚果云/Nextcloud）、S3 兼容存储、加密 Git 仓库备份与冲突提示。
  - Docker / Compose 镜像打包与无头 Web UI 模式。
- **验收标准**：加密备份篡改/错密/截断恢复测试、WebDAV/S3 mock 同步测试、LAN 隔离与 OTLP 导出测试全绿。

---

### Phase 9：独立单机软件形态（CLI + TUI + 桌面托盘应用 + 发行）
> 真正成为开箱即用的跨平台独立单机软件。
- [ ] **T9.1** **完整 CLI（`cmd/zamap`）**：支持 `zamap <agent> <model>`、`zamap provider add/list/import`、`zamap group add/list`、`zamap save/use <profile>`、`zamap quota`、`zamap search`、`zamap tool`、`zamap settings`、`zamap serve`、`zamap web`、`zamap uninstall`（卸载前自动还原所有 Agent 配置）。
- [ ] **T9.2** **终端界面 TUI（`zamap tui`）**：基于 Bubble Tea 实现全功能终端工作台（Agents/Providers/Groups/Usage/Sessions/Library/Privacy/Settings），无后台实例时自动托管网关。
- [ ] **T9.3** **跨平台桌面单机应用**：基于 Wails / 原生 WebView2 封装现有 Web 工作台 + 系统托盘/菜单栏快捷面板（一键切模型、配额徽章、Keep Awake、开机自启、主题切换、中英 i18n、自更新检查）。
- [ ] **T9.4** **发行与验证流水线**：Windows / macOS / Linux 单文件与安装包构建脚本、一键安装/卸载脚本、全量端到端验收报告。
- **验收标准**：单机二进制双击/命令行启动即用；托盘面板、TUI、CLI、Web UI 四端数据完全一致；卸载后本机测试 Agent 配置 100% 还原。

---

## 5. 建议推进节奏

1. **第一阶段（底座打通，Phase 0.3 + Phase 1 + Phase 2）**：完成 `zamap` CLI 骨架、Gemini 原生协议与 4×4 互转、全新 Agent 接入引擎（JSONC/YAML/`.env`/Stash/Drift/Profiles）以及 **25 个核心 Agent 适配器**——此时已具备日常替代 Magpie 的核心生产力。
2. **第二阶段（能力拉齐，Phase 4 + Phase 5 + Phase 6）**：补齐 40+ 厂商预设与导入、高级路由/亲和/意图路由、Library（MCP/Skills/Subagents/Memory）。
3. **第三阶段（全量覆盖与插件工具，Phase 3 + Phase 7 + Phase 8）**：补齐剩余 ~75 个 Agent + WSL + Plugin Agent、全套中间件与脱敏增强、搜索/媒体 MCP、成本/OTLP/加密云同步。
4. **第四阶段（单机成品化，Phase 9）**：CLI 全命令 + TUI + 桌面托盘 WebView 单机安装包发行。
