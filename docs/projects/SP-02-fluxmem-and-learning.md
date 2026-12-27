# SP-02 FluxMem 记忆图谱与轻量学习

## 范围与边界

实现语义 / 情景 / 程序三层记忆图谱，结合纯 Go SQLite + FTS5 中文二元检索与纯 Go CPU 线性排序器。默认关闭大模型微调、跨用户训练、后台付费整理和原始记录上传。

## 负责路径

- `internal/store/`（`schema.go`, `store.go`, `cjk.go`, `store_test.go`）
- `internal/memory/`（`fluxmem.go`, `consolidation.go`, `fluxmem_test.go`, `consolidation_test.go`）
- `internal/learning/`（`ranker.go`, `ranker_test.go`）

## 已完成基线（M1）

- SQLite 单写者连接（`SetMaxOpenConns(1)`、WAL、`foreign_keys`、`busy_timeout`）与 `VACUUM INTO` 一致快照。
- 中文二元切词 FTS5 检索索引（无需外部 C++ 分词库）。
- 先按范围硬过滤，再排除已撤销/被替代/过期/墓碑节点，然后展开 `GroundEdge` 与 `DistillEdge`。
- `RecordUserCorrection`：仅显式确认才晋升长期规则，否则投递「等你处理」建议。
- `ForgetMemoryNode`：原子清除节点、边、FTS5 条目与衍生 `routing_feedback` 并写入遗忘墓碑。
- 纯 Go CPU 线性排序器：支持「这次不记」、归因隔离（网络/权限/额度错误不惩罚偏好权重）、影子评估晋升、回滚与一键清空。

## 已完成基线（M2 已落地）

- 实现 `PinnedRef`（草稿阶段引用最新版，验收阶段锁定 `Version` 与 `ContentSHA256`）。
- 实现 `Consolidate(ctx, scope, opts)` 离线整理：同范围去重并以 `SupersedesEdge` 链接、计算 PEMS 风格稳定性分数并保留反例、新权限候选进入待确认队列（绝不将收敛度等同于留出有效性）。
- 新增 `eval_cases`、`paired_devices`、`device_benchmarks` 持久化表与 CRUD 方法。

## 验收标准

- 5 万条规模下按范围检索保持低内存占用与隔离性（项目 B 永不泄露至项目 A）。
- 删除源节点后检索零召回，且备份合并时墓碑防止静默复活。
- 离线整理不触发外部网络或付费调用，不跨作用域修改或删除节点。

## 非目标

- 不在基础客户端内引入 Python 训练环境或大模型权重微调依赖。
