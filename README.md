<div align="center">

# 灵衍 · Linyan

**面向个人的本地优先智能工作台与独立后台主脑**

[![CI](https://img.shields.io/github/actions/workflow/status/Cnkore007/Linyan/ci.yml?branch=main&label=CI&style=flat-square)](https://github.com/Cnkore007/Linyan/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Cnkore007/Linyan?style=flat-square&color=2ea44f&label=Release)](https://github.com/Cnkore007/Linyan/releases)
[![Platforms](https://img.shields.io/badge/Platforms-macOS%20%7C%20Windows%20%7C%20Linux-555555?style=flat-square)](#快速开始)
[![Stack](https://img.shields.io/badge/Stack-Go%20%2B%20Wails%20%2B%20React-00ADD8?style=flat-square)](#项目结构)
[![Issues](https://img.shields.io/github/issues/Cnkore007/Linyan?style=flat-square)](https://github.com/Cnkore007/Linyan/issues)

</div>

> [!IMPORTANT]
> **永久免费与费用边界**：灵衍软件本身永久免费，无会员、付费版本或功能锁。任何第三方 API、云端算力或付费调用都必须由用户显式授权服务商、结算主体与费用上限，默认仅在本机执行。

---

## 这是什么

灵衍（Linyan）是一套把「长期记忆、工具调用、模型路由、后台调度与离线备份」收拢在用户自己设备里的个人智能工作台。核心由一个无界面的独立 Go 后台进程驱动，既可以随桌面应用本机运行，也可以部署在家庭常驻主机或自托管环境中，并通过浏览器、桌面壳或命令行接入。

## 核心理念与能力

- **本地优先工作台与独立主脑**：核心后台（`linyan-daemon`）与界面解耦，默认仅监听本机回环地址 `127.0.0.1:41930`，无需云端账号即可完成全部本地任务。
- **分层记忆与彻底遗忘**：基于纯 Go SQLite 与 FTS5（含中文二元切词）组织语义、情景与程序记忆，严格按作用域隔离；支持随时撤销偏好并彻底清理关联索引与派生缓存。
- **按需加载功法与受控工具**：兼容 `SKILL.md` 与 `MCP`（`stdio` / Streamable HTTP），仅在需要时加载说明与工具参数，默认禁用外部脚本自动执行与隐式提权。
- **灵活模型路由与权益账本**：支持离线规则、本机 Ollama / MLX 或显式授权的外部兼容 API；外部 API 密钥仅存入系统钥匙串，涉及付费或外发前显式展示服务商、数据范围与费用上限，并区分已实测、已确认与未知额度。
- **前台体验保护**：实时感知观影、音频输出、快速浏览、会议与系统内存/热压力，在后台任务与前台流畅度之间自动退让；暂停与取消等控制指令始终优先可用。
- **离线加密「传承」备份**：导出可校验、可加密的 `.linyan` 归档（含所选本机附件），支持定期备份、离线预览与幂等恢复；换机或切换引擎时不携带明文凭据，也不会重放已提交的外部动作。
- **独立主机部署**：提供精简 Linux 容器与 `systemd`（cgroup v2 限额）原型、首启一次性配对码与 A/B 槽位自动回滚升级能力。

## 项目结构

| 目录 | 内容 |
| --- | --- |
| `cmd/` | `linyan-daemon` 后台主脑服务与 `linyan` 离线 CLI 入口 |
| `internal/` | 核心领域逻辑：策略、存储、记忆、功法、路由、调度与盲审、权益账本、前台退让、运行时、传承备份与独立主机生命周期 |
| `desktop/` | React + TypeScript 前端工作台、Wails v2 桌面壳契约与打包工程 |
| `deploy/` | 独立主机部署配置、`systemd` 单元、精简 Linux 镜像原型与运维脚本 |
| `research/` | 与主产品完全隔离的纯标准库离线评估脚本与实验协议 |
| `scripts/` | 仓库卫生守卫、Git 钩子安装与桌面打包辅助脚本 |

## 快速开始

### 启动本机后台与 Web 工作台

```bash
cd desktop/frontend && npm ci && npm run build && cd ../..
go run ./cmd/linyan-daemon --seed-demo --static-dir desktop/frontend/dist
```

启动后在浏览器访问 `http://127.0.0.1:41930`。

### 在工作台配置本机能力

- **本机任务来源**：在「系统与评测」添加 Git 仓库或文件夹，并在「主工作台」按任务绑定来源，用于周报与其他本机任务。
- **推理模型**：在「系统与评测」选择离线、本机 Ollama / MLX 或外部 API。外部 API 密钥保存于系统钥匙串，每次调用仍需在任务内确认服务、上传范围与费用上限。
- **传承备份**：在「传承附件」添加需要纳入备份的本机文件，在「传承」预览并恢复 `.linyan` 归档；启用定期加密备份时需指定目录、间隔与口令（由系统钥匙串保存）。

### 命令行（CLI）

```bash
go run ./cmd/linyan status
go run ./cmd/linyan task list
go run ./cmd/linyan memory search --scope project:qinghe --q 风险

# 离线传承导出与预览（无需启动后台）
go run ./cmd/linyan --data-dir ~/.linyan legacy export --out ~/backup.linyan --passphrase "your-passphrase"
go run ./cmd/linyan legacy inspect --file ~/backup.linyan --passphrase "your-passphrase"
```

### 桌面打包与独立主机

- **原生桌面打包**：安装 Wails v2 CLI 后运行 `bash scripts/build-desktop.sh /tmp/linyan-desktop-out`，或通过 [desktop-package.yml](.github/workflows/desktop-package.yml) 在云端构建 `macos-arm64` / `windows-amd64` 发行包。
- **精简 Linux 独立主机**：详见 [deploy/os/README.md](deploy/os/README.md)。

## 开发与验证

```bash
# 启用提交前本地守卫钩子（阻止敏感信息、内部文档与大文件入库）
bash scripts/setup-hooks.sh
python3 scripts/repo-guard.py --all

# Go 检查与交叉编译验证
gofmt -l .
go vet ./...
go test -race ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...

# 前端检查与构建
cd desktop/frontend
npm run lint && npm run typecheck && npm run test && npm run build
```

> [!NOTE]
> 交叉编译与打包流水线均在 GitHub Actions 云端执行（[ci.yml](.github/workflows/ci.yml)、[release.yml](.github/workflows/release.yml)），本地无需堆积大型构建产物。
