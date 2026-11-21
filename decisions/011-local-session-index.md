# 011 本机会话索引只读边界

- **状态：** Accepted
- **日期：** 2026-11-21
- **范围：** S3.5h

## 背景

magpie 的会话页展示每个 Agent 的会话、成本，并支持一键恢复。AgentMesh 已经能检测本机 Agent 并改写部分配置，但工作台没有会话视图。会话正文属于用户最敏感的数据，不能因为“做一个页面”就复制进 AgentMesh 的 SQLite。

## 决策

1. **只读索引，不复制正文。** 扫描 Codex、Claude Code、Gemini CLI、OpenCode 已经写在本机的会话存储；AgentMesh 的 `catalog.db` 不新增会话表。
2. **按需扫描，内存返回。** 不写缓存文件；每次打开页面或刷新时重新读取。
3. **最小字段。** 只返回标题、来源、项目路径、时间、轮次、Claude Code 的 usage 和恢复命令。正文、工具参数、思考内容不返回。
4. **标题先脱敏再展示。** 标题去除控制字符、折叠空白、截断到 120 个字符，并经过现有隐私规则把 API Key、私钥、JWT、邮箱、银行卡、身份证、手机号和密码赋值替换为 `***`。
5. **路径与数量上限。** 只接受绝对 HOME 下的已知子目录；拒绝符号链接、Windows junction/reparse point；限制文件数、单文件字节数和总扫描时间，超限返回 `partial=true`。
6. **Codex 不解析大 rollout。** 列表只读 `session_index.jsonl`；只有显式打开单个会话时才查找 rollout，并以 2 MiB 解压上限读取 `session_meta` 和 `turn_context`。
7. **恢复命令以本地已核对参数为准。** `codex resume <id>`、`claude --resume <id>`、`opencode --session <id>`；Gemini CLI 是项目内索引恢复，只给 `gemini --list-sessions` 提示。

## 后果

- 优点：零数据复制，隐私边界清晰；实现小，可以独立验收。
- 限制：Codex 列表没有 token 和费用；只有 Claude Code 的 usage 可汇总；各 Agent 的存储格式变化时需要更新解析器。
- 不做：跨会话正文搜索、成本估算、在页面内直接启动终端、会话与上游路由的绑定。
