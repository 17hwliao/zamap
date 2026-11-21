# 本地管理工作台验收

**日期：** 2026-11-21  
**分支：** `codex/local-host-privacy`  
**范围：** standalone 本机管理入口、自动会话和侧栏工作台。

## 已验收

- 默认 standalone 模式下，管理 listener 根路径 `302` 到 `/admin/`。
- 本机访问数据 listener 根路径 `302` 到本机管理页；`/healthz` 和 `/v1/*` 行为不变。
- `POST /admin/session` 使用 `{}` 即可建立本机会话并返回 CSRF；管理页不再出现 admin Token 输入框。
- 管理写操作仍需要 session、CSRF 和同源 Origin。
- `--require-admin-token` 下空 body 会话返回 `401`，数据库中原 admin token 仍可登录。
- 页面改为固定侧栏工作台：概览、服务商、模型目录、路由组、用量、本机资源、接入 Key。
- 概览、服务商、本机资源和接入 Key 页面已通过 Playwright 在 `1440×900` 浏览器视口中检查；无控制台错误。
- `860×720` 窄视口下侧栏折叠为图标栏，主要表单仍可用。
- PWA manifest、图标和 standalone display 元数据由管理 listener 提供；浏览器支持时可按独立应用窗口打开，本轮未执行实际安装。

## 自动验证

```powershell
node --check internal/standalone/ui/app.js
$env:GOMEMLIMIT='3GiB'
go test -count=1 ./internal/standalone
```

通过项：

- `TestLocalAdminSessionNeedsNoToken`
- `TestRequireAdminTokenKeepsExplicitAuthentication`
- `TestDataPlaneRootRedirectsLocalBrowserToApp`

## 边界

- 本轮仍是浏览器工作台/PWA，不是 Wails 或原生桌面二进制。
- 自动会话只在 loopback listener 下成立；没有实现远程管理。
- 没有执行真实 Provider 调用；本轮只验证管理体验和既有本地 mock/自动测试。
