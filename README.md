<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/mark-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/mark-light.svg">
    <img src="assets/mark-light.svg" alt="Zamap" width="112">
  </picture>
</p>

<h1 align="center">Zamap</h1>

<p align="center"><strong>纯 Go 单文件本机 AI-Agent 统一网关与控制面工作台。</strong></p>

<p align="center">面向多 Agent 开发者与单机工作流：用不可变快照路由、四协议互转、103+ 客户端无损配置管理与本地加密存储，统一编排模型服务商、路由策略、共享资产与内置 MCP 工具。</p>

<p align="center">
  <a href="https://github.com/17hwliao/zamap/releases/latest"><img alt="Release" src="https://img.shields.io/badge/Release-v0.1.0-e63946?style=flat&amp;labelColor=080b11" /></a>
  <a href="#能力"><img alt="Agents" src="https://img.shields.io/badge/Agents-103%2B-e63946?style=flat&amp;labelColor=080b11" /></a>
  <a href="#能力"><img alt="Protocols" src="https://img.shields.io/badge/Protocols-4-e63946?style=flat&amp;labelColor=080b11" /></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/license-GPL--3.0--only-e63946?style=flat&amp;labelColor=080b11" /></a>
</p>

<p align="center">
  <a href="#能力">能力</a> &nbsp;·&nbsp;
  <a href="#快速开始">快速开始</a> &nbsp;·&nbsp;
  <a href="#使用边界">使用边界</a> &nbsp;·&nbsp;
  <a href="#阅读路径">阅读路径</a> &nbsp;·&nbsp;
  <a href="#验证">验证</a> &nbsp;·&nbsp;
  <a href="#维护">维护</a> &nbsp;·&nbsp;
  <a href="#许可">许可</a>
</p>

---

Zamap 不试图做公网多租户商业中转，也不在默认路径中抓取浏览器 Cookie、系统钥匙串或引入第三方 JS/Bun 运行时。它只固定一件事：在单机零外部服务依赖（无 MySQL、Redis、Node.js、Docker、CGO）的前提下，把本机所有 AI-Agent、模型服务商、路由策略、隐私脱敏、资源库与加密备份收拢到同一个可验证的控制面与数据面中。

| 控制面可信 | 协议与 Agent 统一 | 零依赖单文件 |
| :--- | :--- | :--- |
| 控制面写 SQLite 并构建不可变 `Snapshot`，数据面热路径只读；凭据 AES-256-GCM 加密，管理面始终强制 loopback + CSRF/同源校验。 | 同时提供 OpenAI Chat、Responses、Anthropic Messages 与 Gemini 四协议互转，内置 103+ Agent 无损局部改写、Drift 漂移检测与精准回滚。 | 纯 Go 编译为单个可执行文件，自带 CLI、8 面板终端 TUI 与 12 页黑红 Neon Web 工作台，无需独立前端构建链。 |

---

## 能力

