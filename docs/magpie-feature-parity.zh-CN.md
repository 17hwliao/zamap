# magpie 功能对照与 AgentMesh 缺口

**状态：** 2026-11-21
**对照对象：** [yetone/magpie](https://github.com/yetone/magpie) 的 README 与本地工作台实际路由/页面。
**口径：** “已实现”指当前工作树有代码和自动测试；“部分”指有可用子集但缺少 magpie 的关键能力；“未实现”指没有对应模块。

本文件只描述差距和下一步，不把本地模拟写成生产或已发布能力。

## 1. 导航逐项对照

| magpie | AgentMesh 现状 | 状态 | 已有能力 | 主要缺口 |
| --- | --- | --- | --- | --- |
| Agent | 工作台“Agents”页 | 部分 | 本机 Codex、Claude Code、Gemini CLI、OpenCode 检测；前三者的配置读取、预览、原子写入和回滚；Gemini CLI 只读 | 没有 magpie 的“每个 Agent 的模型快选/短列表”；没有 Profiles；没有 CLI 版本检查与升级；没有 WSL 内 Agent；覆盖 Agent 数量远少于 magpie |
| 会话 | 工作台“会话”页（S3.5h） | 已实现只读子集 | 只读索引四个 Agent 的会话；标题、来源、项目、更新时间、轮次、Claude Code token、恢复命令 | 不保存正文；没有跨会话全文搜索；没有按会话成本；不能在页面内直接打开终端；没有“会话粘在同一上游”的路由亲和 |
| 资源库 | 工作台“资源库”页（S3.5i） | 部分 | instruction 资产的保存、目标预览、托管块写入、备份、只删自己块的运行回滚 | MCP servers、skills、subagents；per-project 文件；多人并发编辑与冲突合并 |
| 供应商 | 工作台“服务商”页 | 部分 | Provider CRUD、`/models` 发现、连通性测试、AES-256-GCM 凭据、Ollama/LM Studio 本地 Provider、Remote AgentMesh Provider | 没有几十个内置预设；没有订阅 OAuth/ChatGPT/Claude/Copilot 账号；没有 CC Switch、Claude Code、Codex 配置导入；没有 models.dev 元数据；没有每 Key 独立代理 |
| 路由 | 工作台“路由组”页 | 部分 | 路由组、priority/weight/enabled、首包前 fallback、401/429/5xx 冷却、每 Key 限额与模型白名单 | 没有 `smart`/`order`/`rotate`/`usage`/`pace` 策略；没有嵌套组；没有 intent routing；没有会话粘性与 prompt-cache 亲和 |
| 网关 | standalone 数据面 + “本机资源”/“接入 Key” | 部分 | OpenAI Chat、Responses 子集、Anthropic Messages；设备 Key；局域网与 Remote AgentMesh 本地模拟；自签 TLS 的 TLS-insecure 选项；本地备份/恢复 | 没有 Docker/Compose 发行；没有 WebDAV/S3/Git 同步备份；没有 mDNS/二维码；没有 Gemini 原生协议；没有多副本共享 |
| 用量 | 工作台“用量”页 | 部分 | 分钟/日请求与 token、按 Key/Provider/模型聚合、冷却列表、持久化 | 没有价格表与货币成本；没有缓存/推理 token 单列；没有上下文窗口使用率；没有套餐余额窗口；没有 OTLP 导出；没有账单 |
| 脱敏 | 工作台“脱敏”页（S3.5g） | 部分 | 规则检测、`mask`/`block`、请求侧占位符、跨 SSE 事件恢复、命中记录、Try it、设置持久化 | 没有本地小模型检测器；没有 `warn` 动作；没有 Never-mask 列表；没有 per-Key profile；没有图片 OCR；没有“上游实际收到什么”的逐请求对照视图 |
| 插件 | 工作台“插件”页（S3.5j） | 部分 | Go 原生 `onRequest` 子集；模型映射、系统提示注入；Chat/Anthropic/Responses 统一生效；设置持久化与热更新 | 插件 Provider（npm/Bun）、`onEvent`/`onResponse`、插件市场与权限模型 |

## 2. magpie 有、导航之外的差距

| 能力 | AgentMesh | 说明 |
| --- | --- | --- |
| Profiles | 未实现 | 一次保存/切换所有 Agent 的模型与入口配置 |
| 搜索 / 图片 / 视频工具 | 未实现 | 通过 MCP 或本地工具向任意 Agent 提供 |
| 每日预热 / Keep awake | 未实现 | 订阅额度窗口与桌面常驻能力 |
| 导入链接与订阅发现 | 未实现 | 从厂商页面或本机登录态导入 |
| 客户端配置自动改写 | 部分实现 | AgentMesh 已有 Agent 配置写入，但覆盖面和“只改一个键、保留注释/顺序”的适配数量少于 magpie |
| 使用统计与遥测 | 未实现 | magpie 的匿名使用统计；AgentMesh 当前没有 |

## 3. 已落地的纵向切片

### 会话（S3.5h）

- 新增 `internal/agentsessions`：只读索引 Codex、Claude Code、Gemini CLI、OpenCode 的会话元数据。
- 新增 `GET /admin/sessions` 与 `GET /admin/sessions/{source}/{id}`，走现有管理会话、CSRF 和同源校验。
- 工作台新增“会话”页：来源筛选、标题/项目/模型搜索、恢复命令复制、来源状态。
- 隐私边界：不复制正文，不新增会话表；标题截断并经过现有隐私规则脱敏；拒绝符号链接、目录联接和 reparse point；文件和扫描时间有上限。

详细验收见 [S3.5h 会话索引](acceptance/S3.5h-sessions.md)，决策见 [011](../decisions/011-local-session-index.md)。

### 资源库 · instruction（S3.5i）

- 新增 `internal/library` 与 `library_assets` / `library_bindings`。
- 工作台新增“资源库”页：新建资产、勾选 Codex / Claude Code / Gemini CLI / OpenCode、预览差异、应用、回滚。
- 写入使用托管块和原子写；回滚只删除 AgentMesh 写入的块；手工修改默认拒绝。

详细验收见 [S3.5i 资源库](acceptance/S3.5i-library-instructions.md)，决策见 [012](../decisions/012-library-managed-instructions.md)。

## 4. 建议实现顺序

1. **资源库 · MCP server**：在已完成的 instruction 切片上增加 MCP server 配置，仍要预览、原子写和只撤销自己写入内容。
2. **插件中间件扩展**：在已完成的 Go 原生 `onRequest` 子集上，再评估响应 hook、事件 hook、权限模型和插件 Provider；继续不默认引入 Bun/JS 运行时。
3. **供应商预设与导入**：内置常用 OpenAI 兼容预设，支持从现有 Agent 配置导入，仍不接订阅 OAuth。
4. **用量成本与配额窗口**：价格表、缓存/推理 token、预算告警；不把钱和可信账单混为一谈。
5. **路由策略**：在现有路由组上补 `order`/`rotate`/`usage`/`smart`，再做 intent routing。
6. **插件 Provider 与订阅**：最后再做外部进程/Bun 和 OAuth，因为它们会扩大信任边界。

仍然不做：直接复制 magpie 代码、把本地模拟写成公网已验证、在没有评审的情况下默认引入第三方 JS 执行。
