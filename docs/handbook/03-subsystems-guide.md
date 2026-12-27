# 03 · 子系统开发指南

## 1. 策略与授权（`internal/policy`）

- 合并顺序固定从宽到严：`personal → space → project → task`。
- **安全/成本取更严**：`LocalOnly = a || b`、`AllowUpload/Paid/Download = a && b`、`BudgetCapCents = min(非负上限)`、`ForbiddenActions/Terms` 取并集。
- **偏好可覆盖**：任务级 `PreferOrder` 可覆盖项目偏好，但永远不能放松安全或预算边界。
- 每次用户中途改口（如「别发」）必须递增 `Task.Revision` 并调用 `InvalidatePendingActions`，使旧修订号的待办/预留动作立即失效。
- **不可变策略历史与回滚（`history.go`）**：`policy_history` 由 `UPDATE`/`DELETE` 触发器保证只追加；`ListPolicyHistory` 按版本排序并校验 SHA-256；`RollbackPolicy` 恢复目标配置为新递增版本并记录 `rollback_from_version` 与原因。
- **Ed25519 签名策略快照（`history.go`）**：`SignPolicySnapshot` / `SignPolicySnapshotWithTTL` / `VerifyPolicySnapshot` 对规范化 JSON 载荷签名，严格拒绝尾随字节、未知字段、过期快照、错误公钥与任何 1 字节篡改，并常时间比对 SHA-256 摘要。

## 2. FluxMem 记忆图谱（`internal/memory`）

- **硬过滤优先**：先限定授权 `scope` 并排除 `RevokedAt`、`SupersededBy`、过期与墓碑节点，再做词法检索和 `GroundEdge` / `DistillEdge` 展开。
- **显式晋升**：推断出的规则默认投递 `waiting_items`（`confirm_preference`），只有用户明确确认才写入 `confirmed=true` 的语义规则。
- **离线整理（`consolidation.go`）**：同作用域去重并建立 `SupersedesEdge`；计算 PEMS 风格稳定性分数时始终将**收敛度**与**留出有效性**分开；包含反例与潜在新权限的候选必须经过人工确认。
- **彻底遗忘**：删除源节点必须同步清理 `memory_fts`、关联边与衍生 `routing_feedback`，并写入 `memory_tombstones`。

## 3. 功法与 MCP 目录（`internal/skills`, `internal/mcp`）

- 功法与 MCP 分别管理：前者说明怎么做，后者提供受控动作；均不能因声明权限而自动获权。
- 发现新工具或技能时保持 `AutoStart: false` 与 `ScriptsDisabled: true`。
- 按步骤加载：先输出摘要，选中后才加载正文与该工具的完整 `InputSchema`，并记录字节节省。
- **受控传输客户端（`internal/mcp/client.go`）**：支持 `stdio` 与 Streamable HTTP/HTTPS JSON-RPC 2.0（`tools/list` 分页、`tools/call`、JSON/SSE 解析、`Mcp-Session-Id` 复用与响应大小上限）。
  - 强制 `AutoStart: false`，未显式设置 `ExplicitStartAllowed: true` 拒绝启动 `stdio` 子进程。
  - 每次 `tools/call` 前强制调用 fail-closed 的 `ReviewFunc`（未提供或拒绝则返回 `ErrReviewDenied`）。
  - 错误分类（`ClassifyError`）：区分 `ErrTimeout`、`ErrTransport`、`ErrUnauthorized`、`ErrReviewDenied`、`ErrToolExecution`、`ErrNonRetryableSideEffect`、`ErrStartNotAllowed`、`ErrProtocol`。
  - **严格重试边界**：仅当 `IdempotentReadOnly == true` 且为瞬时传输/超时错误时允许重试；有副作用或结果未知的已派发调用永不自动重试。
  - `SyncCatalog(ctx, cat, serverID)` 仅同步精简工具摘要，不向目录写入非必要的完整参数表。

## 4. 轻量排序器（`internal/learning`）

- 仅使用纯 Go CPU 线性打分；默认权重保守。
- **严格归因隔离**：`network_error`、`permission_denied`、`quota_exhausted` 只记日志，绝不降低候选偏好权重；只有 `accepted` 与 `quality_override` 参与评分更新。
- 尊重 `NoRecord: true`（「这次不记」），支持版本回滚与一键清空。

## 5. 宗门权益账本（`internal/sect`）