| 模块 | 路径 | 解决的问题 | 当前状态 |
| :--- | :--- | :--- | :--- |
| **四协议网关** | [internal/standalone](internal/standalone) · [internal/provider/gemini](internal/provider/gemini) | OpenAI Chat / Responses（含 Codex 扩展）/ Anthropic Messages / Gemini 原生四协议接入、流式与工具调用双向转换 | 已实现 |
| **103+ Agent 接入** | [internal/agentconfig](internal/agentconfig) | JSON / JSONC（保留注释）/ TOML / YAML / `.env` 局部改写、备份账本、`Drift` 检测、`Disconnect` 还原、Profiles、声明式 Plugin Agent、异步 WSL 发现 | 已实现 |
| **供应商预设与导入** | [internal/presets](internal/presets) | 44+ 厂商预设、`models.dev` 元数据缓存同步、Claude Code / OpenCode / Codex / CC Switch / Alma / `zamap://import` 导入、Provider 级独立 HTTP/SOCKS5 代理 | 已实现 |
| **高级路由与追踪** | [internal/router](internal/router) · [routing_trace.go](internal/standalone/routing_trace.go) | 11 种路由策略（`order`/`rotate`/`usage`/`weight`/`smart`/`pace`/`free`/`fast`/`cheap`/`expiring`/`fit`）、嵌套组环检测、5 种 Prompt-Cache 亲和、小模型 Intent Routing、实时 Trace | 已实现 |
| **资源库 Library** | [internal/library](internal/library) | `instruction` / `mcp_server`（自动注入 `DO_NOT_TRACK=1`）/ `skill` / `subagent` 全局与 Per-Project 托管写入、diff 预览与精准回滚 | 已实现 |
| **中间件与隐私脱敏** | [middleware.go](internal/standalone/middleware.go) · [privacy.go](internal/standalone/privacy.go) | 五大 Go 原生中间件（`model-map`/`system-prompt`/`param-override`/`word-guard`/`think-tags`）；规则脱敏（`mask`/`warn`/`block`）、Never-Mask、Per-Key Profile、四协议跨 SSE 还原与内存态上游对照记录 | 已实现 |
| **统一内置 MCP** | [mcp.go](internal/standalone/mcp.go) · [internal/searchmcp](internal/searchmcp) · [internal/mediamcp](internal/mediamcp) · [internal/memory](internal/memory) | `POST /mcp`（JSON-RPC 2.0）挂载 7 工具：12 源 `web_search`、SSRF 防护 `web_fetch`、`generate_image`、`generate_video`、SQLite 共享记忆与对话自动提炼 `memory/distill` | 已实现 |
| **账单、会话与 OTLP** | [internal/pricing](internal/pricing) · [internal/agentsessions](internal/agentsessions) · [internal/otlp](internal/otlp) | 8 厂商参考价与自定义定价（USD/CNY）、按 Key/Provider/Model 账单、7 Agent 只读会话索引与估算成本、异步 OTLP/HTTP JSON 导出 | 已实现 |
| **加密备份与云同步** | [backup_archive.go](internal/standalone/backup_archive.go) · [internal/cloudsync](internal/cloudsync) · [lan_info.go](internal/standalone/lan_info.go) | `.zmb`（PBKDF2-HMAC-SHA256 + AES-256-GCM + SHA-256 manifest）归档、WebDAV / S3（纯标准库 SigV4）/ 加密 GitHub 同步、显式 `--allow-lan` 与纯 Go LAN SVG 二维码 | 已实现 |
| **平台、CLI、TUI 与 Web** | [cmd/zamap](cmd/zamap) · [internal/tui](internal/tui) · [internal/platform](internal/platform) · [ui](internal/standalone/ui) | 快捷 `<agent> <model>` CLI、安全 `uninstall`、8 面板 ANSI TUI、12 页黑红 Neon Web 工作台、开机自启 / Keep Awake / 自更新校验 / Agent CLI 版本扫描 | 已实现 |
| **实验性订阅框架** | [internal/subscription](internal/subscription) | 默认关闭、强制 `local-only` 的多账号池、singleflight 刷新、冷却与 Daily Warm-up 窗口调度框架（不含真实厂商登录态抓取） | 框架就绪 |

模块边界说明：
- **控制面与数据面严格隔离**：配置变更仅经由 `127.0.0.1:18081` 管理面写 SQLite 并原子切换 `Snapshot`；`--allow-lan` 只放开数据面，绝不暴露管理面或订阅路由。
- **失败边界明确**：网关中间件与 OTLP 导出采用 fail-open（不阻塞业务请求）；隐私脱敏一旦开启则采用 fail-closed（异常时受控拒绝，绝不静默明文透传）。
- **兼容保留**：Go module 保持 `agentmesh` 以兼容既有内部包；独立单机默认入口为 `cmd/zamap`，原 `cmd/api` 保留给独立服务端模式。

---

## 快速开始

前置依赖：与 [go.mod](go.mod) 匹配的 Go 工具链（Go 1.26+）。默认数据目录为 `~/.zamap`（可通过 `ZAMAP_DATA_DIR` 或 `--data-dir` 覆盖），首次启动仅写入本机数据目录与加密主密钥，不会主动修改任何 Agent 配置文件。

