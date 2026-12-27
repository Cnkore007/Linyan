<div align="center">

# 灵衍 · Linyan

**面向个人的混合架构智能主脑与工作台**

[![Release](https://img.shields.io/github/v/release/Cnkore007/Linyan?style=flat-square&color=2ea44f&label=Release)](https://github.com/Cnkore007/Linyan/releases)
[![CI](https://img.shields.io/github/actions/workflow/status/Cnkore007/Linyan/ci.yml?branch=main&label=CI&style=flat-square)](https://github.com/Cnkore007/Linyan/actions/workflows/ci.yml)
[![Release Pipeline](https://img.shields.io/github/actions/workflow/status/Cnkore007/Linyan/release.yml?label=Release%20Pipeline&style=flat-square)](https://github.com/Cnkore007/Linyan/actions/workflows/release.yml)
[![Platforms](https://img.shields.io/badge/Platforms-macOS%20%7C%20Windows%20%7C%20Linux-555555?style=flat-square)](#目标平台与配置参考)
[![Stack](https://img.shields.io/badge/Stack-Go%20%2B%20Wails%20%2B%20React-00ADD8?style=flat-square)](#混合架构)
[![Issues](https://img.shields.io/github/issues/Cnkore007/Linyan?style=flat-square)](https://github.com/Cnkore007/Linyan/issues)

[产品承诺](#-产品承诺与费用边界) · [核心能力](#-核心能力全景) · [混合架构](#-混合架构) · [平台参考](#-目标平台与配置参考) · [云端自动化](#-云端自动化与低本地占用) · [路线图](ROADMAP.md) · [安全政策](SECURITY.md)

</div>

> [!IMPORTANT]
> **仓库内容边界**：本仓库仅托管灵衍（Linyan）的**源代码、云端 CI/CD 流水线与公开文档**，绝不包含密钥凭据、Agent 配置/提示词、内部设计原稿、运行数据库、离线备份包或本地模型权重。
>
> 当前处于 **Phase 0（治理规则与云端流水线基建已完成）**，尚未提交应用源码（`go.mod` / 前端工程），将于 Phase 1 按里程碑逐步落地。

---

## 🎯 产品承诺与费用边界

> 用户是主角。主脑记住你要什么，查清你已经拥有什么，选合适的办法把事情做完。每次交付都能说明用了哪些资料、花了多少钱、怎样验证，以及下次能少做哪一步。

| 原则 | 说明 |
| --- | --- |
| **软件永久免费** | 面向所有用户提供同一套功能，不设会员、付费版本、功能解锁、按次收费或平台抽成；记忆数量、技能数量、设备迁移、自动化与备份恢复均无商业门槛 |
| **费用透明可控** | 灵衍本身不收取使用或更新费用；用户自选的第三方 API、订阅、算力与存储可能另行收费，启用前必须标明服务商、账单主体与费用上限，未经许可绝不调用 |
| **本地优先隐私** | 默认在本地完成检索、模板整理、规则检查与轻量排序；上传、付费、下载是三项独立授权 |
| **无需账号即可迁移** | 无需登录云端账号，即可在本地导出、校验并离线恢复自己的记忆、偏好与技能（离线「传承」） |

---

## ✨ 核心能力全景

| 模块 | 核心设计 | 关键约束 |
| --- | --- | --- |
| **主脑与工作台** | 首页仅保留一条主对话、一条「等你处理」队列与一组进行中的任务；展开任一任务才进入多窗格工作台 | 随时可插话、暂停、撤销未执行动作或切换执行器 |
| **记忆（FluxMem）** | 语义记忆、情景记忆与程序记忆分层存储，关联证据、经历、技能以及替代/冲突/撤销关系 | 按权限与范围硬过滤；支持「这次不记」「忘掉这条」「清空学习记录」，删除同步覆盖索引与派生缓存 |
| **功法按需加载** | 兼容 `SKILL.md` 与 `MCP`：先索引摘要与反例，选中后再加载正文，实际动作前才注入所需工具参数 | 指令声明权限不等于获得授权；无须技能时可直接运行确定性程序 |
| **蜂群单调度器** | 默认单执行器；仅在可独立验证、可并行等待或错误代价高时拆分任务，并支持只读独立验收 | 验收前隐藏作者自述与草稿；「已通过」自述不作为已验证依据 |
| **宗门权益账本** | 管理账号资格、本地资源与订阅权益，区分「实测可用 / 用户确认 / 套餐推测 / 未知 / 已过期」 | 并行任务先预留再结算；严格零支出场景下余额未知时不自动发起付费动作 |
| **离线「传承」** | 一致快照导出带版本与来源的记忆、偏好、技能步骤与附件引用，换设备/换引擎可离线预览与恢复 | 绝不迁移 API 密钥、凭据、旧设备跑分与直接生效的授权；已提交外部动作永不重放 |
| **前台体验保护** | `Governor` 实时感知媒体播放、音频输出、内存压力与热状态，按「动态预留、快速收缩、缓慢恢复」退让 | 无人输入不等于设备空闲；手动暂停与取消命令始终优先可用 |

---

## 🏗 混合架构

灵衍的核心 `Go` 主脑可在无桌面、无显示器的主机上独立运行，桌面端（`Wails + React / TypeScript`）、Web 工作台与命令行共享同一套任务、授权与回执契约。

```mermaid
flowchart TD
    UI["桌面工作台 (Wails + React/TS) · Web · CLI"]
    DAEMON["Go 主脑 (Daemon) — 任务版本 · 策略边界 · 预算控制"]
    MEM["记忆与检索 (SQLite WAL + FTS5 + 证据索引)"]
    ROUTE["能力路由 (Skill / MCP / 模型 / 宗门权益)"]
    SCHED["任务调度与独立验收 (单调度器 · 幂等回执)"]
    GOV["前台体验保护 (Governor · 动态内存预留)"]
    LEGACY["离线传承 (一致快照 · 校验 · 加密备份)"]

    LOCAL["本机执行节点 (确定性规则 · 可选本地推理)"]
    HOME["家庭独立主机 (常驻记忆 · 续跑任务)"]
    CLOUD["已获准云端节点 (受限资料 · 独立费用上限)"]

    UI --> DAEMON
    DAEMON --> MEM
    DAEMON --> ROUTE
    DAEMON --> SCHED
    DAEMON --> GOV
    DAEMON --> LEGACY
    SCHED --> LOCAL
    SCHED --> HOME
    SCHED --> CLOUD
```

| 模块 | 职责与选型 |
| --- | --- |
| `desktop` | `Wails` 复用系统 WebView，结合 `React + TypeScript` 管理会话、分屏、文件与审查视图 |
| `daemon` | 独立 `Go` 进程，维护持久化任务队列、超时、取消、重连与资源配额；不依赖图形界面 |
| `governor` | 单机余量估算、任务准入、并发控制与退让策略，始终保障观影、音乐、浏览与通话流畅 |
| `core / policy` | 任务、作用域、预算、授权、版本与状态转换，不绑定任何特定模型或供应商协议 |
| `store / memory` | `SQLite` 存储任务、关系与回执，`FTS5` 全文检索；大文件按摘要存储，向量与索引可重建 |
| `router / skills` | 本地候选检索、个人轻量排序与按需加载，兼容 `SKILL.md` 与 `MCP` 官方 Go SDK |
| `runtime` | 通过标准协议（如 ACP 或官方 SDK）对接执行器、可选本地推理与获准的远端服务 |
| `providers / billing` | 保存账号引用与权益证据；凭据仅存系统安全存储，预留/执行/对账共用同一操作编号 |
| `legacy / backup` | 一致快照导出与隔离恢复，离线可读、防重复、防已删除记忆复活 |
| `learning / native` | 按需扩展的离线评测/训练（Python）与性能加速模块（Rust/Swift）；基础安装包零依赖 |

---

## 💻 目标平台与配置参考

以下为**设计目标与测试档位**（尚未完成整机原型压测，不作为已认证最低配置），内存档位仅用于保守初值，不限制任何功能授权。

| 使用档位 | CPU 与整机内存 | 建议可用 SSD | 适用说明 |
| --- | --- | --- | --- |
| **轻量工作负载** | 64 位四核 · `8 GB` | `10 GB` | 默认关闭常驻生成模型；可运行本地规则、检索、模板、任务管理、传承与轻量排序 |
| **日常混合工作负载** | Apple M1+ 或六核 PC · `16 GB` | `20 GB` | 优先复用系统能力或已安装组件；可选 1.7B–4B 量化小模型短上下文单路对照 |
| **本地 8B / 开发调试** | 八核 · Mac `24–32 GB` / PC `32 GB` | `40 GB+` | 可兼顾桌面、后台与多工具开发；PC 长上下文建议 `12 GB+` 显存 |

**目标测试平台**：macOS 14+（Apple Silicon）、Windows 11 x64（WebView2）、Ubuntu 24.04 x64（GTK4 / WebKitGTK）。基础安装包无需用户自行安装 Go、Node.js 或 Python。

---

## ☁️ 云端自动化与低本地占用

为了**尽量不占用本地硬盘空间与编译算力**，交叉编译、跨平台校验、安装包打包与版本发布全部交由 **GitHub Actions 云端执行**。本地仅需保存轻量的源码与文本资料。

| 工作流 | 触发条件 | 云端职责 |
| --- | --- | --- |
| [ci.yml](.github/workflows/ci.yml) | Push `main` / PR / 手动 | `Repo Hygiene & Guard`（防泄密与边界检查）、`Go Lint & Test`、`Frontend Lint & Build`、`macOS / Windows` 交叉检查与 `CI Gate` 汇总门禁 |
| [release.yml](.github/workflows/release.yml) | 推送 `v*` 标签 / 手动试编 | 校验通过后在云端并行构建 `linux-amd64` / `macos-arm64` / `windows-amd64` 发行包，生成 `.sha256`、`SHA256SUMS.txt` 并发布 GitHub Release |
| [dependabot.yml](.github/dependabot.yml) | 每周定时 | 自动维护 GitHub Actions 依赖更新（Go / npm 清单落地后启用对应生态） |

### 本地轻量化防线（一次性配置）

```bash
# 1. 启用提交前本地守卫钩子（阻止密钥、Agent 配置、设计原稿、大文件误提交）
bash scripts/setup-hooks.sh

# 2. 随时自检整个仓库与公开文档链接
python3 scripts/repo-guard.py --all
```

> [!TIP]
> 所有 GitHub Actions 均已固定到 **40 位完整 Commit SHA**，并启用仓库级白名单与最小只读令牌权限。

---

## 🔐 安全、隐私与文档索引

- 仓库启用 **Secret Scanning**、**Push Protection**、**Dependabot 安全更新** 与 **Private Vulnerability Reporting**。
- 分支 `main` 受 Ruleset 保护：禁止直推、禁止强推与删除，仅允许线性历史的 PR 合并，且须通过 `Repo Hygiene & Guard` 与 `CI Gate`。
- 发行标签 `v*` 受 Tag Ruleset 保护：禁止修改、强推与删除。

| 文档 | 说明 |
| --- | --- |
| [ROADMAP.md](ROADMAP.md) | 分阶段路线图（Phase 0–3）、首轮验收标准与发布阻断红线 |
| [CHANGELOG.md](CHANGELOG.md) | 版本与基建变更日志 |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 分支规范、上传边界红线与云端发布流程 |
| [SECURITY.md](SECURITY.md) | 漏洞私密报告通道与仓库安全范围 |

---

## 📄 许可说明

项目代码正式开源/分发协议将在 **v0.1.0 首个代码版本发布前** 最终确认并补充 `LICENSE` 文件。在协议定案前，仓库默认保留所有权利（仅限查看与受控协作）。
