# 灵衍 · Linyan 分项目规划总览

> [!IMPORTANT]
> **永久免费承诺**：灵衍所有子项目（含单机桌面、独立主机与系统镜像）均面向所有人提供同一套功能，不设会员、付费版本、记忆/技能数量锁或平台抽成。任何第三方 API、订阅、算力与存储费用必须显式标明服务商、结算主体与费用上限，未经许可不启用。

本目录将灵衍的完整架构拆分为 **10 个职责清晰、可独立验收的子项目（`SP-01` ~ `SP-10`）**，按 **M1 → M2 → M3 → M4** 四个里程碑渐进推进。

## 子项目清单

| 编号 | 子项目 | 负责路径 | 当前状态 | 目标里程碑 | 验收门槛 |
|---|---|---|---|---|---|
| [SP-01](./SP-01-core-and-policy.md) | 核心契约与策略内核 | `internal/core`, `internal/policy` | M3 代码与契约已落地 | M1 / M3 | 更严边界优先、修订号失效、盲审只读授权、不可变策略历史与 Ed25519 快照 |
| [SP-02](./SP-02-fluxmem-and-learning.md) | FluxMem 记忆图谱与轻量学习 | `internal/store`, `internal/memory`, `internal/learning` | M2 已落地 | M1 / M2 | 范围硬过滤、彻底遗忘、离线整理与 PEMS 稳定性分离 |
| [SP-03](./SP-03-skills-and-mcp.md) | 功法与 MCP 按步加载 | `internal/skills`, `internal/mcp` | M3 代码与契约已落地（待真实外部服务联调） | M1 / M2 / M3 | 三阶段渐进加载、禁用态生效、可信工具目录过滤、受控 stdio/HTTP 客户端 |
| [SP-04](./SP-04-scheduler-and-runtime.md) | 单一调度器、运行时与独立盲审 | `internal/runtime`, `internal/routing`, `internal/scheduler` | M3 代码与契约已落地（待多机真机联调） | M1 / M2 / M3 | 阻断云代理冒充本机、CSV 盲审最小反例、防重放回执、ACP 与 TLS 租约心跳 |
| [SP-05](./SP-05-sect-entitlements.md) | 宗门权益与费用边界目录 | `internal/sect` | M3 代码与契约已落地（待官方 OAuth 实接） | M1 / M3 | 未知余额诚实表达、原子额度预留、主体隔离、只读连接器与过期提醒 |
| [SP-06](./SP-06-governor-and-device.md) | 前台退让调度与设备能力发现 | `internal/governor`, `internal/device` | M3 本机 16GB 真机验收已完成 | M1 / M2 / M3 | 媒体保护滞回、无序列号粗粒度画像、原生信号桥接、本地推理探测 |
| [SP-07](./SP-07-legacy-backup.md) | 传承离线加密备份与迁移 | `internal/legacy` | M2 已落地 | M1 / M2 / M3 | AEAD 认证加密、墓碑防复活、含 `evaluation/cases.json` |
| [SP-08](./SP-08-workbench-and-desktop.md) | 工作台界面与原生桌面壳 | `desktop/frontend`, `desktop/wails`, `desktop/app` | M3 macOS 原生 `.app` 打包已验证 | M1 / M2 / M3 | 克制单入口、展开式多窗格、Wails 桌面适配、虚拟滚动 |
| [SP-09](./SP-09-standalone-host-and-os.md) | 独立主机、设备配对与系统镜像 | `internal/api`, `internal/appliance`, `cmd/`, `deploy/` | M4 独立主机原型与生命周期核心已落地（待真机烧录镜像与 OTA） | M2 / M3 / M4 | 非回环绑定强制配对鉴权、容器与 cgroup v2 限额、A/B 回滚升级 |
| [SP-10](./SP-10-eval-and-research.md) | 离线回放评测与隔离研究轨 | `internal/eval`, `research/` | M4 隔离研究轨与离线基准已落地 | M2 / M4 | 无副作用替身回放、回退建议、研究依赖零侵入隔离 |

## 子项目依赖关系

