# Zamap 单机成品化验收（2026-12-07）

结论：完成任务范围内 CLI、TUI、Web 联动、订阅桥接框架、跨平台构建与文档。未新增 Go 依赖。

## 实际验证

以下要求命令均以退出码 0 完成，Go 验证设置 `GOMEMLIMIT=3GiB`：

```powershell
go vet ./internal/... ./cmd/api ./cmd/zamap
go test -count=1 ./internal/... ./cmd/zamap
go build -o $env:TEMP\zamap.exe ./cmd/zamap
& $env:TEMP\zamap.exe version
& $env:TEMP\zamap.exe help
& $env:TEMP\zamap.exe uninstall --dry-run
node --check internal/standalone/ui/app.js
node --check internal/standalone/ui/workbench.js
node scripts/test-standalone-ui.mjs
git diff --check
```

CLI 输出版本 `zamap 0.1.0-dev`、完整命令帮助与 `0 agent restore(s); dry-run=true; purge=false`。卸载冒烟使用独立的空数据路径，未写用户真实配置。全量测试通过后，对新增的订阅身份校验、历史双账本还原和 Profile 凭据保留执行了定向测试与 vet，均通过。

浏览器回归使用已安装的 Playwright 与 Chrome，设置 `PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH`，不新增运行依赖。结果：12 个视图、84 组视口检查（1440、1024、768、430、390、360、320px），17 次模拟写入、13 个接口、四种 Library 类型，所有写入携带 CSRF，零未捕获错误。额外验证像素网格覆盖后交换视图、焦点恢复、触控尺寸、旧响应丢弃、草稿与错误保留、重复提交保护、声音包络、键盘/静音和减少动态效果。

窄屏空态修正后，另以 320px 实际渲染验证两处本机资源空态完整位于视口内。桌面与窄屏截图及逐视图 DOM 几何保留为本地验收证据，不包含真实用户配置或凭据。

隔离的真实 standalone 实例接受了 Provider、模型、路由组、四种有效 Library 资产和 Memory 的管理请求；确认实际注册 103 个 Agent，七个快捷别名对应的完整 ID 均存在。没有调用上游模型或付费服务。

## 构建与清理

`scripts/build-zamap.ps1 -Version 0.1.0-product` 成功构建 Windows/macOS/Linux 的 amd64、arm64 六个目标，全部禁用 CGO。`sh scripts/build-zamap.sh 0.1.0-product windows/amd64` 实际构建通过，`bash -n` 语法检查通过。构建版本通过 `-X main.version=...` 注入。

构建 `dist/`、临时 `zamap.exe`、隔离服务进程与其 SQLite/WAL/主密钥、模拟 Agent 配置已清理。验收浏览器页已关闭；本地 `.orca/` 被忽略，不提交。

## 能力边界

- 订阅交付为默认关闭的框架，没有真实厂商账号抓取或内置订阅调用适配器；账号登记与 token 仅保存在进程内。
- 订阅入口同时验证系统 local Key 的真实 ID 与 loopback 来源；名为 `local` 的普通应用 Key 不能越权。账号刷新、撤销、冷却、每日窗口与并发单飞均有离线测试。
- 跨平台交付验证了交叉编译；没有宣称 Linux/macOS 或真实手机设备已完成手动体验测试。
- Web 远端同步和 OTLP 的页面写入由模拟接口回归验证，后端功能由现有离线套件覆盖；未接入真实云账号或付费 Provider。
- 仅推送到 `zamap` 的两个指定分支，不创建 PR、标签或 Release，不触碰 `origin`。
