# SP-03 功法与 MCP 按步加载

## 范围与边界

将方法说明（`SKILL.md`）、外部动作接口（MCP 工具）与权限边界（`ContextGrant`）严格分离。统一检索，分别管理；发现插件绝不自动启动任意程序。

## 负责路径

- `internal/skills/`（`skills.go`, `builtin.go`, `skills_test.go`）
- `internal/mcp/`（`catalog.go`, `catalog_test.go`, `client.go`, `client_test.go`）

## 已完成基线（M1）

- 兼容 Agent Skills `SKILL.md` frontmatter + 正文解析。
- 内置 3 个可离线工作的功法：`weekly-report`（客户周报）、`expense-audit`（报销核算）、`short-video-plan`（短片分镜）。
- 三阶段渐进加载：`ListSummaries`（仅元数据）→ `Select`（硬过滤 + 关键词/反例/显式 `@` + 可选 CPU 排序器，允许 `none`）→ 仅在选中后加载完整正文，并精确统计相对全量注入节省的字节数。
- 支持信任本地 `--skills-dir` 目录加载，外部脚本默认禁用（`scripts_disabled = true`）。

## 已完成基线（M2 已落地）

- 建立可信 MCP 工具目录 `internal/mcp/catalog.go`：
  - 注册配置强制默认 `AutoStart: false`，拒绝未受信任来源自动发现。
  - 通过类 JSON-RPC `tools/list` 接口索引工具摘要并将完整 `InputSchema` 缓存在主机侧。
  - 按当前步骤作用域、`ContextGrant` 与有效策略过滤工具（如禁发策略下即使已发现 `send_email` 也绝不加载其参数表），精确汇报 `SummaryBytes`、`LoadedSchemaBytes` 与 `SavedSchemaBytes`。

## 已完成基线（M3 已落地）

- `internal/mcp/client.go` / `internal/mcp/client_test.go`：
  - 实现受控 `stdio` 与 Streamable HTTP/HTTPS JSON-RPC 2.0 客户端（支持 `tools/list` 游标分页、`tools/call`、JSON 与 SSE 响应解析、`Mcp-Session-Id` 会话复用及响应体上限）。
  - 强制默认 `AutoStart: false`，拒绝启动未显式置位 `ExplicitStartAllowed` 的 `stdio` 子进程。
  - 错误与超时分类（`ClassifyError` 与哨兵错误：`ErrTimeout`、`ErrTransport`、`ErrUnauthorized`、`ErrReviewDenied`、`ErrToolExecution`、`ErrNonRetryableSideEffect`、`ErrStartNotAllowed`、`ErrProtocol`）。
  - 严格重试边界：仅在 `IdempotentReadOnly == true` 时重试瞬时传输/超时错误；绝不重试有副作用或结果未知的已派发调用。
  - 每次 `tools/call` 前强制调用 fail-closed 权限二次审阅钩子（`ReviewFunc`）；`SyncCatalog(ctx, cat, serverID)` 仅向目录同步精简摘要。
  - 支持 `Close()` 与上下文取消清理 `stdio` 子进程和 HTTP 请求。

## 待外部联调项

- 接入真实外部受控 MCP 服务端（非测试替身）进行长会话断连、鉴权刷新与大参数表过滤验证。

## 验收标准

- 禁用技能即使被用户显式 `@` 也绝不被选中。
- 未授权工具（如无发送权限时的 `send_email`）不会进入步骤上下文。
- 相比全量注入，渐进加载显著减少摘要与参数表开销。

## 非目标

- 不建设开放插件市场，不因解析 `SKILL.md` 中的权限声明就自动授予权限。
