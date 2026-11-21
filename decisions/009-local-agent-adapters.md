# 009 本机 Agent 配置适配

- **状态：** Accepted
- **日期：** 2026-11-21
- **范围：** standalone 本机工作台

## 背景

magpie 的核心体验不是“再做一个模型网关”，而是读取本机 Agent 的配置、
只改该改的那个键，并在写坏时能恢复。S3.5a 只完成了只读扫描，
S3.5b 只生成了 OpenCode 配置片段，二者都没有真正写回本机配置。

## 决策

1. 新增 `internal/agentconfig`，把“读取现状 / 预览 / 写入 / 校验 / 回滚”
   收敛为一层适配器，而不是散落在 HTTP handler 或 UI 中。
2. 每个 Agent 只允许改自己负责的键：
   - OpenCode：`model`、`small_model`、`enabled_providers`、
     `provider.agentmesh.*`
   - Claude Code：`env.ANTHROPIC_*`、输出上限与 thinking 开关
   - Codex：顶层 `model` / `model_provider` 与
     `[model_providers.agentmesh]`
   - Gemini CLI：本轮只读；没有 Gemini 原生协议就不写入
3. 所有写入必须先预览，`apply` 要求 `confirm=true`；写前备份到
   `<data-dir>/agent-backups/<agent>/<timestamp>/`，写后重新解析校验，
   校验失败自动恢复原文件。
4. JSON 使用 sjson 做最小编辑后再按原缩进规范化空白；TOML 使用行级编辑，
   保留注释、空行和其他 section。无法安全处理的 JSONC 直接拒绝，不剥离注释。
5. 预览返回的 before/after/diff 必须脱敏：既隐藏本次写入的 Key，也隐藏
   原配置中已有的 `apiKey`、token、`sk-*`、`ghp_*`、`AIza*` 等值。
6. standalone 挂载共享网关的 Anthropic `/v1/messages`，并增加兼容层：
   丢弃网关不支持的顶层字段、把 `max_tokens` 夹到 4096、关闭不支持的
   thinking/output_config，通过响应头说明实际处理，而不是直接 400。

## 后果

- OpenCode 与 Claude Code 具备可用的写入闭环；Claude Code 走 Anthropic
  Messages，不再需要伪造 Chat Completions。
- Codex 只验证到配置层，`wire_api = "chat"` 仍需真实 Codex 端到端验证。
- Gemini CLI 明确标记为只读，不能用“写了配置”冒充已接入。
- 自动改写是显式操作，不在后台静默修改用户文件。
