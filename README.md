# Zamap

**本机 AI Agent 网关与统一工作台。** 一个纯 Go 单文件程序，把 Agent 配置、模型服务商、路由、用量、共享资产与加密备份放在一起。运行时无需 MySQL、Redis、Node.js、Docker、CGO 或 WebView。

Zamap 基于 AgentMesh 网关发展，Go module 保持 `agentmesh` 以兼容现有包。默认入口是 `cmd/zamap`；原有 `cmd/api` 与部署文档面向独立服务端模式。

```text
103+ Agent / Plugin Agent / CLI / TUI / 浏览器
                  │
     本机管理面 127.0.0.1:18081
       会话 + CSRF + Origin/Host 校验
                  │
 SQLite 目录 + 加密凭据 → 不可变路由快照
                  │
     网关数据面 127.0.0.1:18080
 四协议转换 / 路由 / 配额 / 隐私 / 中间件
                  │
      API Provider / Ollama / LM Studio
```

## 快速开始

使用与 [go.mod](go.mod) 匹配的 Go 工具链（当前 Go 1.26.11），在仓库根目录执行：

```sh
go build -o zamap ./cmd/zamap
./zamap version
./zamap serve
```

Windows 可构建 `zamap.exe` 后运行 `./zamap.exe serve`。启动输出管理地址与首次创建的本机 API Key。访问 `http://127.0.0.1:18081/admin/`，添加服务商、发现并启用模型，再连接 Agent。

默认数据目录 `~/.zamap`，可通过 `ZAMAP_DATA_DIR` 或 `serve --data-dir <path>` 更改。端口由 `--addr` / `--admin-addr` 指定。保管主密钥与备份；API Key、同步凭据在本地加密存储。

## CLI

管理运行中网关的命令支持 `--admin-url http://127.0.0.1:18081`，自动建立本机会话。若启用 `--require-admin-token`，通过 `ZAMAP_ADMIN_TOKEN` 或 `--admin-token-env <name>` 提供管理员令牌。

```sh
zamap provider list
zamap provider add deepseek <api-key>
zamap provider import --from claude-code --file /path/to/settings.json
zamap provider import --from opencode --file /path/to/opencode.json
zamap provider import --from link --link 'zamap://import?slug=example&base_url=https%3A%2F%2Fexample.com%2Fv1'
zamap group add fast --models deepseek/deepseek-chat,group/fallback --strategy smart --affinity session
zamap group list
zamap quota
zamap bills --currency CNY
zamap web
zamap tui
zamap tui --once --admin-url http://127.0.0.1:18081
```

Provider 导入只读源文件，写入本机目录，不发起付费聊天。链接与命令行 API Key 可能包含敏感信息，避免放入共享终端历史。`web` 输出工作台 URL。

连接 Agent 时设置 `ZAMAP_API_KEY` 为已有网关 Key，或传 `--api-key`：

```sh
zamap claude deepseek/deepseek-chat
zamap codex group/fast --api-key <local-api-key>
zamap agents preview --agent claude-code --model deepseek/deepseek-chat
zamap agents connect --agent claude-code --model deepseek/deepseek-chat
zamap agents drift --agent claude-code
zamap agents disconnect --agent claude-code
zamap save work
zamap profiles list
zamap use work
zamap profiles delete work
```

快捷别名：`claude → claude-code`、`gemini → gemini-cli`、`vscode → vscode-chat`、`cursor → cursor-cli`、`kimi → kimi-code`、`qwen → qwen-code`、`minimax → minimax-code`。完整 ID 与支持级别见 `zamap agents list --json`。103+ 适配器覆盖不同支持级别，只读适配器不会伪装为可写。连接前备份、写入后验证；Drift 标记外部修改，Disconnect 恢复首次连接前配置。Profiles 保存模型方案，不保存明文 API Key，切换时可提供 `ZAMAP_API_KEY` / `--api-key`。

## TUI 与 Web 工作台

TUI 使用标准库 ANSI 渲染与原生终端输入，支持 Windows、Linux、macOS。`1–8`、Tab、左右键切换 Overview、Agents、Providers、Groups、Usage & Bills、Sessions、Library、Sync & MCP；上下键选择，`/` 搜索，`r` 刷新，`q` / Ctrl+C 退出。每 5 秒刷新当前面板；非 TTY 或 `--once` 输出全部面板快照。读取失败保留旧数据并显示错误。

Web 无需前端构建，提供 12 个页面：

| 页面 | 可用操作 |
| --- | --- |
| Agents | 检测到 / 全部适配器、搜索、配置预览与写入、Drift、Disconnect、Profiles 保存/切换/删除 |
| 服务商 | 44+ 预设填充、链接预览/确认导入、发现与启用模型、连接测试 |
| 模型与路由组 | 模型启停、能力设置、成员权重/优先级、嵌套组、六种策略、五种亲和模式 |
| 资源库 | instruction、mcp_server、skill、subagent 的创建、编辑、预览、应用、回滚与删除 |
| 用量 | 请求/token、冷却状态、USD/CNY 估算账单、自定义模型与缓存价格 |
| 会话 | 本机会话搜索、来源筛选、恢复命令，支持扩展和 WSL 来源 |
| 本机资源 | Agent/本地模型发现、Memory 搜索、MCP 地址、WebDAV/S3 配置与 Push/Pull、OTLP 开关 |
| 隐私、插件与接入 Key | 脱敏规则与测试、请求中间件、独立客户端 Key 和限额 |

黑红 Neon 界面采用像素网格覆盖→交换→揭示切屏，按钮共享可关闭的轻触声。支持键盘、窄屏、减少动态效果与同源 CSP。

