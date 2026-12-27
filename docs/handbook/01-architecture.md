# 01 · 架构与进程边界

## 整体架构

灵衍采用 **「无头 Go 主脑后台 + 可替换执行适配器 + 可选前端工作台」** 的混合架构。核心数据、策略裁决、任务队列与离线传承完全不依赖图形界面、Python 环境、Ollama 或任何特定语言模型。

```mermaid
flowchart TD
  UI["React + TypeScript 工作台 / CLI / Wails 壳骨架"]
  API["本机 HTTP/SSE API（远程需设备配对鉴权）"]
  DAEMON["Go 主脑 daemon（单写者）"]
  CORE["core / policy：作用域与更严边界优先"]
  MEM["store / memory：SQLite + 中文 FTS5 + FluxMem"]
  SKILL["skills / mcp：三阶段渐进加载"]
  SECT["sect：权益证据与原子额度预留"]
  GOV["governor / device：退让保护与能力画像"]
  SCHED["scheduler / routing：单一调度与独立盲审"]
  LEGACY["legacy：AEAD 离线加密传承"]

  UI --> API --> DAEMON
  DAEMON --> CORE
  DAEMON --> MEM
  DAEMON --> SKILL
  DAEMON --> SECT
  DAEMON --> GOV
  DAEMON --> SCHED
  DAEMON --> LEGACY
```

## 进程职责边界

1. **主脑后台（`cmd/linyan-daemon`）**：持久化任务状态、修订号、策略、回执、记忆与配对设备；启动时自动对账中断的任务与 `unknown` 状态操作。
2. **命令行工具（`cmd/linyan`）**：通过 HTTP 调用后台；其中 `legacy`（导出/预览/恢复）直接操作本地 SQLite 目录，无后台、无网络也能执行。
3. **前端工作台（`desktop/frontend`）**：纯视图与交互层，通过 `/api/*` 和 `/api/events`（SSE）与后台通信，不重复启动后台或直接操作数据库。
4. **可选执行器（`internal/runtime`）**：仅承担单次执行尝试（`Run`）。任务目标、产物与授权始终归主脑所有；切换执行器只传交接单，不拷贝整段对话历史。
5. **单写者约束**：每个个人空间同一时间只允许一个活动 Go 主脑写入本地 SQLite 卷。严禁跨网络挂载并直接打开同一数据库文件。

## M3 增量模块分层（代码与契约已落地）

| 层级 / 路径 | 职责与边界 |
|---|---|
| `internal/policy/history.go` | 只追加 `policy_history` 审计表、新增递增版本回滚与 Ed25519 规范化 JSON 签名策略快照 |
| `internal/sect/connector.go` | 显式授权 GET 只读权益抓取（未知余额保持 `nil`）与 `NeverAutoConsume` 快过期提醒 |
| `internal/mcp/client.go` | 受控 `stdio` / Streamable HTTP JSON-RPC 2.0 客户端（默认禁用自启、强制二次审阅、幂等重试边界） |
| `internal/runtime/acp.go` | Agent Client Protocol（ACP）适配器，执行 `LocalityVerified()` 并拦截云端代理冒充本机 |
| `internal/scheduler/cluster_http.go` | 受控 HTTP/TLS 1.2+ 租约心跳与断连对账（Bearer 常时间校验、过期 Epoch 与吊销租约返回 `409`） |
| `internal/governor/native_*.go` | 纯 Go macOS / Windows 粗粒度原生信号桥接（零 CGO、零硬件序列号、零录屏） |
| `internal/device/local_llm.go`, `bench_matrix.go` | 回环本地推理（Ollama / llama.cpp / MLX）探测与档位基准对照矩阵（真机未测项保持 `real_device_pending`） |
| `internal/api/phase3.go` | 挂载 6 个受 `s.authMiddleware` 保护的 M3 REST 路由 |
| `desktop/wails/` | `//go:build wails` 桌面壳封装与纯标准库托盘/快捷键契约（原生打包需 `wails` CLI） |

## 不依赖聊天格式的能力契约

核心模块间通过以下三个稳定结构体通信（见 `internal/core/types.go`）：

| 对象 | 关键字段 | 设计意图 |
|---|---|---|
| `CapabilityRequest` | `Operation`, `TaskID`, `TaskRevision`, `Scope`, `LocalOnly`, `AllowUpload`, `AllowPaidCall`, `BudgetCapCents`, `Deterministic` | 统一承接来自对话、表单、CLI 或定时事件的任务 |
| `ExecutionPlan` | `EngineID`, `ExecutionLocation`, `EstimatedMemMiB`, `CostUpperCents`, `Decision` | 路由阶段明确「为什么选它、可能扣哪里、排除了谁」 |
| `ExecutionReceipt` | `Status`, `ArtifactContent`, `Sources`, `CommittedActions`, `CostCents`, `ContextStats` | 后续步骤不依赖解析模型自然语言来判断是否成功 |
