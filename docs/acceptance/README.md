# 阶段复验入口

本目录的阶段记录只描述对应检查在当时实际覆盖的范围。所有命令均在
`AgentMesh-control-plane` 工作树执行，默认使用 Windows PowerShell 和
`GOMEMLIMIT=3GiB`。

| 阶段 | 证据 | 复验命令 |
| --- | --- | --- |
| S0 | [S0.md](S0.md) | `go test -count=1 ./internal/...` |
| S1a | [S1a.md](S1a.md) | `go test -count=1 ./internal/standalone -run '^TestS1A'` |
| S1a 本地工作台 | [S1a-local-workbench.md](S1a-local-workbench.md) | `go test -count=1 ./internal/standalone -run '^Test(LocalAdmin|RequireAdmin|DataPlaneRoot)'` |
| S1b | [S1b.md](S1b.md) | `go test -count=1 ./internal/standalone -run '^TestS1B'` |
| S2 | [S2.md](S2.md) | `go test -count=1 ./internal/standalone -run '^TestS2'` |
| S2.5 | [S2.5.md](S2.5.md) | `go test -count=1 ./internal/standalone -run '^TestS25'` |
| S3 | [S3.md](S3.md) | `go test -count=1 ./internal/standalone -run '^TestS3'` |
| S3.5a | [S3.5a.md](S3.5a.md) | `go test -count=1 ./internal/hostscan ./internal/localmodels ./internal/catalog ./internal/standalone` |
| S3.5b 配置片段 | [S3.5b 配置片段](S3.5b-config-snippet.md) | `python scripts/test-client-config.py` |
| S3.5c 占位符 | [S3.5c 占位符](S3.5c-placeholders.md) | `go test -count=1 ./internal/privacy` |
| S3.5d 授权核对 | [S3.5d 调研](S3.5d-authorization.md) | 官方文档核对 |
| S3.5e 地址校验 | [S3.5e 地址校验](S3.5e-address-validation.md) | `go test -count=1 ./internal/standalone -run '^TestValidateLANAddress$'` |
| S3.6 目录锁 | [S3.6 目录锁](S3.6-directory-lock.md) | `go test -count=1 ./internal/standalone -run '^TestDataDirLockAcrossProcesses$'` |
| S3.5f 本机 Agent 配置适配 | [S3.5f 配置适配](S3.5f-agent-adapters.md) | `go test -count=1 ./internal/agentconfig ./internal/standalone -run 'TestAgent|TestAnthropic|TestOpenCode|TestClaude|TestCodex'` |
| S3.5g 请求脱敏 | [S3.5g 请求脱敏](S3.5g-privacy-masking.md) | `go test -count=1 ./internal/privacy ./internal/standalone -run 'TestS35gPrivacy|TestPrivacyResponseWriter|TestRestoreStream|TestDetector'` |
| S3.5h 本机会话索引 | [S3.5h 会话索引](S3.5h-sessions.md) | `go test -count=1 ./internal/agentsessions ./internal/standalone -run 'TestScan\|TestSessions'` |
| S3.5i 资源库指令 | [S3.5i 资源库](S3.5i-library-instructions.md) | `go test -count=1 ./internal/library ./internal/standalone -run '^TestLibrary'` |
| S3.5j 插件中间件 | [S3.5j 插件中间件](S3.5j-plugins-middleware.md) | `go test -count=1 ./internal/standalone -run '^TestS35jMiddleware'` |
| S3.7 WorkBuddy × Codex × Zenbot | [S3.7 网关升级](S3.7-workbuddy-codex-zenbot.md) | `go test -count=1 ./internal/provider/workbuddy ./internal/codexcatalog ./internal/agentconfig ./internal/standalone` |
| 工作台界面刷新 | [工作台界面刷新](workbench-ui-refresh.md) | `node scripts/test-standalone-ui.mjs <admin-origin> <playwright-dir>` |
| S4（本地模拟） | [S4-local-simulation.md](S4-local-simulation.md) | `go test -count=1 ./internal/standalone -run '^TestS4'` |

## 统一收尾

```powershell
$env:GOMEMLIMIT='3GiB'
go test -count=1 ./...
go test -count=1 ./internal/...
go vet ./internal/... ./cmd/api
go build ./cmd/api
node --check internal/standalone/ui/app.js
node --check internal/standalone/ui/workbench.js
node --check scripts/test-standalone-ui.mjs
git diff --check
```

## 边界

- S3 使用 loopback 上的两个本地实例和 `httptest` 自签 TLS 模拟，不代表真实局域网设备验收。
- S3.5f 的写入测试使用临时 `HOME` 夹具；真实用户配置只做只读预览，没有写入。
- S3.5f 的 Codex 只验证配置写入，未用真实 Codex 验证 chat wire API；Gemini CLI 只读。
- S3.5g 使用规则检测与 `httptest` 上游；不包含本地小模型、per-Key profile、图片 OCR 或完整 DLP。
- S3.5h 只读索引本机会话元数据，不复制正文；不代表 magpie 的完整会话、成本或终端打开能力。
- S3.5i 只支持全局 instruction 资产；MCP server、skill、subagent 和项目内文件仍未实现。
- S3.5j 只覆盖 Go 原生 `onRequest` 的模型映射和系统提示；`onEvent`、`onResponse`、插件 Provider、市场与权限模型仍未实现。
- 工作台界面刷新仍是浏览器工作台/PWA，不是原生桌面应用；音效只做自动参数验证，未做人工听感验收。
- S4-local-simulation 使用 loopback、`httptest` TLS/反向代理和本地 SQLite，不代表真实域名、公网、MySQL/Redis 或多副本部署。
- S4 的 daily token limit 是本地成本保护阈值，不是货币计费或可信账单。
- 当前 Windows 环境无法完成 `go test -race`（cgo 构建失败）；race 需在具备可用 C 工具链的 Linux/CI 环境执行。
- 本次 `go test -count=1 ./...` 在 `GOMEMLIMIT=3GiB` 下通过；`cmd/local-benchmark` 的 Windows 链接内存风险仍可能存在，不能外推到其他机器。
