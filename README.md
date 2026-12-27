<div align="center">

# 灵衍 · Linyan

面向个人的本地优先工作台与独立后台主脑。

</div>

> [!IMPORTANT]
> **永久免费与费用边界**：灵衍软件本身永久免费，无会员、付费版本或功能锁。任何第三方 API、云端算力或付费调用必须由用户显式授权服务商、结算主体与费用上限，默认仅在本机执行。

## 文档导航

- [分项目规划总览](./docs/projects/README.md)：`SP-01` ~ `SP-10` 模块边界、依赖图、里程碑路线与发布阻断项。
- [开发手册](./docs/handbook/README.md)：架构、数据契约、子系统不变量、API/CLI、前端、测试验收、部署运维与开发工作流。

## 第一阶段已实现模块

| 模块 | 路径 | 职责 |
|---|---|---|
| 核心模型与策略 | `internal/core`, `internal/policy` | 作用域隔离、更严边界优先合并、修订号失效、盲审只读授权 |
| 持久化与中文检索 | `internal/store` | 纯 Go SQLite + FTS5（含中文二元切词索引）、一致快照与遗忘墓碑 |
| 记忆（FluxMem） | `internal/memory` | 语义 / 情景 / 程序三层图谱、`GroundEdge` / `DistillEdge`、彻底遗忘 |
| 功法（Skills） | `internal/skills` | 兼容 `SKILL.md`，三阶段按需加载，默认禁用外部脚本 |
| 轻量学习排序 | `internal/learning` | 纯 Go CPU 线性排序器，区分质量修正与网络/权限/额度异常 |
| 宗门（Sect） | `internal/sect` | 权益证据状态、原子额度预留、未知余额诚实表达与安全降级 |
| 前台退让调度 | `internal/governor` | 观影/音频/滑动/会议保护、动态内存预留、控制指令始终放行 |
| 运行时与路由 | `internal/runtime`, `internal/routing` | 可替换适配器接口，拦截冒充本机的云端代理路径 |
| 单一调度与盲审 | `internal/scheduler` | 客户周报、分币精确报销核算、短片分镜准备、独立盲审与跨节点租约 |
| 传承（离线备份） | `internal/legacy` | 可加密的 `.linyan` 快照，包含本机附件，支持校验与幂等恢复 |
| 后台、CLI 与工作台 | `cmd/linyan-daemon`, `cmd/linyan`, `desktop/frontend` | 本机 HTTP/SSE 后台、离线 CLI 工具与 React + TypeScript 工作台 |

## 第三阶段（M3）增量模块（代码与契约已落地）

| 增量能力 | 路径 | 说明 |
|---|---|---|
| 策略历史回滚与 Ed25519 快照 | `internal/policy/history.go` | 只追加 `policy_history` 审计表、新增递增版本回滚与规范化 JSON 签名校验 |
| 宗门只读连接器与过期提醒 | `internal/sect/connector.go` | 显式授权 GET 只读权益抓取（未知余额保持 `nil`）与 `NeverAutoConsume` 过期提醒 |
| 受控 MCP 传输客户端 | `internal/mcp/client.go` | `stdio` / Streamable HTTP 客户端，默认禁用自启、强制二次审阅与幂等重试边界 |
| ACP 适配器与 TLS 租约心跳 | `internal/runtime/acp.go`, `internal/scheduler/cluster_http.go` | 严格本机校验、非回环/云代理拦截；Bearer + TLS 1.2+ 租约心跳、过期 Epoch `409` 与断连对账 |
| 原生信号桥接与本地推理探测 | `internal/governor/native_*.go`, `internal/device/local_llm.go`, `internal/device/bench_matrix.go` | 纯 Go macOS/Windows 粗粒度信号桥接、回环本地推理探测（拒绝 `:cloud`）、档位基准矩阵（真机指标保持 `real_device_pending`） |
| Wails 桌面壳骨架与虚拟滚动 | `desktop/wails/`, `desktop/frontend/src/components/VirtualList.tsx`, `LargeTextPreview.tsx` | `//go:build wails` 壳与托盘契约；长列表与大产物虚拟滚动（保持首页极简） |

> [!NOTE]
> M3 当前已完成纯 Go 核心实现、合约测试与前端构建验证；Wails 原生安装包构建（需 `wails` CLI）、8 GB / 16 GB 真机播放掉帧与 P95 输入延迟实测、真实外部 OAuth 权益连接器仍待真机/外部环境验收，仓库内不预填任何虚构实测数据。

## 第四阶段（M4）模块与隔离研究轨

| 模块 | 路径 | 说明 |
|---|---|---|
| 独立主机生命周期核心 | `internal/appliance` | 纯 Go 零 CGO 幂等首启、配对码 SHA-256 哈希与常时间校验、A/B 升级与健康探针失败自动回滚、只读 `.linyan` 预检 |
| 精简 Linux 独立主机原型 | `deploy/os` | 多阶段 `alpine:3.21` 镜像、`cloud-init`、加固 `systemd`（cgroup v2 限额）、`first-boot.sh`、`linyan-os-ctl.sh` 与 52 项纯 Bash 测试 |
| 隔离研究轨（SP-10） | `research` | Python 3.9+ 纯标准库离线路由基准（时间切分 + 近重复模板隔离）与 LoRA / Theta 协议声明（默认关闭，零主产品依赖） |

## 快速开始

### 启动后台与工作台

```bash
# 构建并启动本机后台（默认仅监听 127.0.0.1:41930）
cd desktop/frontend && npm ci && npm run build && cd ../..
go run ./cmd/linyan-daemon --seed-demo --static-dir desktop/frontend/dist
```

打开浏览器访问 `http://127.0.0.1:41930`。

### 在工作台配置本机能力

- **本机任务来源**。在「系统与评测」添加 Git 仓库或文件夹。在「主工作台」按任务选择来源，用于周报和其他本机任务。
- **推理模型**。在「系统与评测」选择离线、本机 Ollama／MLX 或外部 API。本机模式连接已运行的回环服务。外部 API 的密钥保存在 macOS 钥匙串，每次调用仍需在任务中确认服务、上传和费用上限。
- **传承**。从「传承附件」添加待备份的本机文件。在「传承」预览和恢复 `.linyan` 档案，恢复后可从附件清单将文件另存到指定目录。启用定期加密备份时，需要指定目录、间隔和口令，并由 macOS 钥匙串保存该口令。

### 使用命令行（CLI）

```bash
go run ./cmd/linyan status
go run ./cmd/linyan task list
go run ./cmd/linyan memory search --scope project:qinghe --q 风险

# 离线传承导出 / 预览 / 恢复（无需启动后台）
go run ./cmd/linyan --data-dir ~/.linyan legacy export --out ~/backup.linyan --passphrase "your-passphrase"
go run ./cmd/linyan legacy inspect --file ~/backup.linyan --passphrase "your-passphrase"
```

## 验证与测试

```bash
gofmt -l .
go vet ./...
go test -race ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...

cd desktop/frontend
npm run lint && npm run typecheck && npm run test && npm run build
```