## 网关与路由

支持 OpenAI Chat Completions、Responses、Anthropic Messages 和 Gemini 请求转换及流式交互。公开模型 ID 为 `<provider>/<model>`，路由组为 `group/<name>`。策略：`order`、`rotate`、`usage`、`weight`、`smart`、`pace`；亲和模式：`auto`、`session`、`turn`、`off`、`strict`。支持嵌套组、失败冷却、每 Key 配额、全局并发/请求体/IP 限制。

五类中间件覆盖模型映射、系统提示、思考预算、工具结果压缩与上下文规则。能力受上游模型与协议支持范围约束，转换不保证各厂商语义相同。

## MCP 与共享记忆

`POST http://127.0.0.1:18080/mcp` 提供 JSON-RPC，使用已有网关 Key 做 Bearer 认证。六个工具：`web_search`、`web_fetch`、`generate_image`、`memory_save`、`memory_search`、`memory_delete`。图片生成使用显式配置的模型，可能产生费用；网页抓取受大小与网络目标安全限制。

```sh
zamap search 'query'
zamap tool memory_search '{"query":"project"}'
```

搜索源支持 Tavily、Brave、Exa、Firecrawl、Jina、SearXNG、自定义接口与 Key 轮换。工作台搜索源设置格式如下；仅在调用搜索工具时访问所配置服务：

```json
[{"kind":"searxng","endpoint":"http://127.0.0.1:8888/search","strategy":"order"}]
```

## 隐私、账单与同步

隐私增强默认关闭，可选择脱敏或阻止，并支持 SSE 占位恢复；它不是操作系统沙箱或完整 DLP。价格按百万 token 配置，可覆盖输入、输出、缓存读/写。账单为估算，未定价请求明确标识；CNY 使用固定估算汇率，不代表实际汇率或发票。OTLP 默认关闭，仅导出限定运行指标，不发送提示词、凭据或 Memory 正文。

WebDAV/S3 存储加密 `.zmb` 归档。设置在本机加密保存；归档密码只用于本次操作，不写浏览器存储。Pull 会还原网关配置，请先备份。

```sh
zamap sync push
zamap sync pull
zamap serve --backup-file backup.zmb --backup-passphrase-env ZAMAP_BACKUP_PASSPHRASE
zamap serve --restore-file backup.zmb --backup-passphrase-env ZAMAP_BACKUP_PASSPHRASE
```

## 实验性订阅桥接

`--enable-subscription-adapters` 默认 **false**。开启仅启用 `internal/subscription` 框架，不会自动导入订阅、读取浏览器 Cookie 或系统凭据；当前没有内置真实订阅厂商适配器。接入者须确认服务条款，显式注册一个账号一个 Provider 的刷新、撤销与调用回调。

账号池支持多账号元数据、刷新 singleflight、撤销、401/429 冷却与 `POST /subscription/<account-id>` 桥接。必须同时使用 local Key 和 loopback 来源，拒绝应用 Key、局域网与公网。Daily Warm-up 在本机时间 09:00–10:00 每天检查一次已注册账号的 token，不发起模型生成；支持注入时钟。账号池在进程内，重启后需重新登记。

边界见 [本机资源与隐私设计](docs/S3.5-local-host-privacy.zh-CN.md)。管理面始终 loopback；`--allow-lan` 仅放开数据面，不放开订阅桥接。公网共享、账号共享服务与凭据抓取不属于产品能力。

## 还原与卸载

先停止 Zamap，再检查还原计划：

```sh
zamap uninstall --dry-run
zamap uninstall
zamap uninstall --purge
```

按 `applied.json` 对已连接 Agent 执行 Disconnect，兼容历史 Web 与 CLI 两处账本。任一还原失败会停止并保留数据。默认保留数据目录，显式 `--purge` 才删除。最后手动删除已停止的单文件。本构建不安装服务、启动项、安装器或 Windows 卸载登记；自行添加的系统启动项需移除。

## 跨平台构建与验证

```powershell
./scripts/build-zamap.ps1 -Version 0.1.0
# 可选：-Targets windows/amd64,linux/arm64
```

```sh
sh scripts/build-zamap.sh 0.1.0
# 可选：sh scripts/build-zamap.sh 0.1.0 linux/amd64
```

默认构建 Windows/macOS/Linux 的 amd64 与 arm64 单文件到 `dist/`，CGO 禁用，通过 `-X main.version=...` 注入版本。`dist/` 不入库。交叉编译成功不代表各目标设备已实测。

```sh
go vet ./internal/... ./cmd/api ./cmd/zamap
go test -count=1 ./internal/... ./cmd/zamap
node --check internal/standalone/ui/app.js
node --check internal/standalone/ui/workbench.js
node scripts/test-standalone-ui.mjs
git diff --check
```

浏览器回归使用已安装的 Playwright 开发工具，自动启动临时静态服务、拦截全部 API，覆盖桌面及 430/390/360/320px、读写联动、CSRF、竞态、键盘、静音与减少动态效果。可用 `PLAYWRIGHT_MODULE_DIR` 指定工具目录，`PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH` 指定已有 Chrome/Edge。它们不是运行依赖。测试只使用临时目录和模拟上游，不应调用付费 Provider 或写入真实 Agent 配置。

## 文档与许可

- [本机控制面、隐私与订阅边界](docs/S3.5-local-host-privacy.zh-CN.md)
- [协议与上下文设计](docs/gateway-protocol-design.md)
- [客户端集成](docs/client-integration.md)
- [历史阶段验收](docs/acceptance/)

GPL-3.0-only，见 [LICENSE](LICENSE)。
