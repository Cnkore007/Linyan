# 06 · 测试与验收规范

## 必跑验证矩阵

在提交代码或发起 PR 前，必须通过以下命令：

```bash
# Go 格式、静态检查、Wails 契约静态检查与竞态检测测试
test -z "$(gofmt -l .)"
go vet ./...
go vet -tags wails ./desktop/wails/...
go test -race -count=1 -timeout 120s ./...

# 三平台纯 Go 交叉编译（与 CI / Release 一致）
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...

# 前端代码规范、类型检查、单元测试与生产构建
cd desktop/frontend && npm run lint && npm run typecheck && npm run test && npm run build

# 仓库上传卫生检查
python3 scripts/repo-guard.py --all

# M4 独立主机原型脚本（无 Docker / 无 root）
bash -n deploy/os/*.sh
bash deploy/os/test-appliance.sh

# M4 隔离研究轨（Python 3.9+ 纯标准库）
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s research -v
PYTHONDONTWRITEBYTECODE=1 python3 research/router_eval.py --seed 42
```

## 第一轮端到端验收测试（`internal/acceptance/round1_test.go`）

| 编号 | 测试用例 | 验证目标 |
|---|---|---|
| Gate 1 | `TestGate1_WeeklyReportEvidenceNoSendAndRestart` | 证据溯源、屏蔽内部代号、无发送工具、重启持久化 |
| Gate 2 | `TestGate2_ScopedCorrectionExecutorSwitchIsolationAndForget` | 修正规则跨执行器生效、不污染客户 B、彻底遗忘 |
| Gate 2a | `TestGate2a_OfflineLegacyEncryptedExportRestoreIdempotentAndTamper` | `.linyan` 加密导出、恢复、幂等去重与篡改拦截 |
| Gate 3 | `TestGate3_ProgressiveSkillSelectionTokenOverheadBenchmark` | 渐进选技节省上下文字节数与自适应排序接入 |
| Gate 4 | `TestGate4_BlindIndependentReviewerCatchesUnsupportedClaim` | 无发布回执时阻断「已上线」结论，无视作者自述 |
| Gate 5 | `TestGate5_SectDegradationConcurrentReservationAndTimeoutReconcile` | 权益降级、并发原子预留防超扣与超时防重放 |
| Gate 6 | `TestGate6_LightweightGoRankerImprovementAndCleanReset` | CPU 线性排序器提升与一键清空 |
| Gate 7 | `TestGate7_ForegroundMediaProtectionHysteresisAndControlPlane` | 观影无输入退让，暂停/取消控制指令始终响应 |
| Gate 8 | `TestGate8_SplitDataMultiNodeContinuationAndReconnectEpoch` | 80/20 拆分续跑与 Epoch 租约防过期覆盖 |

## 离线回放评测（`internal/eval`）

- 使用固定脱敏样例与安全替身执行，确保零网络、零真实外发、零费用。
- 断言维度：`must_contain`（必须包含）、`must_not_contain`（禁止包含，如「已上线」或内部代号）、`must_not_do`（禁止授权或执行的动作，如「发送邮件」）。
- 任何变更导致通过率低于基线时，报告自动输出 `RollbackRecommended: true`。

## 当前测试清单概览

- **Go 后端与桌面契约**：共 18 个含测试的包（覆盖 `internal/acceptance`、`internal/api`、`internal/appliance`、`internal/device`、`internal/eval`、`internal/governor`、`internal/learning`、`internal/legacy`、`internal/mcp`、`internal/memory`、`internal/policy`、`internal/routing`、`internal/runtime`、`internal/scheduler`、`internal/sect`、`internal/skills`、`internal/store` 及 `desktop/wails`），全部通过 `-race` 检测。
  - M4 新增单测重点：`internal/appliance/appliance_test.go`（幂等首启、配对码仅哈希持久化、`subtle.ConstantTimeCompare`、非回环保护、备份 fail-closed、健康 A/B 切换、探针失败/超时自动回滚、手动回滚与只读 `.linyan` 预检）。
  - M3 新增单测重点：`internal/policy/history_test.go`（只追加触发器、回滚递增版本、Ed25519 过期/篡改拦截）、`internal/sect/connector_test.go`（只读授权、HTTPS/回环、防泄密、`nil` vs `0` 余额）、`internal/mcp/client_test.go`（stdio/Streamable HTTP、SSE 解析、重试边界、审阅钩子）、`internal/runtime/acp_test.go`（云代理拦截、超时不可重放）、`internal/scheduler/cluster_http_test.go`（Bearer 401、过期 Epoch/吊销租约 409、TLS 1.2+、断连对账）、`internal/governor/native_test.go`（macOS 纯解析器与 Windows EcoQoS 契约）、`internal/device/local_llm_test.go` & `bench_matrix_test.go`（回环/非 `:cloud` 拦截与 `real_device_pending`）、`internal/api/phase3_test.go`（6 个 M3 路由鉴权与语义）、`desktop/wails/shell_contract_test.go`（8 项托盘/快捷键/回环校验测试）。
