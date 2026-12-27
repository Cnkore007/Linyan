# 04 · API 与 CLI 参考

## HTTP / SSE 端点（默认监听 `127.0.0.1:41930`）

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/api/health` | 健康检查（远程模式亦放行） |
| `GET` | `/api/events` | SSE 实时事件流（`update`、`governor`） |
| `GET` | `/api/overview` | 首页聚合概览（人格、任务、待处理、退让状态与计数） |
| `POST` | `/api/demo/seed` | 幂等加载虚构演示数据 |
| `GET/POST` | `/api/tasks` | 任务列表 / 创建并可选自动运行 |
| `GET` | `/api/tasks/{id}` | 展开式多窗格任务详情 |
| `POST` | `/api/tasks/{id}/run` | 运行任务 |
| `POST` | `/api/tasks/{id}/pause` | 暂停任务（控制通道始终放行） |
| `POST` | `/api/tasks/{id}/cancel` | 取消任务并作废旧待办动作 |
| `POST` | `/api/tasks/{id}/revise` | 中途改口并递增修订号 |
| `POST` | `/api/tasks/{id}/correction` | 记录修正（可选「这次不记」或仅对当前范围长期生效） |
| `GET` | `/api/waiting` | 查询「等你处理」队列 |
| `POST` | `/api/waiting/{id}/resolve` | 处理并可选晋升确认规则 |
| `GET/POST` | `/api/memory` | 记忆图谱列表 / 新增节点 |
| `POST` | `/api/memory/search` | 范围硬过滤中文检索 |
| `DELETE` | `/api/memory/{id}` | 彻底遗忘并写入墓碑 |
| `POST` | `/api/memory/consolidate` | 离线整理（去重、PEMS 稳定性与待确认候选） |
| `GET` | `/api/skills` | 功法列表 |
| `POST` | `/api/skills/select` | 模拟三阶段渐进选技 |
| `POST` | `/api/skills/{id}/toggle` | 启用或禁用功法 |
| `GET` | `/api/mcp/tools` | 已索引的可信 MCP 工具摘要 |
| `POST` | `/api/mcp/select` | 按作用域与授权筛选并加载参数表 |
| `GET` | `/api/sect` | 宗门权益目录 |
| `POST` | `/api/sect/evaluate` | 评估权益路线（输出三项解释） |
| `GET` | `/api/governor` | 当前前台退让状态 |
| `POST` | `/api/governor/activity` | 更新/模拟前台活动信号 |
| `POST` | `/api/governor/manual` | 切换快捷模式（`none` / `foreground_first` / `pause_30m` / `away`） |
| `GET` | `/api/device` | 粗粒度本机能力画像（无硬件序列号） |
| `POST` | `/api/device/bench` | 执行零副作用合成中文短测 |
| `GET` | `/api/eval/cases` | 查询回归评测样例 |
| `POST` | `/api/eval/run` | 运行离线回放评测并返回通过率与回退建议 |
| `GET` | `/api/learning` | 轻量排序器统计 |
| `POST` | `/api/learning/reset` | 清空学习记录回到基线 |
| `POST` | `/api/legacy/export` | 导出 `.linyan` 快照 |
| `POST` | `/api/legacy/inspect` | 离线预览与完整性校验 |
| `POST` | `/api/legacy/restore` | 幂等恢复（保留冲突与墓碑） |
| `POST` | `/api/devices/pair` | 凭一次性配对码换取设备令牌（`ly_dev_*`） |
| `GET` | `/api/devices` | 列出已配对设备（隐藏令牌明文） |
| `DELETE` | `/api/devices/{id}` | 立即吊销已配对设备 |
| `POST` | `/api/policy` | 新增/更新策略并写入不可变 `policy_history` 审计版本 |
| `GET` | `/api/policy/history?scope=` | 查询不可变策略变更历史（默认 `project:qinghe`，空返回 `[]`） |
| `POST` | `/api/policy/rollback` | 回滚目标策略版本为新递增版本并广播 `policy_rolled_back` |
| `GET` | `/api/sect/expiring?within_hours=` | 快过期额度池提醒（默认 `168` 小时，`never_auto_consume: true`） |
| `POST` | `/api/sect/sync` | 显式授权后经 `HTTPReadOnlyConnector` 只读拉取并持久化权益来源 |
| `POST` | `/api/mcp/sync` | 仅限受信任 Streamable HTTP/HTTPS 端点同步精简 MCP 工具摘要（禁远程 `stdio`） |
| `POST` | `/cluster/leases/{acquire,heartbeat,complete,reconcile}` | 仅当配置 `--cluster-token` 时挂载，强制常时间 Bearer 校验与 Epoch 围栏 |
| `GET` | `/api/governor/native` | 当前粗粒度原生信号快照（热状态、内存压力、电源、音频、EcoQoS） |
| `GET` | `/api/device/baseline` | `8GB` / `16GB` / `24GB+` 档位基准对照矩阵（已实测档位显示 `measured`，未测档位保持 `real_device_pending`） |
| `GET` | `/api/device/fluency?tier=` | 查询真机三组播放流畅度实测记录 |
| `POST` | `/api/device/fluency` | 上报单组真机流畅度实测记录并实时更新对应内存档位矩阵 |
| `POST` | `/api/device/local-llm/probe` | 探测显式指定的回环本地推理服务（拦截非回环与 `:cloud`/代理模型） |

> [!NOTE]
> 以上 6 个 M3 路由均位于 `internal/api/phase3.go`，并在 `internal/api/server.go` 中注册到受 `s.authMiddleware` 保护的 `s.mux` 下，远程配对模式未鉴权请求同样返回 HTTP `401`。

## 远程鉴权规则

- 默认关闭 `--allow-remote`：后台**拒绝绑定任何非回环地址**（如 `0.0.0.0`），确保个人工作台不会意外暴露公网。
- 开启 `--allow-remote --pairing-code <一次性口令>` 后，除 `/api/health` 与 `/api/devices/pair` 外，所有 `/api/*` 请求必须携带合法的 `Authorization: Bearer ly_dev_<token>`。数据库仅保存令牌的 SHA-256 哈希。

## CLI 命令参考（`cmd/linyan`）

```bash
linyan status
linyan seed
linyan task list | create | show <id> | pause <id> | cancel <id> | revise <id> <goal>
linyan memory list | search --scope <scope> --q <query> | add | forget <id> | consolidate --scope <scope>
linyan skill list | select <query>
linyan mcp list | sync --id <id> --url <URL> --trusted
linyan sect list | evaluate | expiring [--within-hours <N>] | sync --url <URL> [--name <name>] --authorized
linyan governor status | set <none|foreground_first|pause_30m|away>
linyan device
linyan device baseline
linyan device fluency list
linyan device fluency record --file <report.json>
linyan device probe-local --runtime <ollama|llama.cpp|mlx> --endpoint http://127.0.0.1:11434 [--model <name>]
linyan policy history [--scope <scope>]
linyan policy rollback --scope <scope> --to-version <N> [--reason <text>]
linyan eval run
linyan --data-dir ~/.linyan legacy export --out backup.linyan --passphrase "..."
linyan legacy inspect --file backup.linyan --passphrase "..."
linyan --data-dir ~/.linyan legacy restore --file backup.linyan --passphrase "..."
```

> [!TIP]
> `legacy` 子命令完全离线运行，不要求 `linyan-daemon` 正在运行。

## 后台启动参数（`cmd/linyan-daemon`）

| 参数 | 默认值 | 说明 |
|---|---|---|
| `--native-poll-interval` | `15s` | 后台周期采集粗粒度原生 OS 信号并喂入 `Governor`（设为 `0` 关闭） |
| `--cluster-token` | 空（不挂载） | 配置后挂载受 Bearer 令牌保护的 `/cluster/leases/*` 租约心跳路由 |
| `--acp-endpoint` / `--acp-model` / `--acp-id` | 空 | 可选注册 ACP 适配器（仍强制 `LocalityVerified()` 校验） |
