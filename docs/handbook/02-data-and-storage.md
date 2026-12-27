# 02 · 数据契约与存储

## 核心存储原则

- **纯 Go 驱动**：使用 `modernc.org/sqlite`（内含 FTS5），零 CGO 依赖，三端 `CGO_ENABLED=0` 一致编译。
- **单写者连接池**：打开 SQLite 时强制 `db.SetMaxOpenConns(1)` 与 `db.SetMaxIdleConns(1)`，避免并发竞争引发 `SQLITE_BUSY` 或内存库多连接隔离。
- **推荐 Pragma**：文件库启用 `journal_mode=WAL`、`synchronous=NORMAL`、`foreign_keys=ON`、`busy_timeout=5000`。
- **一致快照**：备份与迁移必须调用 `Store.ConsistentSnapshotSQLite`（内部使用 `VACUUM INTO ?`），严禁直接拷贝正在写入的 `.sqlite` 主文件。

## 数据表一览（`internal/store/schema.go`）

| 表名 | 用途 | 关键约束 |
|---|---|---|
| `schema_meta` | 模式版本号 | `key PRIMARY KEY` |
| `personas` / `projects` | 用户人格与隔离项目 | `projects.scope UNIQUE` |
| `policies` | 版本化隐私与费用边界 | 索引 `scope` |
| `tasks` / `runs` | 任务主记录与每次执行尝试 | `tasks.revision` 控制授权失效 |
| `context_grants` | 单次执行或盲审授权 | `hide_author_claims` 标记盲审隔离 |
| `artifacts` / `evidences` | 产物版本与验证证据 | 产物保存 `content_sha256` |
| `actions` | 外部副作用幂等回执账本 | `state=unknown` 时永不可自动重放 |
| `waiting_items` | 首页「等你处理」队列 | 索引 `resolved` |
| `memory_nodes` / `memory_edges` | FluxMem 三层图谱 | 索引 `scope`, `kind`, `from_id`, `to_id` |
| `memory_tombstones` | 遗忘墓碑 | 防止旧备份合并时静默复活 |
| `memory_fts` | 中文二元分词 FTS5 虚表 | 按 `scope` 与 `node_id` 精确过滤 |
| `skill_versions` | `SKILL.md` 元数据与正文 | `scripts_disabled` 默认 `1` |
| `entitlements` / `entitlement_reservations` | 宗门权益与原子额度预留 | `remaining_units` 为 `NULL` 表示未知 |
| `routing_feedback` / `ranker_versions` | 轻量排序样本与权重版本 | `source_memory_id` 支持级联遗忘 |
| `legacy_imports` | 传承快照幂等去重记录 | `snapshot_id PRIMARY KEY` |
| `node_leases` | 跨节点 Epoch 租约 | 仅允许 `excluded.epoch >= current.epoch` 更新 |
| `eval_cases` | 离线回放回归样例 | 随 `.linyan` 打包为 `evaluation/cases.json` |
| `paired_devices` | 远程已配对设备 | 仅保存令牌 SHA-256 哈希，支持吊销 |
| `device_benchmarks` | 合成中文短测缓存 | 按任务/引擎/版本/架构缓存 |
| `policy_history` | 策略变更只追加审计与回滚快照 | 由 `policy.EnsureHistorySchema` 幂等创建，含 `UPDATE`/`DELETE` 阻断触发器 |

## M3 增量表与字段契约

### `policy_history`（`internal/policy/history.go`）

- 不修改 `internal/store/schema.go` 基线，由 `policy.EnsureHistorySchema(ctx, db)` 幂等建表，并创建 `trg_policy_history_no_update` 与 `trg_policy_history_no_delete` 触发器保护审计历史不可篡改。
- 关键列与快照结构：`id`、`policy_id`、`scope`、`version`、`snapshot_json`、`snapshot_sha256`、`actor`、`reason`、`rollback_from_version`（仅回滚新增版本非空）、`created_at`。
- 回滚策略时通过 `RollbackPolicy` **追加一条递增版本号记录**，绝不删除或改写旧版本。
- `demo.Seed`、`POST /api/policy` 与 `scheduler.ReviseTask` 均会写入不可变历史，并在 `.linyan` 备份中导出 `preferences/policy_history.json`。

### `Entitlement` 可选来源元数据（`internal/sect/sect.go`）

`entitlements` 表已持久化以下 4 列（`store.Open` 会通过 `ensureEntitlementColumns` 对旧库执行幂等 `ALTER TABLE` 升级），向后兼容既有 JSON 与 SQLite 记录：

| 字段 | JSON 键 | 用途 |
|---|---|---|
| `Source` | `source` | 脱敏后的权益来源 URL 或说明（不包含 query 或凭据） |
| `FetchedAt` | `fetched_at` | 最近一次只读抓取时间 |
| `EffectiveAt` | `effective_at` | 权益生效时间 |
| `EvidenceMeta` | `evidence_meta` | 非敏感来源证据键值元数据（敏感键会被过滤） |

## 中文 FTS5 索引策略

`internal/store/cjk.go` 中的 `IndexText` 将中文连续字符切分为 **单字 + 重叠二元词（bigram）**，同时保留小写 ASCII 单词，使 SQLite 内置 `unicode61` 分词器即可精准命中「周报」「风险」「上线」「合并」「报销」等中文短语，无需引入外部 C++ 分词依赖。