```powershell
# 1. 源码构建单文件二进制并启动（数据面 127.0.0.1:18080，管理台 127.0.0.1:18081/admin/）
go build -o zamap.exe ./cmd/zamap
./zamap.exe serve

# 2. 先预览再写入 Agent 配置（自动备份至 agent-backups/，绝不静默覆盖）
./zamap.exe agents preview --agent claude-code --model deepseek/deepseek-chat
./zamap.exe agents connect --agent claude-code --model deepseek/deepseek-chat
./zamap.exe agents drift --agent claude-code

# 3. Profiles 一键保存与切换，以及快捷切模型（支持 claude/gemini/vscode/cursor/kimi/qwen/minimax 别名）
./zamap.exe save work
./zamap.exe use work
./zamap.exe claude deepseek/deepseek-chat

# 4. 打开终端 8 面板 TUI、查看 44+ 预设与账单
./zamap.exe tui
./zamap.exe presets
./zamap.exe bills --currency CNY

# 5. 检查更新与一键校验升级（强制 SHA-256 校验，失败自动回滚；支持 --endpoint 指定镜像源）
./zamap.exe update --check
./zamap.exe update --apply

# 6. 安全卸载前先干跑核对还原计划（默认保留数据目录，显式 --purge 才删除）
./zamap.exe uninstall --dry-run
./zamap.exe uninstall
```

跨平台纯 Go 单文件构建（CGO 禁用，自动生成 `dist/checksums.txt`，产物输出到 `dist/` 且不入库）：

```powershell
# Windows / macOS / Linux × amd64 / arm64 六目标构建 + dist/checksums.txt
./scripts/build-zamap.ps1 -Version 0.1.0
```

```sh
# POSIX 环境构建 + dist/checksums.txt
sh scripts/build-zamap.sh 0.1.0
```

