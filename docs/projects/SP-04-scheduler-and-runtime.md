# SP-04 单一调度器、运行时与独立盲审

## 范围与边界

所有任务（单任务与协作拆分）均经过单一 Go 调度器执行。适配器可替换，执行器不得冒充隔离或本机运行。独立验收在首次判定前隐藏作者自述与过程记录。

## 负责路径

- `internal/runtime/`（`adapter.go`, `openai_compat.go`）
- `internal/routing/`（`router.go`, `router_test.go`）
- `internal/scheduler/`（`scheduler.go`, `workflows.go`, `verifier.go`, `csv_verifier.go`, `multinode.go` 及测试）

## 已完成基线（M1）

- 可替换 `ExecutorAdapter` 契约与 `IsolationCaps` 能力申报。
- `OpenAICompatibleAdapter` 严格校验 `LocalityVerified()`：拦截 Ollama 等本机地址代理至云模型（如 `:cloud`）冒充仅本机执行。
- 统一路由器优先将确定性任务（如分币报销核算）派给本机确定性引擎，并记录全部被排除候选原因。
- 内置三大离线工作流：客户周报（合并去重、屏蔽内部代号、无发布回执标注待确认）、报销核算（`int64` 整数分零浮点误差）、15 秒三镜短片准备（接入宗门权益核对）。
- 独立盲审校验器 `RunBlindVerification`、修订号作废待办动作、超时进入 `unknown` 禁重放、`MultiNodeCoordinator` Epoch 租约防过期节点覆盖。

## 当前阶段任务（M2）

- 实现 `VerifyCSVRoundTrip`（`encoding/csv` 独立读回比对中文、引号、换行与空值，失败输出最小反例 `(row, col, expected, got)`）。
- 实现 `PlanSwarmExecution`：区分「并行（接口冻结 + 独立工作副本）」与「隔离盲审（必须满足全部 `IsolationCaps`）」，worktree 本身不等于权限隔离。

## 下一阶段任务（M3）

- 接入 Agent Client Protocol（ACP）通用执行器适配器。
- 在独立节点间增加受控 HTTP/TLS 租约心跳与断连自动对账。

## 验收标准

- 冒充本机的云端代理路径在发起网络请求前被排除。
- 作者声称「全部已通过」但缺发布回执或 CSV 换行读回不一致时，盲审仍返回 `fail` 并阻断完成态。
- 过期 Epoch 的重连节点无法覆盖已确认回执。

## 非目标

- 不提供「选择阵型」的用户配置界面，不强停用户自行启动的外部服务。
