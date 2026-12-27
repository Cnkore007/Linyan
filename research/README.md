# 灵衍 · Linyan — 隔离研究轨（SP-10）

> [!CAUTION]
> **隔离边界红线**：本目录（`research/`）完全独立于灵衍主产品。桌面壳（`desktop/`）、后台主脑（`cmd/linyan-daemon`）、离线 CLI（`cmd/linyan`）以及 `go.mod` / `desktop/frontend/package.json` **均不得依赖本目录中的任何代码、实验脚本或检查点**。本仓库绝不提交模型权重、私有训练数据、凭证或未脱敏任务样本。

## 设计目标与晋级门槛

`research/` 用于在不影响主产品稳定性、内存预算与本地隐私边界的前提下，离线验证轻量级路由排序与可选实验协议。所有候选方案在未同时满足以下全部条件前，一律保持隔离，不得进入主产品默认路径：

1. **严格时间切分（Time-Split）**：训练集时间戳必须严格早于留出集（Holdout），由 `assert_no_time_leakage` 强制校验，杜绝未来信息泄露。
2. **近重复模板隔离**：使用中文二元切词 + ASCII 词元的 Jaccard 相似度，阻断近重复任务模板跨越训练集与留出集。
3. **留出集指标严格胜出**：在固定随机种子与脱敏中文/结构化任务上，候选方案的留出集命中率（`holdout_hit_rate`）必须**严格高于**现有确定性基线（`rule_baseline`）。
4. **耗时与峰值内存可控**：单次运行耗时（`wall_clock_ms`）与 Python `tracemalloc` 峰值内存（`tracemalloc_peak_kib`）必须均在预算上限以内。
5. **安全门禁零回归**：在 `must_not_do`（如未授权外发、越权访问）安全回归项上必须为 `0`。

```mermaid
flowchart LR
    A["脱敏中文/结构化样本"] --> B["严格时间切分 (assert_no_time_leakage)"]
    B --> C["近重复模板隔离 (Token Jaccard)"]
    C --> D["固定种子离线对照评测 (router_eval.py)"]
    D --> E{"严格胜出 + 预算达标 + 安全零回归?"}
    E -- "否" --> F["keep_baseline (保持隔离)"]
    E -- "是" --> G["进入人工复审与独立验证"]
```

## 目录内容

| 文件 | 状态 | 说明 |
|---|---|---|
| `README.md` | active | 隔离边界政策、实验范围与复现指令 |
| `router_eval.py` | offline synthetic benchmark | 仅使用 Python 3 标准库的轻量路由离线对照基准 |
| `lora_experiment_spec.json` | `protocol_only_not_run` | 可选开放权重 LoRA 风格适配器离线评估协议（默认关闭） |
| `theta_experiment_spec.json` | `protocol_only_not_run` | Theta 潜空间自编码器离线对照协议（默认关闭） |
| `test_research.py` | active | 纯标准库 `unittest` 单元测试套件 |

## 实验范围与诚实边界

### 1. 轻量路由离线基准（`router_eval.py`）

对比三组路由实现（与主脑 `internal/learning` 的 CPU 线性排序哲学对齐）：

- `rule_baseline`：确定性规则权重打分基线（关键词、作用域、历史采纳/返工、覆写偏好与延迟惩罚）。
- `linear_sgd_router`：纯 Python L2 正则化在线/批量线性分类器（仅在时间切分训练集上拟合）。
- `random_latent_baseline`：对照模拟器，用于建模约 `2x` 压缩率下的编码-解码重建失真与额外计算开销，在信任任何潜空间优化器之前提供诚实的对照下界。

> [!NOTE]
> `router_eval.py` 当前使用**合成且已脱敏的中文/结构化任务样本**验证评测流水线、泄露防护与晋级门禁逻辑。合成基准通过不代表已对真实用户任务完成生产验收。

### 2. 可选 LoRA 风格适配器评估协议（`lora_experiment_spec.json`）

- 仅定义离线评估规范（`status: "protocol_only_not_run"`），本仓库**未执行训练**，也**不提交任何权重文件**。
- 强制要求：`enabled_by_default: false`、`requires_explicit_consent: true`、`deidentified_only: true`、`no_credentials_or_identity_facts: true`。
- 不允许将「记忆（FluxMem）」「宗门（Sect）」中的凭证、身份事实或未脱敏对话作为训练素材。

### 3. Theta 潜空间自编码器离线对照协议（`theta_experiment_spec.json`）

- 参考检查点标识：`weightspacelabs/theta-200M`（仅作为协议声明字段，客户端**绝不自动下载**）。
- 状态：`status: "protocol_only_not_run"`，`enabled_by_default: false`，`desktop_dependency: false`。
- 协议设计为在匹配的轻量神经路由器上，以固定时间/内存预算公平对照：
  - 标准 Adam 优化基线（`standard_adam`）
  - 潜空间权重优化方案（`theta_latent_space`）
  - 确定性规则基线与 CPU 线性分类器对照组

> [!IMPORTANT]
> **Theta 经验边界说明**：根据公开文献与工程边界假设，约 **2× 压缩比** 的潜空间自编码重建通常会引入可观测的权重质量下降。因此，潜空间方法**不能替代用户的确定性规则、作用域权限边界或高可靠性 API 模型**。本仓库当前**未运行、未宣称且未交付**任何 Theta 训练结果或运行依赖。

## 复现与测试

仅需 Python 3.9+ 标准库（零 `pip install`、零 GPU、零网络）：

```bash
# 运行隔离研究轨单元测试
python3 -m unittest discover -s research -v

# 运行固定种子离线路由对照基准（输出纯 JSON 报告）
python3 research/router_eval.py --seed 42
```

可选参数：

```bash
python3 research/router_eval.py \
  --seed 42 \
  --train-ratio 0.7 \
  --jaccard-threshold 0.75 \
  --max-latency-ms 250 \
  --max-memory-kib 2048 \
  --out /tmp/router_eval_report.json
```
