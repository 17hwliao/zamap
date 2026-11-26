# AgentMesh → Antigravity 交接单

**交接时间：** 2026-11-26
**交接对象：** Antigravity（反重力）
**项目工作树：** `C:/Users/17hwliao/Documents/ChatGPT/agent网关/_agentmesh_repo`
**真实路径：** `C:/Users/17hwliao/Documents/ChatGPT/实习/work/AgentMesh-control-plane`
**分支 / HEAD：** `codex/local-host-privacy` / `f8a2a6d`
**工作树状态：** 干净

本文是给 Antigravity 的交接单。直接复制第 1 节提示词即可开始接手；详细背景见 [项目协作文档](COLLABORATION.zh-CN.md)。

## 1. 给 Antigravity 的提示词

```text
你接手一个已有的 Go 模型网关项目 AgentMesh。

工作树：
C:/Users/17hwliao/Documents/ChatGPT/agent网关/_agentmesh_repo
（这是 junction，真实路径是 C:/Users/17hwliao/Documents/ChatGPT/实习/work/AgentMesh-control-plane）

当前分支：codex/local-host-privacy
当前 HEAD：f8a2a6d

先做只读接手，不要修改代码，不要提交，不要推送：
1. 阅读 docs/COLLABORATION.zh-CN.md、docs/RELAY-ROADMAP.zh-CN.md、
   docs/magpie-feature-parity.zh-CN.md、docs/standalone-control-plane.zh-CN.md、
   docs/S3.5-local-host-privacy.zh-CN.md。
2. 阅读 docs/acceptance/README.md 和最近阶段 S3.5f–S3.5j 的验收记录。
3. 核对 git 分支、HEAD、工作树状态。
4. 运行：
   $env:GOMEMLIMIT='3GiB'
   go test -count=1 ./internal/...
   go vet ./internal/... ./cmd/api
5. 用一个临时数据目录启动 standalone，确认数据面 127.0.0.1:18080
   和管理面 127.0.0.1:18081/admin/ 可访问。

硬约束：
- 不要触碰主工作区 C:/Users/17hwliao/Documents/ChatGPT/实习/work/AgentMesh
  的 feat/free-tier-catalog 未提交免费池改动。
- 不调用真实付费 Provider；验收只用 mock / loopback。
- 本分支只允许 loopback listener，不要把本地模拟写成真实局域网或公网。
- 不引入 Bun/JS 插件运行时；插件扩展先走 Go 原生实现。
- 没有明确授权不推送、不创建 PR、不打标签、不发 Release。
- 不把 catalog.db、master.key、日志、exe 或测试数据提交进仓库。

本轮输出：
1. 你对当前架构、控制面/数据面边界和已完成能力的理解；
2. 当前测试与启动结果；
3. 下一步最高优先级工作清单和风险；
4. 等待用户确认后再开始修改代码。
```

## 2. 项目地址

| 用途 | 地址 |
| --- | --- |
| 当前开发工作树（推荐） | `C:/Users/17hwliao/Documents/ChatGPT/agent网关/_agentmesh_repo` |
| 真实仓库路径 | `C:/Users/17hwliao/Documents/ChatGPT/实习/work/AgentMesh-control-plane` |
| 外层工作区 | `C:/Users/17hwliao/Documents/ChatGPT/agent网关` |
| 主工作区（勿动） | `C:/Users/17hwliao/Documents/ChatGPT/实习/work/AgentMesh` |

主工作区当前在 `feat/free-tier-catalog`，有 14 项未提交的免费池改动。不要 reset、clean、checkout 或覆盖该目录。

## 3. 接手前必读

