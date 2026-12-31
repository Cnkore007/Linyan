<div align="center">

# 灵衍 · Linyan

**在自己的电脑上整理资料、生成草稿、核对依据**

[![CI](https://img.shields.io/github/actions/workflow/status/Cnkore007/Linyan/ci.yml?branch=main&label=CI&style=flat-square)](https://github.com/Cnkore007/Linyan/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Cnkore007/Linyan?style=flat-square&color=2ea44f&label=Release)](https://github.com/Cnkore007/Linyan/releases)
[![Platforms](https://img.shields.io/badge/Platforms-macOS%20%7C%20Windows%20%7C%20Linux-555555?style=flat-square)](#快速开始)
[![Stack](https://img.shields.io/badge/Stack-Go%20%2B%20Wails%20%2B%20React-00ADD8?style=flat-square)](#项目结构)
[![Issues](https://img.shields.io/github/issues/Cnkore007/Linyan?style=flat-square)](https://github.com/Cnkore007/Linyan/issues)

</div>

## 这是什么

灵衍是一款本地优先的桌面工作台。选定项目和资料来源后，可以整理本周变更、核对报销明细或准备短片分镜。打开任务就能查看草稿、资料来源、核验结果和待确认项。

例如，给客户写周报时，你可以指定一个 Git 仓库，让灵衍整理近期变更。只有合并记录时，草稿会保留待确认状态。你可以把修改限定在本次任务，或明确记为这个项目的偏好。

## 核心能力

- **本机处理**　桌面应用与同机 Go 后台协作。后台默认仅监听 `127.0.0.1:41930`，离线整理无需登录。
- **记忆与技能**　按项目保存确认过的偏好和经验，支持中文检索、修改和遗忘。根据任务加载技能与工具说明，外部脚本默认不自动运行。
- **模型选择**　可使用本机 Ollama、MLX 或自行配置的兼容 API。上传和付费调用需要本人授权，第三方服务可能收费。外部 API 密钥由系统钥匙串管理。
- **前台优先**　根据系统提供的播放、交互和资源压力信号限制新后台重任务。任务可暂停、取消或继续，已保存的结果可直接恢复。
- **离线备份**　通过 `.linyan` 归档预览、加密备份和恢复资料及所选附件。恢复不会携带服务凭据或自动重放外部动作。

## 当前进度

- 0.7 已有本机工作流、项目记忆与技能、离线备份，以及可单独运行的 macOS 实时语音模块。
- 当前开发快照把实时语音接入桌面工作台，支持本地指令导航、转写草稿和可选语音对话。
- 下一步是在 Apple Silicon Mac 上验证首次安装、麦克风权限、语音打断和草稿接力。

## 项目结构

| 目录 | 内容 |
| --- | --- |
| `cmd/` | `linyan-daemon` 后台主脑服务与 `linyan` 离线 CLI 入口 |
| `internal/` | 本机存储、记忆、工具、任务调度、核验、前台保护和离线备份 |
| `desktop/` | React + TypeScript 前端工作台、Wails v2 桌面壳契约与打包工程 |
| `deploy/` | 后台开发与兼容性测试用的 Docker 和 systemd 配置 |
| `research/` | 与主产品完全隔离的纯标准库离线评估脚本与实验协议 |
| `scripts/` | 仓库卫生守卫、Git 钩子安装与桌面打包辅助脚本 |

## 快速开始

### 启动本机后台与 Web 工作台

```bash
cd desktop/frontend && npm ci && npm run build && cd ../..
go run ./cmd/linyan-daemon --static-dir desktop/frontend/dist
```

启动后在浏览器访问 `http://127.0.0.1:41930`。首次打开空工作区时，可跟随引导调整外观、选择本机来源或恢复备份。跳过后可在「对话」底部重新打开「新手引导」。

工作区仅展示真实数据。开发和验收使用空库，测试样例仅限隔离测试，禁止向用户工作区写入演示任务、记忆、账号或评测记录。

### 在工作台配置本机能力

- **本机任务来源**　在「系统」添加 Git 仓库或文件夹，并在「对话」按任务绑定来源，用于周报与其他本机任务。
- **推理模型**　在「系统」选择离线、本机 Ollama / MLX 或外部 API。外部 API 密钥保存于系统钥匙串，每次使用外部服务前确认服务、上传范围及付费授权。
- **备份与恢复**　在「备份附件」添加本机文件，在「离线备份与换机」预览并恢复 `.linyan` 归档。定期加密备份的口令保存在系统钥匙串。

### 本地实时语音（Apple Silicon Mac）

在灵衍工作台选择「本地语音指令」，麦克风就绪后回到粒子团。可以用语音打开灵衍内的对话、记忆、技能和设定，也可展开或收起工作台。识别、话轮判断和语音合成都在本机运行，可以插话打断。

需要语音问答时，可选择「同意并开启 Magpie 语音对话」。对话文字和近期上下文经 Magpie 发给 StepFun 的 DeepSeek V4.1 Flash，费用按 Magpie 所用账号结算。灵衍指令仍在本机处理，说「关闭云端对话」可切回本地指令。

在模块目录准备以下本机资源。模型需要自行按各自许可获取，仓库不包含权重、录音或服务凭据。

| 相对位置 | 内容 |
|---|---|
| `models/qasr/` | Qwen3-ASR-0.6B 的 MLX 8 位模型，包括配置、权重和分词器 |
| `models/matcha-icefall-zh-en/` | Matcha 中英模型包，包括 `model-steps-3.onnx`、词典、音素表、中文 FST 和 `espeak-ng-data` |
| `models/english/` | Piper 的 `en_US-lessac-medium.onnx` 和配套 `tokens.txt` |
| `models/` | `vocos-16khz-univ.onnx` 和 `silero_vad_v5.onnx` |
| 模块根目录 | `duplexturn_nano_v21_eou_int8.onnx` 和 `duplexturn_nano_v21_duplex_int8.onnx` |

```bash
cd desktop/live-screen
python3.12 -m venv .venv
.venv/bin/python -m pip install -r requirements.txt
.venv/bin/python make_lex.py
```

在仓库根目录运行 `bash desktop/app/install-live-screen.sh desktop/live-screen` 注册语音模块。说「把上一句话作为草稿」可把已识别的文字带到工作台，再选择加入任务输入框或记忆草稿。说「结束语音」可关闭麦克风。

### 命令行（CLI）

```bash
go run ./cmd/linyan status
go run ./cmd/linyan task list
go run ./cmd/linyan memory search --scope personal --q 风险

# 离线传承导出与预览（无需启动后台）
go run ./cmd/linyan --data-dir ~/.linyan legacy export --out ~/backup.linyan --passphrase "your-passphrase"
go run ./cmd/linyan legacy inspect --file ~/backup.linyan --passphrase "your-passphrase"
```

### 桌面打包

- **原生桌面打包**　安装 Wails v2 CLI 后运行 `bash scripts/build-desktop.sh /tmp/linyan-desktop-out`，或通过 [desktop-package.yml](.github/workflows/desktop-package.yml) 在云端构建 `macos-arm64` / `windows-amd64` 发行包。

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
