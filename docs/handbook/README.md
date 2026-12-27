# 灵衍 · Linyan 开发手册

本手册面向参与灵衍开发、代码评审与部署运维的工程师，记录当前仓库的真实架构边界、数据契约、安全不变量与日常工作流。

## 手册目录

| 章节 | 主题 | 适合读者 |
|---|---|---|
| [01 · 架构与进程边界](./01-architecture.md) | 混合架构、无头主脑、单写者规则、M3 增量层与能力契约 | 所有开发者 |
| [02 · 数据契约与存储](./02-data-and-storage.md) | 核心对象、SQLite 配置、`policy_history`、中文 FTS5 与一致快照 | 后端开发者 |
| [03 · 子系统开发指南](./03-subsystems-guide.md) | 策略/Ed25519、FluxMem、功法/MCP 客户端、ACP/TLS 租约、宗门连接器、原生退让与传承 | 模块负责人 |
| [04 · API 与 CLI 参考](./04-api-and-cli.md) | HTTP/SSE 端点（含 M3 路由）、远程配对鉴权与 CLI 命令参考 | 前后端与集成开发者 |
| [05 · 前端与桌面工作台](./05-frontend-and-desktop.md) | 单入口交互原则、虚拟滚动、`SystemView` M3 视图与 Wails 壳骨架 | 前端开发者 |
| [06 · 测试与验收规范](./06-testing-and-acceptance.md) | 本地与 CI 测试矩阵、第一轮验收门槛、M3 测试清单与真机待测协议 | QA 与评审者 |
| [07 · 部署与运维指南](./07-deployment-and-ops.md) | 单机/家庭主机/云主机部署、集群 TLS 租约、Docker/systemd 与迁移演练 | 运维与自托管用户 |
| [08 · 开发工作流与扩展清单](./08-dev-workflow.md) | 工具链、仓库红线、本地守卫钩子与新增模块检查表 | 所有贡献者 |

## 新手 3 分钟上手

```bash
# 1. 开启本地提交守卫钩子
bash scripts/setup-hooks.sh

# 2. 运行全部 Go 检查（含竞态检测）
go vet ./... && go test -race -count=1 ./...

# 3. 构建并运行前端工作台 + 本机后台
cd desktop/frontend && npm ci && npm run build && cd ../..
go run ./cmd/linyan-daemon --seed-demo --static-dir desktop/frontend/dist
```

打开 `http://127.0.0.1:41930` 即可体验完整虚构演示场景（青禾周报、报销核算与短片权益核对）。

## 相关规划

- 分项目拆分与里程碑路线请见 [分项目规划总览](../projects/README.md)。
