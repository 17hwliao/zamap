# 012 资源库指令资产与托管块

- **状态：** Accepted
- **日期：** 2026-11-21
- **范围：** S3.5i

## 背景

magpie 的 Library 允许用户写一次 instructions、MCP servers、skills 和 subagents，再按各 Agent 的格式写入。AgentMesh 已经有 Agent 配置适配和脱敏，但工作台没有共享指令资产。直接覆盖 Agent 指令文件会破坏用户已有内容，也会让“回滚”无法判断哪些内容是 AgentMesh 写的。

## 决策

1. **本轮只做 instruction。** MCP server、skill、subagent 的文件格式差异大，留到后续切片；不把未实现的能力写进页面。
2. **固定全局目标。** 只写四个已知文件：
   - Codex `~/.codex/AGENTS.md`
   - Claude Code `~/.claude/CLAUDE.md`
   - Gemini CLI `~/.gemini/GEMINI.md`
   - OpenCode `$XDG_CONFIG_HOME/opencode/AGENTS.md`，回退 `~/.config/opencode/AGENTS.md` 或平台配置目录
3. **托管块。** 每个资产写成 `<!-- agentmesh:begin <id> -->` 到 `<!-- agentmesh:end <id> -->` 的块。更新时只替换自己的块，其他文本保持不变。
4. **预览不写盘。** 预览返回 before/after 和局部差异；应用才写文件。
5. **写前备份、原子写。** 变更前把原文件保存到 `dataDir/library-backups/<agent>/`，再通过同目录临时文件加重命名写入。
6. **回滚只删自己的块。** 如果块内容被手工修改，默认返回 `library_block_modified`；只有显式 `force` 才删除。由 AgentMesh 创建、回滚后为空的文件会被删除。
7. **安全边界。** 拒绝符号链接、Windows junction/reparse point；拒绝内容中出现 AgentMesh 标记；单资产内容上限 64 KiB；资产名称唯一。
8. **不猜路径。** 目标目录不存在时标记为不可用，不自动创建 Agent 配置目录。

## 后果

- 优点：写入可逆、可预览、不会覆盖用户已有指令；与现有 Agent 配置适配边界一致。
- 限制：只支持全局 instruction；没有 MCP/skills/subagents；没有 per-project 文件；没有多人并发编辑和冲突合并。