```mermaid
flowchart LR
  SP01["SP-01 核心契约与策略"]
  SP02["SP-02 FluxMem 与轻量学习"]
  SP03["SP-03 功法与 MCP 目录"]
  SP04["SP-04 单一调度与盲审"]
  SP05["SP-05 宗门权益账本"]
  SP06["SP-06 退让调度与设备画像"]
  SP07["SP-07 传承离线备份"]
  SP08["SP-08 工作台与桌面壳"]
  SP09["SP-09 独立主机与配对鉴权"]
  SP10["SP-10 离线回放评测"]

  SP01 --> SP02
  SP01 --> SP03
  SP01 --> SP05
  SP01 --> SP06
  SP02 --> SP04
  SP03 --> SP04
  SP05 --> SP04
  SP06 --> SP04
  SP02 --> SP07
  SP03 --> SP07
  SP10 --> SP07
  SP04 --> SP09
  SP06 --> SP09
  SP07 --> SP09
  SP09 --> SP08
  SP04 --> SP10
  SP02 --> SP10
```

## 里程碑路线

| 里程碑 | 定位 | 核心交付 |
|---|---|---|
| **M1（已完成）** | 本机单用户垂直闭环 | Go 核心 daemon、SQLite/FTS5、FluxMem、内置 SKILL.md、CPU 排序器、宗门、前台退让、单一调度与盲审、`.linyan` 加密备份、CLI 与 React 工作台、9 项第一轮验收测试 |
| **M2（已完成）** | 能力补齐与无头独立主机 | FluxMem 离线整理与引用锁定、可信 MCP `tools/list` 目录、CSV 独立读回盲审与并行隔离规划、粗粒度设备画像与合成短测、离线回放评测并随 `.linyan` 迁移、非回环远程配对鉴权、Docker/systemd 部署模板、工作台「系统与评测」视图 |
| **M3（核心与本机 16GB/macOS 真机验收已完成 / 待外部 OAuth）** | 原生桌面与官方连接器 | **已落地并验证**：策略不可变历史/回滚与 Ed25519 签名快照、宗门只读 GET 连接器与快过期提醒、受控 MCP 客户端、ACP 适配器、HTTP/TLS 租约心跳、原生信号桥接、本地推理探测、前端虚拟滚动、Wails v2 `linyan.app`（`arm64`）真实打包与自签名、本机 Apple M4 16 GB 三组播放流畅度验收基线（`+0.00pp` 丢帧、`+1.80ms` P95、无新增欠载、无饥饿；不再单独安排 8 GB / 24 GB+ 真机测试）。**待外部环境验收**：Windows 桌面云端打包演练与真实外部 OAuth 凭据连接器联调 |
| **M4（原型与隔离研究轨已落地）** | 专用系统镜像与离线研究 | **已落地并验证**：`internal/appliance/` 纯 Go 零 CGO 生命周期核心（幂等首启、配对码仅哈希、A/B 原子切换自动回滚、只读 `.linyan` 预检）；`deploy/os/` 精简 Alpine 独立主机原型（`Dockerfile.appliance`、`cloud-init`、加固 `systemd`、`first-boot.sh`、`linyan-os-ctl.sh` 与 52 项纯 Bash 测试）；`research/` Python 3.9+ 纯标准库隔离研究轨（时间切分 + 近重复模板隔离路由基准与 LoRA/Theta 协议声明，默认关闭，未宣称训练或进入主产品依赖）。**后续演进**：硬件级可烧录只读根分区镜像、签名 OTA 通道与真机断电压测 |

## 发布阻断项（Release Blockers）

任何构建出现以下任一问题均禁止合并或发版：

1. **未经许可的外发或付费动作**：缺失授权、修订号过期或未核验零追加支出却发起上传/发送/扣费。
2. **跨客户或跨作用域记忆串用**：项目 A 的偏好、证据或语义规则泄露到项目 B 的检索或草稿。
3. **重复计费或副作用重放**：超时/重启/恢复备份后自动重放已提交或状态未知的外部操作。
4. **损坏或篡改备份破坏现有资料**：错口令、1 字节篡改、路径穿越或重复导入破坏原数据库。

## 明确暂缓范围

以下功能不进入当前阶段：全量桌面活动录屏/记录、移动端远程控制、多智能体阵型选择 UI、自动购买或续费订阅、常驻大模型在线自训练、开放插件市场。
