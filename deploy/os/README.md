# 灵衍 · Linyan 精简 Linux 独立主机镜像原型（SP-09 / M4）

本目录提供 **灵衍 · Linyan** 的精简 Linux 独立主机（Standalone Appliance）部署原型，覆盖首启引导、局域网配对、A/B 原子回滚升级与离线 `.linyan` 传承包恢复预检。

> **永久免费承诺**：灵衍 · Linyan 软件本身在所有部署形态下（个人本机、家庭独立主机、自托管云主机）均永久免费，无会员、无付费版本、无功能锁。任何第三方 API、云端算力或付费调用都必须由用户显式授权服务商、结算主体与费用上限，默认仅在本机执行。

## 架构概览

```mermaid
flowchart LR
    User["局域网设备 / 浏览器"] -->|"配对码换取 ly_dev_* 令牌"| API["linyan-daemon (:41930)"]
    API -->|"默认仅监听 127.0.0.1"| Net["防火墙 / Tailscale / WireGuard"]
    API -->|"单写者模式"| DB["/var/lib/linyan/data/linyan.sqlite"]
    Sys["systemd / cgroup v2"] -->|"MemoryMax=1G / CPUQuota=100%"| API
    Ctl["linyan-os-ctl.sh"] -->|"原子切换符号链接"| Cur["/var/lib/linyan/current"]
    Cur --> SlotA["slots/slot-a"]
    Cur --> SlotB["slots/slot-b"]
    Ctl -->|"升级前标记与离线预检"| Bak["/var/lib/linyan/backups"]
```

### 核心设计原则

1. **精简 Alpine Linux 基础镜像**：使用 `alpine:3.21` 作为运行时底座，内含纯 Go `CGO_ENABLED=0` 编译的 `linyan-daemon` 与 `linyan` CLI，以及预构建的 `desktop/frontend/dist` 静态工作台，以非 root 用户 `linyan`（UID `10001`）运行。
2. **单写者 SQLite 持久卷**：个人空间所有数据统一保存在 `/var/lib/linyan/data/linyan.sqlite`。严禁跨网络挂载同一 SQLite 文件或多实例并发写入同一数据目录。
3. **默认回环与局域网配对**：默认仅监听 `127.0.0.1:41930`，严禁匿名向公网开放管理端。首启脚本通过 CSPRNG 生成一次性配对码（写入 `0600` 权限的 `state/pairing.code`），状态文件 `state/appliance-state.json` 仅保存配对码的 SHA-256 哈希，不保存明文配对码。
4. **A/B 槽位可回滚升级**：维护 `slots/slot-a` 与 `slots/slot-b` 两个二进制槽位，通过原子替换相对符号链接 `current` 完成切换。升级前写入 `backups/` 预升级标记并可选校验 SHA-256；切换后探测 `/api/health`，一旦失败立即**自动回滚**至上一个健康槽位。
5. **离线 `.linyan` 传承恢复**：`linyan-os-ctl.sh restore-check --archive <path.linyan>` 在不改动在线数据库的前提下执行只读预检，并可调用离线的 `linyan legacy inspect` 确认归档完整性与暂停/重鉴权状态。
6. **cgroup v2 资源限额**：`systemd/linyan-appliance.service` 默认配置 `MemoryHigh=768M`、`MemoryMax=1G`、`CPUQuota=100%`，并启用 `NoNewPrivileges=true`、`PrivateTmp=true`、`ProtectSystem=strict`、`ProtectHome=true`、`ReadWritePaths=/var/lib/linyan` 加固。

## 目录结构

| 文件 | 用途 |
|---|---|
| `Dockerfile.appliance` | 多阶段 Alpine Linux 独立主机镜像（`linyan-daemon`、`linyan`、Web 工作台、健康检查、非 root） |
| `cloud-init/user-data.yaml` | 声明式首启 `cloud-init` 模板（无硬编码口令/令牌、非 root `linyan` 用户、局域网防火墙规则） |
| `systemd/linyan-appliance.service` | 加固后的 `systemd` 服务单元（cgroup v2 限额与最小权限隔离） |
| `first-boot.sh` | 幂等首启初始化脚本（目录创建、CSPRNG 配对码 `0600` 文件、仅哈希写入状态 JSON） |
| `linyan-os-ctl.sh` | A/B 升级与回滚管理 CLI（`init`、`status`、`upgrade`、`rollback`、`restore-check`） |
| `test-appliance.sh` | 纯 Bash 自动化测试套件（可在 macOS 与 Linux 上无 Docker、无 root 运行） |

## 快速使用

### 1. 构建并运行独立主机容器

```bash
docker build -f deploy/os/Dockerfile.appliance -t linyan-appliance:local .

# 默认回环模式 + 显式 cgroup 资源限额
docker run -d --name linyan-appliance \
  --memory=1g --memory-reservation=768m --cpus=1.0 \
  -p 127.0.0.1:41930:41930 \
  -v linyan-appliance-data:/var/lib/linyan \
  linyan-appliance:local
```

> 如需在受控局域网中配对访问，请优先结合 Tailscale / WireGuard / TLS 反向代理，再显式开启 `--allow-remote` 并传入从 `state/pairing.code` 读取的一次性配对码，切勿将未加密管理端口直接暴露到公网。

### 2. 首启初始化与状态查询

```bash
./deploy/os/first-boot.sh --root /var/lib/linyan
./deploy/os/linyan-os-ctl.sh --root /var/lib/linyan status
```

`first-boot.sh` 具备幂等性：重复执行不会覆盖已有 `state/appliance-state.json`，也不会重新生成一次性配对码。

### 3. A/B 升级、自动回滚与手动回滚

```bash
# 带 SHA-256 与健康检查的 A/B 升级（探针失败会自动回滚到旧槽位）
./deploy/os/linyan-os-ctl.sh --root /var/lib/linyan upgrade \
  --version 0.2.0 \
  --binary /path/to/linyan-daemon \
  --expect-sha256 <sha256_hex> \
  --health-url http://127.0.0.1:41930/api/health

# 手动回滚至上一个槽位
./deploy/os/linyan-os-ctl.sh --root /var/lib/linyan rollback --reason "operator check"
```

### 4. 离线 `.linyan` 传承包预检

```bash
./deploy/os/linyan-os-ctl.sh --root /var/lib/linyan restore-check \
  --archive /path/to/backup.linyan
```

预检不会修改 `/var/lib/linyan/data/linyan.sqlite`。确认归档无误后，再停止写入服务并执行 `linyan --data-dir /var/lib/linyan/data legacy restore --file /path/to/backup.linyan`。

### 5. 运行本地测试（无需 Docker 与 root）

```bash
bash -n deploy/os/*.sh
bash deploy/os/test-appliance.sh
```

## 当前原型边界与后续演进

本目录当前是 M4 阶段的精简独立主机原型模板，已验证首启幂等性、配对码安全落盘、A/B 原子切换与失败自动回滚逻辑；以下能力留待后续里程碑推进：

- 面向具体硬件型号的完整可烧录系统镜像与只读根分区（`dm-verity` / UEFI 安全启动）。
- 签名后的远程 OTA 更新包校验与分发通道。
- 真机断电恢复与不同内存档位下的长期常驻压测。