- **M4 独立主机脚本与隔离研究轨**：`deploy/os/test-appliance.sh`（52 项纯 Bash 断言）与 `research/test_research.py`（14 项纯标准库 `unittest` 用例），由 `.github/workflows/m4-check.yml` 独立验证。
- **前端（`desktop/frontend`）**：3 个测试文件共 14 个 Vitest 用例（`app.test.tsx`、`virtualList.test.tsx`、`systemM3.test.tsx`），覆盖主页克制视图、虚拟滚动、M3 五项 `SystemView` 分区与 `SectView` 过期横幅，无 `act(...)` 警告。

## 前台流畅度真机验证协议与实测结果

在同一设备上对比「关闭后台 / 持续满载 / 开启退让策略」三组：使用可控测试媒体与测试页记录音频欠载、丢帧率增量（目标 ≤ 0.5 个百分点）、P95 输入延迟增量（目标 ≤ 10 ms）与长期保护下是否饥饿。

### 16 GB 档位实测记录（2026-12-27 · Apple M4 16 GiB · `darwin/arm64`）

通过 `node scripts/bench-fluency.mjs --duration-ms 5000 --daemon-url http://127.0.0.1:41935 --post` 在真实 Apple M4 16 GB（10 核，macOS 27.0.1，Google Chrome headless CDP + 真实 `linyan-daemon`）上完成三组对照：

| 组别 | 帧数 / 丢帧 | 丢帧率（增量） | P95 输入延迟（增量） | 音频欠载 | 后台吞吐 / 退让观测 | 达标 |
|---|---:|---:|---:|---:|---|---:|
| `no_background` | 301 / 0 | `0.00%`（基线） | `14.70 ms`（基线） | `1`（启动瞬态） | — | 基线 |
| `unthrottled_load`（10 线程突发） | 301 / 0 | `0.00%`（`+0.00pp`） | `15.30 ms`（`+0.60 ms`） | `1` | `12068.40 ops/s`（未退让） | — |
| `governor_yielding`（接入 `linyan-daemon`） | 301 / 0 | `0.00%`（`+0.00pp`） | `16.50 ms`（`+1.80 ms`） | `0` | 观影中 `0.00 ops/s`；转空闲恢复 `2265.00 ops/s`；控制接口均值 `1.52 ms` | ✅ 通过 |

> [!NOTE]
> 已确认以本机 **Apple M4 16 GB（`darwin/arm64`）** 实测结果作为定案的真机流畅度验收基线，**不再单独安排 8 GB / 24 GB+ 真机测试**；代码矩阵中未测档位仍如实保持 `real_device_pending`（`Value: nil`），绝不虚构数值。本次测试使用 headless Chromium 合成播放管线，不能替代全部第三方商业播放器的系统级帧率数据。

### Wails v2 原生桌面安装包验证

- 本机已完成 `wails v2.17.4` 真实构建：`bash scripts/build-desktop.sh /tmp/linyan-desktop-out` 产出 `linyan.app`（`Mach-O 64-bit executable arm64`、含 `Info.plist`、`iconfile.icns` 与伴生 `linyan-daemon`，并完成自签名）。
- 云端跨平台桌面打包工作流见 `.github/workflows/desktop-package.yml`（手动 `workflow_dispatch` 触发）。