> **分发与自动更新机制**：已在 [GitHub Releases (`v0.1.0`)](https://github.com/17hwliao/zamap/releases/latest) 发布 Windows / macOS / Linux（amd64 & arm64）六平台预编译单文件与 `checksums.txt`。后续推送 `v*` Tag 时，[.github/workflows/release.yml](.github/workflows/release.yml) 会自动执行验证、交叉编译与发布。客户端默认后台每 12 小时仅检查版本状态（不静默覆写二进制）；用户显式执行 `zamap update --apply` 或在 Web 工作台确认升级时，程序会强制校验 HTTPS 与 `checksums.txt` 的 SHA-256，并在 Windows 上采用 `.old` 备份与失败自动回滚（下次启动自动清理旧文件）。

---

## 使用边界

| 场景 | 使用方式与边界说明 |
| :--- | :--- |
| **本机单机开发（默认）** | 直接运行 `zamap serve`，数据面与管理面均绑定 `127.0.0.1`；工作台自动建立本机会话并校验 Origin 与 CSRF。 |
| **局域网设备共享** | 显式传入 `--allow-lan --addr <RFC1918-IP>:18080` 并为客户端创建独立设备 Key 与限额；管理面始终保持 loopback。 |
| **隐私脱敏与上游对照** | 默认关闭；开启后仅在内存中替换占位符并保存最近 100 条不含原明文的占位符对照记录。它不是操作系统沙箱或完整企业 DLP。 |
| **实验性订阅桥接** | `--enable-subscription-adapters` 默认 `false`；当前只提供账号池与 Daily Warm-up 框架，不含真实第三方登录态抓取或账号共享能力。 |
| **账单与参考定价** | 价格表与固定 USD/CNY 汇率仅用于本地成本估算，未定价模型明确标注，不作为正式财务发票依据。 |
| **交叉编译与实机范围** | 六平台二进制已完成交叉编译验证，但自动测试运行在 Windows loopback/mock 环境，不宣称已完成全部目标操作系统实机测试或真实付费上游联调。 |

---

## 阅读路径

| 主题 | 入口 |
| :--- | :--- |
| 路线图与功能对照 | [Zamap 全量路线图](docs/ZAMAP-ROADMAP-AND-TASKS.zh-CN.md) · [Magpie 功能对照](docs/magpie-feature-parity.zh-CN.md) · [中转路线图](docs/RELAY-ROADMAP.zh-CN.md) |
| 架构与核心设计 | [单机控制面设计](docs/standalone-control-plane.zh-CN.md) · [本机资源与隐私设计](docs/S3.5-local-host-privacy.zh-CN.md) · [平台工具与 MCP 说明](docs/zamap-platform-tools.md) |
| 阶段验收记录 | [验收索引](docs/acceptance/README.md) · [单机成品化验收](docs/acceptance/task03-zamap-standalone-product.md) · [工作台界面刷新](docs/acceptance/workbench-ui-refresh.md) |
| 协作与决策记录 | [协作文档](docs/COLLABORATION.zh-CN.md) · [架构决策 ADR 目录](decisions) |

---

## 验证

在仓库根目录执行以下命令完成全量静态检查、单元测试、CLI 冒烟与 Web 工作台回归验证：

```powershell
$env:GOMEMLIMIT='3GiB'
go vet ./internal/... ./cmd/api ./cmd/zamap
go test -count=1 ./internal/... ./cmd/zamap
node --check internal/standalone/ui/app.js
node --check internal/standalone/ui/workbench.js
node scripts/test-standalone-ui.mjs
git diff --check
```

校验覆盖：全部 55 个 Go 包（网关四协议互转、103+ Agent 适配与回滚、11 种路由策略与意图路由、Library 4 类资产与 Per-Project、五大中间件、隐私脱敏与跨 SSE 还原、7 工具 MCP 与 SSRF 防护、定价/OTLP、`.zmb` 与 WebDAV/S3/GitHub 同步、平台自启/KeepAwake/自更新）以及 Playwright 12 视图 84 视口与 13 接口写入回归。所有自动测试均基于 loopback/mock 与临时目录，不调用真实付费 API。

---

## 维护

- **分支与发布状态**：仓库仅维护唯一主干分支 `main`；[.github/workflows/ci.yml](.github/workflows/ci.yml) 在每次提交与 PR 上执行 `gofmt`、`go vet`、`go test -race` 与打包校验，[.github/workflows/release.yml](.github/workflows/release.yml) 在推送 `v*` Tag 时自动发布六平台单文件与 `checksums.txt` 至 [GitHub Releases](https://github.com/17hwliao/zamap/releases)（首个版本 [`v0.1.0`](https://github.com/17hwliao/zamap/releases/tag/v0.1.0) 已发布）。版本号通过构建脚本 `-ldflags "-X main.version=..."` 注入 [cmd/zamap/main.go](cmd/zamap/main.go)。

```text
Zamap
├─ assets/                  深浅双主题自适应 SVG 品牌标识
├─ cmd/
│  ├─ zamap/                独立单机入口（CLI / TUI / serve / uninstall）
│  └─ api/                  原有独立服务端模式入口
├─ internal/
│  ├─ standalone/           单机控制面、四协议网关、MCP、管理 API 与内嵌 Web UI
│  ├─ agentconfig/          103+ Agent 适配器、JSONC/TOML/YAML/.env 改写、Drift、Profiles、WSL
│  ├─ presets/              44+ 供应商预设、models.dev 同步与多来源配置导入器
│  ├─ router/               11 种路由策略、嵌套组、会话亲和与小模型 Intent Routing
│  ├─ library/              instruction / mcp_server / skill / subagent 全局与项目级托管
│  ├─ searchmcp/            12 源联网搜索聚合与 SSRF 防护 web_fetch
│  ├─ mediamcp/             图片与视频生成 MCP 工具抽象
│  ├─ memory/               本地 SQLite 共享记忆库与对话自动提炼
│  ├─ pricing/              参考价格表、自定义定价与 USD/CNY 成本计算
│  ├─ otlp/                 轻量异步 OTLP/HTTP JSON Metrics & Traces 导出器
│  ├─ cloudsync/            WebDAV / AWS SigV4 S3 / 加密 GitHub 仓库同步
│  ├─ subscription/         默认关闭、local-only 的订阅账号池与 Daily Warm-up 框架
│  ├─ platform/             开机自启、Keep Awake、自更新校验与 Agent CLI 版本扫描
│  └─ tui/                  零外部依赖 8 面板终端工作台
├─ scripts/                 六平台单文件构建脚本与 Playwright UI 验收脚本
└─ docs/                    架构设计、路线图、Magpie 对照与阶段验收文档
```

---

## 许可

Copyright © 2026 17hwliao. 本项目遵循 **`GPL-3.0-only`** 许可协议发布，完整条款见根目录 [LICENSE](LICENSE)。分发本项目或其修改版本时，须同步提供对应源代码并保留原许可声明。
