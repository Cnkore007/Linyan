# 07 · 部署与运维指南

## 三种部署形态

| 形态 | 主脑与 SQLite 位置 | 日常电脑休眠后 | 适用说明 |
|---|---|---|---|
| **单机本机** | 个人电脑 `~/.linyan` | 任务暂停，唤醒后先对账 | 默认模式，仅监听 `127.0.0.1:41930` |
| **家庭独立主机** | 常开 Linux 迷你主机 / Mac mini / NAS | 主机获准任务继续，本机专属步骤等待 | 推荐长期托管个人记忆，独立限额 |
| **云端独立主机** | 自托管容器或虚拟机持久卷 | 获准远端任务继续 | 仅存放明确允许上云的数据，必须开启配对鉴权 |

## 使用 Docker 部署（`deploy/Dockerfile`）

```bash
# 构建镜像
docker build -f deploy/Dockerfile -t linyan-daemon:local .

# 运行（显式设置 cgroup 内存与 CPU 限额，并强制启用配对码）
docker run -d --name linyan \
  --memory=1g --cpus=1.0 \
  -p 127.0.0.1:41930:41930 \
  -v "$HOME/.linyan-server:/data" \
  linyan-daemon:local \
  --addr 0.0.0.0:41930 --data-dir /data --static-dir /app/web \
  --allow-remote --pairing-code "change-this-one-time-code"
```

> [!CAUTION]
> 切勿直接将未加密 HTTP 端口匿名暴露到公网。远程接入应配合 Tailscale / WireGuard / TLS 反向代理，并立即完成设备配对后吊销不再使用的设备令牌。

## 使用 systemd 部署（`deploy/systemd/linyan-daemon.service`）

服务模板默认启用 cgroup v2 资源保护（`MemoryHigh=768M`、`MemoryMax=1G`、`CPUQuota=100%`）以及 `NoNewPrivileges=true`、`ProtectSystem=strict` 等最小权限加固。

## 集群租约心跳与无头部署说明

- **受控 HTTP/TLS 租约心跳（`internal/scheduler/cluster_http.go`）**：在 `linyan-daemon` 启动时传入 `--cluster-token <强随机令牌>` 即可按需挂载 `/cluster/leases/*`（未传则不暴露路由，常时间 Bearer 校验，空令牌 fail-closed 返回 `401`）；跨机部署建议通过 `TLSConfig` 或反向代理强制 TLS 1.2+（或 mTLS）。失联后执行断连对账时，未知状态操作不会被自动重放。
- **Wails 桌面壳为可选组件**：无头独立主机、Docker 与 CLI 运维场景不依赖 `wails` CLI 或系统 WebView，保持 `CGO_ENABLED=0` 零额外依赖构建。

## 精简 Linux 独立主机镜像原型（`deploy/os/`，M4）

面向家庭常开迷你主机或专用 Linux 设备的独立主机原型见 [deploy/os/README.md](../../deploy/os/README.md)，配套纯 Go 零 CGO 生命周期核心位于 `internal/appliance/`：

- **容器与系统配置**：`deploy/os/Dockerfile.appliance`（多阶段 `alpine:3.21` 非 root 镜像、`/api/health` 健康检查与 `/var/lib/linyan` 持久卷）、`deploy/os/cloud-init/user-data.yaml`（无硬编码口令的声明式首启与局域网受控防火墙）及 `deploy/os/systemd/linyan-appliance.service`（cgroup v2 `MemoryHigh=768M` / `MemoryMax=1G` / `CPUQuota=100%`）。
- **首启与局域网配对**：`deploy/os/first-boot.sh` 幂等创建数据与槽位目录，使用 CSPRNG 生成一次性配对码写入 `0600` 的 `state/pairing.code`，状态 JSON 仅保存 SHA-256 哈希；默认回环监听，局域网访问须显式授权配对并建议配合 Tailscale / WireGuard / TLS 反代。
- **A/B 原子切换与自动回滚**：通过 `deploy/os/linyan-os-ctl.sh` 执行 `init`、`status`、`upgrade --version <v> --binary <path> [--expect-sha256 <hex>] [--health-url <url>]` 与 `rollback`；健康探针失败时自动回滚至上一槽位并恢复被暂存槽位。
- **离线传承预检**：`deploy/os/linyan-os-ctl.sh restore-check --archive <path.linyan>` 在不改动在线 SQLite 的前提下执行只读校验与 `linyan legacy inspect`。

## 跨主机迁移与回滚手册

1. 在旧主机暂停任务并检查是否存在 `unknown` 回执。
2. 离线导出加密传承包：`linyan --data-dir <旧目录> legacy export --out backup.linyan --passphrase "..."`。
3. 在新主机先预览校验：`linyan legacy inspect --file backup.linyan --passphrase "..."`。
4. 恢复到新主机独立数据目录：`linyan --data-dir <新目录> legacy restore --file backup.linyan --passphrase "..."`。
5. 核对数据与回执后，再逐步恢复需要运行的定时任务与外部授权；旧主机失联时先撤销其设备与云端凭据。
