# SP-03 功法与 MCP 按步加载

## 范围与边界

将方法说明（`SKILL.md`）、外部动作接口（MCP 工具）与权限边界（`ContextGrant`）严格分离。统一检索，分别管理；发现插件绝不自动启动任意程序。

## 负责路径

- `internal/skills/`（`skills.go`, `builtin.go`, `skills_test.go`）
- `internal/mcp/`（`catalog.go`, `catalog_test.go`）

## 已完成基线（M1）

- 兼容 Agent Skills `SKILL.md` frontmatter + 正文解析。
- 内置 3 个可离线工作的功法：`weekly-report`（客户周报）、`expense-audit`（报销核算）、`short-video-plan`（短片分镜）。
- 三阶段渐进加载：`ListSummaries`（仅元数据）→ `Select`（硬过滤 + 关键词/反例/显式 `@` + 可选 CPU 排序器，允许 `none`）→ 仅在选中后加载完整正文，并精确统计相对全量注入节省的字节数。
- 支持信任本地 `--skills-dir` 目录加载，外部脚本默认禁用（`scripts_disabled = true`）。

## 当前阶段任务（M2）

- 建立可信 MCP 工具目录 `internal/mcp/catalog.go`：
  - 注册配置强制默认 `AutoStart: false`，拒绝未受信任来源自动发现。
  - 通过类 JSON-RPC `tools/list` 接口索引工具摘要并将完整 `InputSchema` 缓存在主机侧。
  - 按当前步骤作用域、`ContextGrant` 与有效策略过滤工具（如禁发策略下即使已发现 `send_email` 也绝不加载其参数表），精确汇报 `SummaryBytes`、`LoadedSchemaBytes` 与 `SavedSchemaBytes`。

## 下一阶段任务（M3）

- 实现受控 stdio / Streamable HTTP MCP 传输客户端，支持工具超时分类、错误重试边界与权限二次审阅。

## 验收标准

- 禁用技能即使被用户显式 `@` 也绝不被选中。
- 未授权工具（如无发送权限时的 `send_email`）不会进入步骤上下文。
- 相比全量注入，渐进加载显著减少摘要与参数表开销。

## 非目标

- 不建设开放插件市场，不因解析 `SKILL.md` 中的权限声明就自动授予权限。
