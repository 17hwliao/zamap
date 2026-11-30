# S3.5 任务清单

**状态** S3.5a 已通过 Windows 自动验收；S3.5f、S3.5g、S3.5h、S3.5i、S3.5j 已完成各自纵向切片。后续阶段的独立交付见 [阶段复验入口](../../docs/acceptance/README.md)。

S3.5a 的实际验收范围见 [验收记录](../../docs/acceptance/S3.5a.md)。后续工作边界见 [分工与设计稿](parallel-design.md)。

## 本地工作台界面统一（2026-11-29）

范围为当前 standalone 分支的 12 个页面；沿用现有管理 API、自动本机会话和写入确认语义。

- [x] 统一黑红配色、概览层级、目录表格、表单、状态、预览和凭据展示。
- [x] 桌面与窄屏导航、键盘焦点、快速切换、滚动位置和减少动态效果。
- [x] 轻触音效及悬停去重，静音、音量与浏览器偏好保存。
- [x] 使用临时目录和 loopback mock 验证页面、目录操作与调用闭环；不写真实客户端配置。
- [x] 记录自动验证、未验证项及与既有后端验收问题的边界，见 [工作台界面刷新](../../docs/acceptance/workbench-ui-refresh.md)。

## S3.5a：只读扫描与本地模型目录

### T001：宿主扫描框架

- [x] 新增 `internal/hostscan` 类型、扫描根目录限制和超时。
- [x] 实现 PATH 绝对目录发现，拒绝相对项和 UNC。
- [x] 实现已知 Codex、Claude Code、Gemini CLI、OpenCode 目录发现。
- [x] 实现 symlink、Windows junction、reparse point 拒绝。
- [x] 不执行发现到的二进制，不读取浏览器 Cookie 或密码库。
- [x] 扫描结果只返回元数据和状态。

### T002：本地模型发现

- [x] 实现 Ollama `/api/tags` 解析。
- [x] 实现 LM Studio `/v1/models` 解析。
- [x] 只接受 loopback endpoint；限制响应体、超时和重定向。
- [x] 服务不可达时返回稳定错误，不影响 standalone 启动。

### T003：Provider 和模型目录

- [x] 增加 `ollama`、`lmstudio` Provider 类型。
- [x] 实现本地 Provider 导入，使用 no-auth 和 `/v1` 聊天端点。
- [x] 复用模型 upsert：新模型 disabled、手工字段保留、缺失标 stale。
- [x] 验证重启后 Provider、模型和启用状态持久化。

### T004：管理 API 和 UI

- [x] `GET /admin/host/agents`
- [x] `POST /admin/host/scan`
- [x] `POST /admin/host/local-models/scan`
- [x] `POST /admin/host/local-models/import`
- [x] 所有管理写操作使用 session、CSRF、Origin 校验。
- [x] 管理页增加“本机资源”区域，显示 Agent 状态和本地模型发现。

### T005：测试与验收

- [x] 单元测试扫描路径、reparse 拒绝和敏感信息不泄漏。
- [x] mock Ollama/LM Studio 测试发现、导入、默认禁用和 stale。
- [x] 集成测试重启持久化。
- [x] `go test`、`go vet`、`go build`、`node --check`、`git diff --check`。
- [x] 创建 `docs/acceptance/S3.5a.md`。
- [x] 更新文档导航和阶段复验入口。

## S3.5b：安全接入片段与单 Adapter 自动写入

- [x] 只读生成可复制的 OpenCode 1.x Chat Completions 片段。
- [ ] 选择并验证唯一自动写入 Adapter。
- [ ] `config_change_plans`、`plan_id`、`expected_hash`、diff 和加密快照。
- [ ] allowlist、ACL、运行中检测和 rollback 条件。
- [ ] hash 漂移、symlink/junction、失败写入和回滚测试。

## S3.5c：隐私 profiles

- [x] 请求级随机占位符、输入校验及展示文本恢复单元测试。

- [x] 全局 `privacy_settings`、默认关闭、`mask` / `block` 两种动作。
- [x] 规则检测、自定义词、JSON 文本字段遍历和请求侧替换。
- [x] Chat SSE 跨 `delta.content` 事件恢复；tool arguments 使用同一 JSON 路径机制。
- [x] `privacy_events` 只记录 Key、动作、类别和次数；`catalog.db` 明文检查。
- [x] `/admin/privacy`、`/admin/privacy/test` 与工作台“脱敏”页。
- [x] 创建 [S3.5g 验收](../../docs/acceptance/S3.5g-privacy-masking.md) 与 [决策 010](../../decisions/010-privacy-masking.md)。

