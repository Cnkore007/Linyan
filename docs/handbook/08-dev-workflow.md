# 08 · 开发工作流与扩展清单

## 仓库红线与本地守卫

1. 克隆后执行 `bash scripts/setup-hooks.sh` 启用提交前自动检查（会自动调用 `python3 scripts/repo-guard.py --staged`）。
2. 发起 PR 或提交前可手动运行 `python3 scripts/repo-guard.py --all` 校验全部已跟踪文件与根级 Markdown 链接，并运行 `go test -race -count=1 -timeout 120s ./...` 验证无数据竞态。
3. 严禁提交密钥、令牌、`.env*`、代理配置目录、设计草稿/原型、数据库（`*.sqlite*`/`*.db*`）、离线备份（`*.linyan`）、压缩包、模型权重、编译产物或大于 `2 MiB` 的文件。
4. 严禁在已跟踪文件名中使用历史内部代号或 `*design*.md`，严禁在公开文档中引用被忽略的本地目录。
5. 严禁向 `main` 直接推送；使用特性分支 + PR（squash 或 rebase 保持线性历史），确保 `Repo Hygiene & Guard` 与 `CI Gate` 全绿。
6. GitHub Actions 必须固定到 40 位 commit SHA，默认权限 `contents: read`。

## 扩展检查清单

### 新增一个功法（`SKILL.md`）

- [ ] 具备清晰的 `name`、`description`、`triggers`、`anti_triggers` 与 `offline_capable`。
- [ ] 默认 `scripts_disabled: true`，不在说明文中隐含越权操作。
- [ ] 在 `internal/skills` 补充选中、反例排除与禁用态不召回的单元测试。

### 新增一个执行适配器（`internal/runtime`）

- [ ] 实现 `ExecutorAdapter` 全部接口方法，如实申报 `IsolationCaps` 与 `LocalityVerified`。
- [ ] 本机代理云端模型时必须返回 `LocalityVerified() == false`。
- [ ] 执行前校验 `LocalOnly`、`AllowUpload`、`AllowPaidCall`、`BudgetCapCents`。

### 新增一个 MCP 工具源（`internal/mcp`）

- [ ] 默认 `AutoStart: false`，仅允许 `Trusted: true` 的来源执行发现。
- [ ] 为每个工具明确申报 `RequiredGrants` 与 `ReadOnly`。
- [ ] 未授权工具不得在步骤上下文中暴露完整 `InputSchema`。

### 新增一个 HTTP API 端点（`internal/api`）

- [ ] 经由 `s.authMiddleware`（`internal/api/auth.go`）保护，远程模式未鉴权请求必须返回 `401`。
- [ ] 涉及状态修改时广播对应 SSE 事件（`update` 或 `governor`）。
- [ ] 补充单元测试并同步更新 `docs/handbook/04-api-and-cli.md`。
