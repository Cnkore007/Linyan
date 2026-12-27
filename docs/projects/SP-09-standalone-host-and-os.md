# SP-09 独立主机、设备配对与系统镜像

## 范围与边界

同一套无头 Go 后台既可随桌面本机运行（默认仅监听 `127.0.0.1`），也可部署在家庭迷你主机或自托管云主机中。单个人空间同时只允许一个活动写入主脑，严禁匿名开放管理端到公网。

## 负责路径

- `internal/api/`（`server.go`, `auth.go`, `phase2.go`, `phase3.go`, `server_test.go`, `auth_test.go`, `phase3_test.go`）
- `internal/appliance/`（`appliance.go`, `upgrade.go`, `appliance_test.go`）
- `cmd/linyan-daemon/main.go`
- `cmd/linyan/main.go`
- `deploy/`（`Dockerfile`, `systemd/linyan-daemon.service`）
- `deploy/os/`（`README.md`, `Dockerfile.appliance`, `cloud-init/user-data.yaml`, `systemd/linyan-appliance.service`, `first-boot.sh`, `linyan-os-ctl.sh`, `test-appliance.sh`）

## 已完成基线（M1）

- 无头 Go HTTP/SSE 服务（默认 `127.0.0.1:41930`），启动时执行中断任务对账。
- CLI 工具覆盖 `status`、`seed`、`task`、`memory`、`skill`、`sect`、`governor` 与完全离线的 `legacy`。

## 已完成基线（M2）

- 实现设备配对鉴权中间件 `internal/api/auth.go`：
  - `--allow-remote` 默认为 `false`；未启用时拒绝绑定非回环地址。
  - 启用远程访问时强制要求 `--pairing-code`，配对后仅保存 `ly_dev_*` 令牌的 SHA-256 哈希到 `paired_devices` 表，支持随时吊销。
- 补齐 M2 API（`/api/device`、`/api/device/bench`、`/api/mcp/tools`、`/api/mcp/select`、`/api/memory/consolidate`、`/api/eval/cases`、`/api/eval/run`、`/api/devices/*`）及 CLI 子命令（`device`、`mcp`、`eval`、`memory consolidate`）。
- 提供 `deploy/Dockerfile`（多阶段非 root 构建）与 `deploy/systemd/linyan-daemon.service`（cgroup v2 内存/CPU 限额）。

## 已完成基线（M3 路由与 CLI 已落地）

- `internal/api/phase3.go` / `internal/api/phase3_test.go`（全部注册在受 `s.authMiddleware` 保护的 `s.mux` 下）：
  - `GET /api/policy/history`、`POST /api/policy/rollback`（策略不可变历史查询与新增递增版本回滚，广播 `policy_rolled_back`）。
  - `GET /api/sect/expiring`（快过期额度提醒，`never_auto_consume: true`）。
  - `GET /api/governor/native`（粗粒度原生信号快照）。
  - `GET /api/device/baseline`（`8GB`/`16GB`/`24GB+` 档位基准对照矩阵，真机未测项保持 `real_device_pending`）。
  - `POST /api/device/local-llm/probe`（回环本地推理探测，拦截非回环与 `:cloud`/代理模型）。
- `cmd/linyan/main.go`：新增 `policy history|rollback`、`sect expiring`、`device baseline|probe-local` 子命令（三平台 `CGO_ENABLED=0` 构建通过）。

## 已完成基线（M4 独立主机原型与生命周期核心已落地）

- **纯 Go 零 CGO 生命周期核心（`internal/appliance/`）**：
  - `appliance.go`：幂等首启初始化 `InitFirstBoot`（默认监听 `127.0.0.1:41930`，未显式开启局域网配对时拒绝非回环地址），生成一次性 `ly_pair_*` 配对码并仅以 SHA-256 哈希 + `0600` 原子写入 `appliance_state.json`，提供基于 `crypto/subtle.ConstantTimeCompare` 的常时间校验。
  - `upgrade.go`：`ApplyUpgrade`（校验制品与可选 SHA-256、升级前备份 fail-closed、非活动槽位 `a`/`b` 原子切换与健康探针失败自动回滚）、`Rollback` 手动回滚，以及复用 `internal/legacy.Inspect` 的只读离线 `.linyan` 迁移预检 `CheckOfflineMigrationReadiness`。
  - `appliance_test.go`：6 组单元测试通过 `-race` 及三平台 `CGO_ENABLED=0` 构建。
- **精简 Alpine Linux 独立主机原型（`deploy/os/`）**：
  - `Dockerfile.appliance`：多阶段 `alpine:3.21` 镜像，打包 `CGO_ENABLED=0` 的 `linyan-daemon` / `linyan` 与 `desktop/frontend/dist`，非 root 用户 `linyan`（UID `10001`）与 `/api/health` 健康检查。
  - `cloud-init/user-data.yaml` 与 `systemd/linyan-appliance.service`：无硬编码凭证的首启模板、RFC1918 局域网受控规则、cgroup v2 限额（`MemoryHigh=768M` / `MemoryMax=1G` / `CPUQuota=100%`）与最小权限加固。
  - `first-boot.sh`、`linyan-os-ctl.sh` 与 `test-appliance.sh`：幂等首启、原子符号链接 A/B 升级/自动回滚、只读 `restore-check` 及 52 项无 Docker/无 root 纯 Bash 测试。

## 后续演进

- 面向具体硬件型号的完整可烧录系统镜像与只读根分区（`dm-verity` / UEFI 安全启动）。
- 签名后的远程 OTA 更新包校验与分发通道。
- 真机断电恢复与多档内存长期常驻压测。

## 验收标准

- 不带 `--allow-remote` 试图监听 `0.0.0.0:41930` 时进程必须拒绝启动并返回非零退出码。
- 开启远程模式后，未携带合法令牌的受保护 API 请求返回 HTTP `401`；吊销后立即失效。

## 非目标

- 首版不支持多主 SQLite 实时同步或跨网络直接打开同一数据库文件。