- `RemainingUnits == nil` 代表实时余额**未知**，不得在严格零追加支出模式下假设有余额。
- 并发任务共享同一 `QuotaPoolID` 时必须通过 `ReserveQuota` 在 SQLite 事务内原子预留，成功后 `CommitReservation`，取消则 `ReleaseReservation`。
- 始终校验 `BillingEntity`，禁止将公司任务自动计入个人抵扣池。
- **只读连接器与过期提醒（`internal/sect/connector.go`）**：
  - `ReadOnlyConnector` 接口严格只读（仅 `GET`，无任何购买/续费/写入方法）。
  - `HTTPReadOnlyConnector` 强制要求 `ExplicitlyAuthorized == true` 且非空 `SourceURL`；除单测回环 `127.0.0.1`/`localhost` 外强制 HTTPS，拒绝 URL 内嵌凭据及跨源/降级重定向。
  - 载荷缺失余额时保持 `RemainingUnits == nil` 并将证据状态降级为 `unknown`（严格区分显式 `0`）；`FindExpiringQuotas` 固定 `NeverAutoConsume: true`，绝不为了清空额度而主动消耗。

## 6. 前台退让与设备画像（`internal/governor`, `internal/device`）

- 多种前台活动叠加时逐项取最严保护条件。
- 可新增内存预算 = `max(0, FreeMemMiB - InFlightReservedMiB - ForegroundReserveMiB)`。
- **快速收缩，缓慢升档**：一旦检测到前台活动、温度升高或内存压力，并发档位立即归零。
- `WorkControl`（暂停/取消/状态/回执）绕过所有重任务限制，保证任何场景下即时响应。
- 设备画像严禁采集硬件序列号、MAC 地址或用户私有文件。
- **纯 Go 原生信号桥接（`internal/governor/native_*.go`）**：`CGO_ENABLED=0` 跨平台编译。macOS 通过带超时 `pmset`、`memory_pressure`、`ioreg` 读取粗粒度热状态、电源/低电量、内存压力与音频输出信号（无录屏、无窗口标题、无序列号、无私有文件）；Windows 通过纯 Go `syscall` 暴露 `EcoQoS` 与 `JobObjectCPULimit` 契约，不支持或被拒绝时诚实返回 `Applied: false` 与原因。
- **本地推理探测与档位矩阵（`internal/device/local_llm.go`, `bench_matrix.go`）**：`ProbeLocalRuntime` / `RunLocalLLMShortBench` 覆盖 `ollama` / `llama.cpp` / `mlx` 回环 API 形态，发送任何提示前强制拦截非回环地址、重定向与 `:cloud`/代理模型名；`BuildBaselineMatrix` 对 `8GB` / `16GB` / `24GB+` 档位中尚未在真机测得的 `frame_drop_rate` 与 `input_latency_p95_ms` 保持 `real_device_pending` 与空值，严禁虚构真机指标。

## 7. 独立盲审与防重放（`internal/scheduler`）

- 盲审输入构造时强制使用 `BuildReviewerGrant`（`Role: "reviewer"`、`HideAuthorClaims: true`），绝不传入作者结论与私有对话。
- 周报盲审拦截无发布回执的「已上线 / 已发布」及内部代号；报销盲审逐项核对文本金额与 `int64` 精确分币总额；CSV 盲审独立解析并返回最小反例。
- 外部提交超时后状态置为 `unknown`（`replayable=false`），重试前必须人工对账回执。
- **ACP 通用执行器适配器（`internal/runtime/acp.go`）**：实现 `ExecutorAdapter`，严格执行 `LocalityVerified()`（拦截非回环端点、`:cloud`/远端/代理模型名与重定向，零网络请求发出前阻断冒充本机），如实申报 `IsolationCaps()`；超时或传输中取消返回 `Status: "unknown"` 且不可重放。
- **受控 HTTP/TLS 租约心跳（`internal/scheduler/cluster_http.go`）**：封装 `MultiNodeCoordinator`，提供 `POST /cluster/leases/{acquire,heartbeat,complete,reconcile}`；强制共享 Bearer 令牌常时间校验（`crypto/subtle.ConstantTimeCompare`，空令牌 fail-closed 返回 `401`）；`TLSConfig` 强制 TLS 1.2+；过期 Epoch 与同 Epoch 已吊销租约（`lease_revoked`）返回 `409` 且绝不覆盖已确认回执；`ReconcileDisconnected` 将失联未确认项标记为 `unknown_needs_verification` 且不可重放。

## 8. 传承离线加密档案（`internal/legacy`）

- 文件扩展名 `.linyan`，内部为确定性排序 ZIP + `manifest.json`（格式 `linyan.legacy v1.0`）。
- 提供口令时采用 AEAD 包装：8 字节魔数 `LINYAN1\x00` + 1 字节版本 `0x01` + 32 字节盐 + 24 字节 XChaCha20-Poly1305 nonce + 密文（header 作为 AAD）。
- 密钥派生使用 `Argon2id(time=2, memory=64 MiB, threads=2, keyLen=32)`。
- 解压读取器拦截路径穿越、符号链接、重复文件名与超过 128 MiB 解压预算；任何 1 字节篡改都在落库前被拒绝。