- [ ] `privacy_profiles` 和每 Key 绑定。
- [ ] Responses 事件、Anthropic 事件的独立专项验收。
- [ ] 本地小模型检测器、图片 OCR、剪贴板和文件系统边界。
- [ ] 高并发吞吐与日志/trace/backup 全链路敏感值扫描。

## S3.5h：本机会话索引

- [x] 新增 `internal/agentsessions`，只读索引 Codex、Claude Code、Gemini CLI、OpenCode。
- [x] 读取 Codex `session_index.jsonl`；rollout 仅在单会话详情按 2 MiB 上限读取元数据。
- [x] 解析 Claude Code summary、usage、cwd 和 sessionId。
- [x] 解析 Gemini CLI 头信息和 user/gemini 轮次。
- [x] 解析 OpenCode session JSON（只保留顶层会话）。
- [x] 标题脱敏、截断；不返回正文、工具参数和思考内容。
- [x] 拒绝 symlink、Windows junction/reparse point；限制文件数、单文件字节数和扫描时间。
- [x] `GET /admin/sessions`、`GET /admin/sessions/{source}/{id}`。
- [x] 工作台“会话”页：来源筛选、搜索、恢复命令复制、来源状态。
- [x] 决策 011 与 [S3.5h 验收](../../docs/acceptance/S3.5h-sessions.md)。
- [ ] 跨会话正文搜索。
- [ ] 按会话成本与价格表。
- [ ] 页面内直接打开终端。
- [ ] 会话粘性与 prompt-cache 路由亲和。

## S3.5i：资源库 instruction

- [x] 新增 `library_assets`、`library_bindings` 与 catalog CRUD。
- [x] 新增 `internal/library`：托管块、预览、原子写、备份、回滚。
- [x] 固定 Codex / Claude Code / Gemini CLI / OpenCode 四个全局指令目标。
- [x] 回滚只删除 AgentMesh 写入的块；手工修改默认拒绝，显式 `force` 才删除。
- [x] 拒绝符号链接、junction/reparse point 和标记注入；内容上限 64 KiB。
- [x] `/admin/library` 增删改查、preview、apply、rollback。
- [x] 工作台“资源库”页：新建、目标勾选、差异预览、应用记录、回滚、删除。
- [x] 决策 012 与 [S3.5i 验收](../../docs/acceptance/S3.5i-library-instructions.md)。
- [ ] MCP server 配置资产。
- [ ] skill 与 subagent 资产。
- [ ] per-project 指令与多人并发冲突合并。

## S3.5d：订阅实验适配器

## S3.5j：Go 原生插件中间件

- [x] 新增 `middleware_settings`，默认关闭并持久化。
- [x] 实现 `model-map`：源模型映射到当前启用的模型或路由组，禁止源目标相同。
- [x] 实现 `system-prompt`：Chat/Responses 前置 system；Anthropic 原生 `system` 前置拼接。
- [x] 统一接入 Chat Completions、Anthropic Messages 和 Responses 子集，顺序为中间件 → 脱敏 → 配额/路由。
- [x] 新增 `GET/PUT /admin/middleware`、审计和稳定错误映射。
- [x] 工作台新增“插件”页：开关、提示、映射表、目标提示和热保存。
- [x] 专项测试映射、提示注入、关闭透传、未知目标 422 和重启持久化。
- [x] 决策 013 与 [S3.5j 验收](../../docs/acceptance/S3.5j-plugins-middleware.md)。
- [ ] `onEvent` 与 `onResponse`。
- [ ] 插件 Provider（npm/Bun）、插件市场和权限模型。

## S3.5d：订阅实验适配器

- [x] 核对 OpenAI 官方开源授权路径与 Anthropic 个人订阅限制。

- [ ] `--enable-subscription-adapters`，默认 false。
- [ ] 一个订阅账号对应一个 Provider。
- [ ] 显式导入、外部引用、刷新单飞、撤销和失败冷却。
- [ ] local-only 在 Snapshot/路由层强制。
- [ ] 条款/风控提示和不共享测试。

## S3.5e：真实局域网

- [x] RFC1918 地址和已分配接口校验单元测试。

- [ ] `AllowLANListen` 和显式启动参数。
- [ ] 管理面继续 loopback。
- [ ] 数据面 LAN 绑定、设备 Key 和 CIDR/撤销边界。
- [ ] 同网两台真实设备验收；记录管理面不可达。

## S3.6：备份硬化

- [x] `agentmesh.lock` 单写者锁及 Windows 跨进程竞争测试。
- [ ] 版本化 `.agmbackup`、认证加密和 manifest。
- [ ] 离线恢复、预检、校验和原子替换。
- [ ] 错误密码、篡改、截断、磁盘不足和中断测试。
- [ ] 旧明文目录备份兼容导入。
