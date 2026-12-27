# 03 · 子系统开发指南

## 1. 策略与授权（`internal/policy`）

- 合并顺序固定从宽到严：`personal → space → project → task`。
- **安全/成本取更严**：`LocalOnly = a || b`、`AllowUpload/Paid/Download = a && b`、`BudgetCapCents = min(非负上限)`、`ForbiddenActions/Terms` 取并集。
- **偏好可覆盖**：任务级 `PreferOrder` 可覆盖项目偏好，但永远不能放松安全或预算边界。
- 每次用户中途改口（如「别发」）必须递增 `Task.Revision` 并调用 `InvalidatePendingActions`，使旧修订号的待办/预留动作立即失效。

## 2. FluxMem 记忆图谱（`internal/memory`）

- **硬过滤优先**：先限定授权 `scope` 并排除 `RevokedAt`、`SupersededBy`、过期与墓碑节点，再做词法检索和 `GroundEdge` / `DistillEdge` 展开。
- **显式晋升**：推断出的规则默认投递 `waiting_items`（`confirm_preference`），只有用户明确确认才写入 `confirmed=true` 的语义规则。
- **离线整理（`consolidation.go`）**：同作用域去重并建立 `SupersedesEdge`；计算 PEMS 风格稳定性分数时始终将**收敛度**与**留出有效性**分开；包含反例与潜在新权限的候选必须经过人工确认。
- **彻底遗忘**：删除源节点必须同步清理 `memory_fts`、关联边与衍生 `routing_feedback`，并写入 `memory_tombstones`。

## 3. 功法与 MCP 目录（`internal/skills`, `internal/mcp`）

- 功法与 MCP 分别管理：前者说明怎么做，后者提供受控动作；均不能因声明权限而自动获权。
- 发现新工具或技能时保持 `AutoStart: false` 与 `ScriptsDisabled: true`。
- 按步骤加载：先输出摘要，选中后才加载正文与该工具的完整 `InputSchema`，并记录字节节省。

## 4. 轻量排序器（`internal/learning`）

- 仅使用纯 Go CPU 线性打分；默认权重保守。
- **严格归因隔离**：`network_error`、`permission_denied`、`quota_exhausted` 只记日志，绝不降低候选偏好权重；只有 `accepted` 与 `quality_override` 参与评分更新。
- 尊重 `NoRecord: true`（「这次不记」），支持版本回滚与一键清空。

## 5. 宗门权益账本（`internal/sect`）

- `RemainingUnits == nil` 代表实时余额**未知**，不得在严格零追加支出模式下假设有余额。
- 并发任务共享同一 `QuotaPoolID` 时必须通过 `ReserveQuota` 在 SQLite 事务内原子预留，成功后 `CommitReservation`，取消则 `ReleaseReservation`。
- 始终校验 `BillingEntity`，禁止将公司任务自动计入个人抵扣池。

## 6. 前台退让与设备画像（`internal/governor`, `internal/device`）

- 多种前台活动叠加时逐项取最严保护条件。
- 可新增内存预算 = `max(0, FreeMemMiB - InFlightReservedMiB - ForegroundReserveMiB)`。
- **快速收缩，缓慢升档**：一旦检测到前台活动、温度升高或内存压力，并发档位立即归零。
- `WorkControl`（暂停/取消/状态/回执）绕过所有重任务限制，保证任何场景下即时响应。
- 设备画像严禁采集硬件序列号、MAC 地址或用户私有文件。

## 7. 独立盲审与防重放（`internal/scheduler`）

- 盲审输入构造时强制使用 `BuildReviewerGrant`（`Role: "reviewer"`、`HideAuthorClaims: true`），绝不传入作者结论与私有对话。
- 周报盲审拦截无发布回执的「已上线 / 已发布」及内部代号；报销盲审逐项核对文本金额与 `int64` 精确分币总额；CSV 盲审独立解析并返回最小反例。
- 外部提交超时后状态置为 `unknown`（`replayable=false`），重试前必须人工对账回执。

## 8. 传承离线加密档案（`internal/legacy`）

- 文件扩展名 `.linyan`，内部为确定性排序 ZIP + `manifest.json`（格式 `linyan.legacy v1.0`）。
- 提供口令时采用 AEAD 包装：8 字节魔数 `LINYAN1\x00` + 1 字节版本 `0x01` + 32 字节盐 + 24 字节 XChaCha20-Poly1305 nonce + 密文（header 作为 AAD）。
- 密钥派生使用 `Argon2id(time=2, memory=64 MiB, threads=2, keyLen=32)`。
- 解压读取器拦截路径穿越、符号链接、重复文件名与超过 128 MiB 解压预算；任何 1 字节篡改都在落库前被拒绝。
