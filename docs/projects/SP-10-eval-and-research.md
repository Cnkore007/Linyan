# SP-10 离线回放评测与隔离研究轨

## 范围与边界

使用固定脱敏样例与安全替身验证每次规则、功法、排序器或引擎变更是否真正改善「验收通过且无需返工」比例，防止回归。任何实验性权重优化或模型微调均隔离在独立研究轨，未稳定胜出前绝不进入主产品依赖。

## 负责路径

- `internal/eval/`（`harness.go`, `harness_test.go`）
- `internal/acceptance/round1_test.go`
- `research/`（`README.md`, `router_eval.py`, `lora_experiment_spec.json`, `theta_experiment_spec.json`, `test_research.py`）

## 已完成基线（M1）

- 9 项第一轮端到端验收测试覆盖 Gate 1 / 2 / 2a / 3 / 4 / 5 / 6 / 7 / 8。

## 已完成基线（M2 已落地）

- 实现离线回放评测框架 `internal/eval/harness.go`：
  - 支持与 `.linyan` 兼容的 `EvalCase` 结构（`must_contain` / `must_not_contain` / `must_not_do`）。
  - 全程使用安全替身执行，零真实外发与零扣费。
  - 对比基线通过率与候选通过率，出现回归时自动标记 `RollbackRecommended: true`。

## 已完成基线（M4 隔离研究轨已落地）

- **纯标准库隔离目录（`research/`）**：完全独立于 `go.mod`、`desktop/frontend/package.json`、`cmd/` 与 `desktop/`，兼容 Python 3.9+ 标准库（零第三方包、零模型权重）。
- **离线路由对照基准（`research/router_eval.py`）**：
  - 对比 `rule_baseline`（对齐 `internal/learning` 默认权重）、`linear_sgd_router`（纯 Python L2 正则化列表排序器）与 `random_latent_baseline`（模拟约 `2x` 压缩重建失真与开销的对照下界）。
  - 内置严格时间切分（`assert_no_time_leakage`）、中文二元 + ASCII 词元 Jaccard 近重复模板隔离、`--seed` 可复现随机性、`tracemalloc` 峰值内存统计及诚实晋级门禁（`promote_candidate` vs `keep_baseline`）。
- **诚实实验协议声明（未运行、未宣称训练、默认关闭）**：
  - `research/lora_experiment_spec.json`：`enabled_by_default: false`、`requires_explicit_consent: true`、`deidentified_only: true`、`status: "protocol_only_not_run"`。
  - `research/theta_experiment_spec.json`：`checkpoint: "weightspacelabs/theta-200M"`、`enabled_by_default: false`、`desktop_dependency: false`、`status: "protocol_only_not_run"`，明确记录约 `2x` 压缩重建质量下降边界。
- **单元测试（`research/test_research.py`）**：14 项纯标准库 `unittest` 用例覆盖防时间泄露、模板隔离、复现性、晋级拒绝边界、JSON 协议安全字段与零外部依赖 AST 检查。

## 后续演进

- 仅在受控离线脱敏样本与独立人工复审中，按需评估是否运行真实外部 LoRA 或潜空间权重实验；未严格胜出且满足耗时/内存/安全门禁前，一律不进入主产品默认路径。

## 验收标准

- 默认回归样例在零网络、零外部模型环境下全部离线通过。
- 任意回归测试命中 `must_not_do`（如未授权发送）时立即判定失败并建议回滚。

## 非目标

- 不在日常客户端中自动拉取实验检查点或上传用户私有任务作为评测集。