1. [项目协作文档](COLLABORATION.zh-CN.md)：基线、架构、模块、阶段、约束、缺口。
2. [中转控制面路线图](RELAY-ROADMAP.zh-CN.md)：S0–S5 的阶段边界。
3. [magpie 功能对照](magpie-feature-parity.zh-CN.md)：哪些像 magpie、哪些还没有。
4. [单机控制面设计](standalone-control-plane.zh-CN.md)：Snapshot、Principal、SQLite、管理面。
5. [S3.5 本机资源设计](S3.5-local-host-privacy.zh-CN.md)：Agent 配置、脱敏、会话、资源库、插件。
6. [阶段复验入口](acceptance/README.md)：每个阶段实际跑过的命令与边界。

## 4. 当前已完成

- S1a：SQLite catalog、Provider CRUD、模型发现/测试、Snapshot 热加载、本机 Key。
- S1a 工作台：免手工 Token 的 loopback 管理会话、侧栏工作台。
- S1b：多设备 Key、撤销、轮换、最后使用时间和基础限额字段。
- S2：路由组、首包前 fallback、401/429/5xx 冷却、用量、RPM 和模型白名单。
- S2.5：Responses 子集。
- S3：双实例 Remote AgentMesh、设备 Key 隔离、自签 TLS 的 `tls_insecure` 本地模拟。
- S3.5a：只读 Agent 扫描、Ollama/LM Studio 发现。
- S3.5f：Codex / Claude Code / OpenCode 配置预览、原子写、备份、回滚；Anthropic Messages。
- S3.5g：规则脱敏、阻止模式、跨 SSE 事件占位符还原。
- S3.5h：只读本机会话索引和恢复命令。
- S3.5i：instruction 资源库、托管块、预览/应用/回滚。
- S3.5j：Go 原生请求中间件（模型映射、系统提示），三协议统一生效。
- S4 本地模拟：管理面隔离、TLS 包装、IP/并发/体积/日 token 限制、审计、备份恢复。

## 5. 运行方式

```powershell
cd "C:\Users\17hwliao\Documents\ChatGPT\agent网关\_agentmesh_repo"
go run ./cmd/api --standalone --data-dir .\data
```

- 数据面：`http://127.0.0.1:18080`
- 管理面：`http://127.0.0.1:18081/admin/`
- 首次启动的 `local` Key 只在管理页展示一次。
- 需要显式管理 Token：`--require-admin-token`。

验证：

```powershell
$env:GOMEMLIMIT='3GiB'
go test -count=1 ./internal/...
go vet ./internal/... ./cmd/api
go build -o $env:TEMP\agentmesh-api.exe ./cmd/api
node --check internal/standalone/ui/app.js
git diff --check
```

已知限制：

- Windows 上 `go test ./...` 可能在 `cmd/local-benchmark` 链接阶段因内存不足失败。
- `-race` 需要 Linux/CI 的 C 工具链，本机 Windows 未完成。
- 所有验收使用 mock / loopback，不代表真实 Provider、真实局域网或公网。

## 6. 建议下一步

| 优先级 | 工作 |
| --- | --- |
| P0 | 真实局域网/公网边界：显式 LAN 开关、管理面隔离、真实双机、TLS/反代/可信代理 |
| P1 | 配额与路由硬化：原子 `Reserve → Settle`、并发硬限额、真实加权调度 |
| P1 | 插件扩展：`onResponse`/`onEvent`、Provider 预设与配置导入 |
| P1 | 资源库扩展：MCP server、skill、subagent |
| P2 | 成本、加密 `.agmbackup`、per-Key 脱敏、完整 Responses/Gemini 原生 |

## 7. 交接验收

- [ ] 能复述控制面/数据面边界和 Snapshot 规则。
- [ ] 能说明主工作区免费池改动为什么不能碰。
- [ ] `go test -count=1 ./internal/...` 通过。
- [ ] 能启动 standalone 并完成一次 mock 上游 SSE 调用。
- [ ] 能指出至少三个已知缺口，并区分“已验收集成本地模拟”和“真实部署”。
- [ ] 没有推送、PR、标签或 Release。

交接完成后，下一步具体目标由用户指定；在此之前只做只读接手和方案，不改代码。
