# 06 · 测试与验收规范

## 必跑验证矩阵

在提交代码或发起 PR 前，必须通过以下命令：

```bash
# Go 格式、静态检查与竞态检测测试
test -z "$(gofmt -l .)"
go vet ./...
go test -race -count=1 ./...

# 三平台纯 Go 交叉编译（与 CI / Release 一致）
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...

# 前端代码规范、类型检查、单元测试与生产构建
cd desktop/frontend && npm run lint && npm run typecheck && npm run test && npm run build

# 仓库上传卫生检查
python3 scripts/repo-guard.py --all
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

## 前台流畅度真机验证协议（M3 待测）

在同一设备上对比「关闭后台 / 持续满载 / 开启退让策略」三组：使用可控测试媒体与测试页记录音频欠载、丢帧率增量（目标 ≤ 0.5 个百分点）、P95 输入延迟增量（目标 ≤ 10 ms）与长期保护下是否饥饿。未完成真机测量前，所有时间与内存阈值均为试验初值。
