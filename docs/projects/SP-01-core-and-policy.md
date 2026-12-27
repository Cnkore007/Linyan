# SP-01 核心契约与策略内核

## 范围与边界

定义不依赖任何聊天格式、模型供应商或 UI 框架的稳定领域对象，并强制执行作用域隔离与「更严边界优先」的授权裁决。网页、插件、模型总结和历史习惯均无权自行放宽授权。

## 负责路径

- `internal/core/types.go`
- `internal/policy/policy.go`
- `internal/policy/policy_test.go`

## 已完成基线（M1）

- `Scope` 层级（`personal` / `space` / `project` / `task`）与隔离匹配函数 `MatchesScope`。
- 稳定能力契约：`CapabilityRequest`、`ExecutionPlan`、`ExecutionReceipt`、`RouteDecision`。
- 核心记录类型：`Persona`、`Project`、`Policy`、`Task`、`Run`、`ContextGrant`、`Artifact`、`Evidence`、`Action`、`WaitingItem`、`MemoryNode`、`MemoryEdge`、`MemoryTombstone`、`NodeLease`。
- `ResolveEffectivePolicy`（更严边界优先，同时允许任务级 `PreferOrder` 覆盖偏好而不放宽安全约束）。
- `AuthorizeAction`（校验吊销、过期、修订号一致性、禁止动作、上传/付费/下载三权分立与预算上限）。
- `BuildReviewerGrant`（强制只读盲审、`HideAuthorClaims: true`）与 `CanReplayAction`（已提交/已完成/未知状态永不可重放）。

## 下一阶段任务（M3）

- 支持按用户/空间/项目策略变更历史审计查询与一键回滚上一策略版本。
- 为跨设备协同补充签名策略快照校验接口。

## 验收标准

- 子级策略试图放宽 `LocalOnly`、`AllowUpload`、`AllowPaidCall`、`BudgetCapCents` 时均被父级更严边界阻断。
- 任务修订号递增后，旧修订号的 `ContextGrant` 在执行前立即返回 `ErrStaleTaskRevision`。
- 盲审授权永远不包含 `send_email`、`publish`、`pay`、`write_artifact`、`merge`、`delete`。

## 非目标

- 不直接访问数据库、网络、模型 SDK 或前端状态。
