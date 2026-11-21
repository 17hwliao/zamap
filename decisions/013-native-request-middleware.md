# 013 Go 原生请求中间件

- **状态：** Accepted
- **日期：** 2026-11-21
- **范围：** S3.5j

## 背景

magpie 的插件体系包含插件 Provider、`onRequest` / `onEvent` / `onResponse` 和插件市场。AgentMesh 需要对照补齐最常用的请求改写能力，但引入 Bun/npm 运行时会扩大信任边界，也会把第三方代码和本地凭据放进同一进程。

## 决策

1. **本轮做 Go 原生中间件，不做 JS 运行时。** 第一批内置 `model-map` 和 `system-prompt`，默认关闭，保存后热生效。
2. **请求顺序固定。** `/v1/chat/completions`、`/v1/messages` 和 `/v1/responses` 先做模型映射和系统提示，再交给脱敏、配额、路由和 Provider 解码。
3. **目标必须在当前可用目录中。** 映射目标必须命中已启用的模型或路由组；源等于目标视为环，禁止保存。
4. **按协议注入提示。** Chat Completions 与 Responses 在消息列表前插入 system；Anthropic 保留原生 `system` 字段，已有 system 时前置拼接，不伪造 user 消息。
5. **改写前限长。** 请求体上限 8 MiB，系统提示上限 8 KiB，映射最多 100 条；响应不落盘，审计只记录开关、映射和提示长度。
6. **不实现插件 Provider 和市场。** 外部进程、npm/Bun、第三方 hook、权限模型和 `onEvent` / `onResponse` 留待后续独立评审。

## 后果

- 优点：无外部运行时、默认零攻击面、可持久化、三协议统一改写，能覆盖 magpie 中 model map 与 system prompt 的核心场景。
- 限制：不是通用插件系统；没有事件级和响应级 hook；没有权限审批；不兼容 magpie 插件包。
