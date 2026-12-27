# SP-01 核心契约与策略内核

## 范围与边界

定义不依赖任何聊天格式、模型供应商或 UI 框架的稳定领域对象，并强制执行作用域隔离与「更严边界优先」的授权裁决。网页、插件、模型总结和历史习惯均无权自行放宽授权。

## 负责路径

- `internal/core/types.go`
- `internal/policy/policy.go`
- `internal/policy/policy_test.go`
- `internal/policy/history.go`
- `internal/policy/history_test.go`

## 已完成基线（M1）

- `Scope` 层级（`personal` / `space` / `project` / `task`）与隔离匹配函数 `MatchesScope`。
- 稳定能力契约：`CapabilityRequest`、`ExecutionPlan`、`ExecutionReceipt`、`RouteDecision`。
- 核心记录类型：`Persona`、`Project`、`Policy`、`Task`、`Run`、`ContextGrant`、`Artifact`、`Evidence`、`Action`、`WaitingItem`、`MemoryNode`、`MemoryEdge`、`MemoryTombstone`、`NodeLease`。
- `ResolveEffectivePolicy`（更严边界优先，同时允许任务级 `PreferOrder` 覆盖偏好而不放宽安全约束）。
- `AuthorizeAction`（校验吊销、过期、修订号一致性、禁止动作、上传/付费/下载三权分立与预算上限）。
- `BuildReviewerGrant`（强制只读盲审、`HideAuthorClaims: true`）与 `CanReplayAction`（已提交/已完成/未知状态永不可重放）。

## 已完成基线（M3 已落地）

- `internal/policy/history.go` / `internal/policy/history_test.go`：
  - 幂等创建 `policy_history` SQLite 表（`EnsureHistorySchema`），通过 append-only `UPDATE`/`DELETE` 触发器保护审计记录不可篡改。
  - 提供 `RecordPolicyVersion`、`ListPolicyHistory`（按版本排序并校验 SHA-256 摘要）与 `RollbackPolicy`（恢复目标版本配置为**新增递增版本号**并记录 `rollback_from_version` 与原因，永不擦除历史）。
  - 提供基于标准库 `crypto/ed25519` 的签名策略快照 API：`SignPolicySnapshot`、`SignPolicySnapshotWithTTL` 与 `VerifyPolicySnapshot`（规范化 JSON 载荷、严格解码拒收尾随字节/未知字段、常时间 SHA-256 校验、`IssuedAt`/`ExpiresAt` 过期检查及 1 字节篡改拦截）。

## 待联调与验收项

- 策略历史查询与回滚已接入 `GET /api/policy/history`、`POST /api/policy/rollback`（`internal/api/phase3.go`）、CLI（`policy history|rollback`）与 `SystemView.tsx`；跨设备协同下的签名策略快照轮换与吊销流程待多节点联调验收。

## 验收标准

- 子级策略试图放宽 `LocalOnly`、`AllowUpload`、`AllowPaidCall`、`BudgetCapCents` 时均被父级更严边界阻断。
- 任务修订号递增后，旧修订号的 `ContextGrant` 在执行前立即返回 `ErrStaleTaskRevision`。
- 盲审授权永远不包含 `send_email`、`publish`、`pay`、`write_artifact`、`merge`、`delete`。

## 非目标

- 不直接访问数据库、网络、模型 SDK 或前端状态。
