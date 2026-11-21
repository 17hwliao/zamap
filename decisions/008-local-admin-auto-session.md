# 008 本机管理面自动会话

**状态：** Accepted  
**日期：** 2026-11-21

## 背景

standalone 管理 listener 强制绑定 loopback。要求用户从启动日志复制一次性 admin token，再登录本机管理页，会增加首次使用成本，且容易被误解为“调用网关还需要管理 Key”。数据面的客户端 Key 与管理面的本机会话是两套边界，不能用同一套交互表达。

## 决策

1. standalone 默认使用本机自动管理会话。`POST /admin/session` 在 loopback 请求中可接受空 JSON，返回 HttpOnly session cookie 和 CSRF token；管理页无需输入管理 Token。
2. 管理写操作仍必须通过 session、CSRF 和 Origin 校验。自动会话不取消修改请求保护。
3. `--require-admin-token` 保留显式管理 Token 模式；启用后空会话请求返回 401，必须提供数据库中的 admin token。
4. `--reset-admin-token` 继续作为恢复显式 Token 模式的维护命令。默认本机模式不打印 admin token。
5. `GET /` 在管理 listener 上重定向到 `/admin/`；本机访问数据 listener 的 `/` 时重定向到本机管理页。数据 API 仍只在 `/v1/*`。
6. 管理页改为固定侧栏工作台，不再提供登录表单。客户端接入 Key 仅在“接入 Key”页管理。

## 不改变

- 管理 listener 仍只允许 loopback。
- 数据面仍要求 `local` 或 `app_key`；自动管理会话不能调用 `/v1/*`。
- 非 loopback 管理、公网管理、TLS 和可信代理仍未实现。
- 客户端 Key 明文仍只在创建或轮换时返回一次。

## 验收

- loopback 下空 body 建立 session，并可直接读取 `/admin/state`。
- `--require-admin-token` 下空 body 返回 401，原 admin token 仍可建立 session。
- 管理页不包含登录表单；根地址和静态资源返回 200/302。
- 数据 listener 的本机根路径重定向到管理页。
