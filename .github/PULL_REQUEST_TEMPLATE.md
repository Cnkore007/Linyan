## 变更摘要

<!-- 简明说明改了什么、为什么改。 -->

## 关联 Issue

<!-- Closes #123, Refs #456 -->

## 验证清单

- [ ] `python3 scripts/repo-guard.py --all` 通过
- [ ] Go 代码检查已通过（如涉及：`gofmt -l .`、`go vet ./...`、`go test -race ./...`）
- [ ] 前端检查已通过（如涉及：`lint` / `typecheck` / `test` / `build`）
- [ ] 如行为或版本规划有变化，已同步更新 `README.md` / `ROADMAP.md` / `CHANGELOG.md`

## 安全与仓库卫生红线

- [ ] 不包含任何密钥、Token、私钥、`.env`、凭据文件或个人隐私数据
- [ ] 不包含任何 Agent 配置、提示词或本地技能文件（如 `.agents/`、`AGENTS.md`、`CLAUDE.md`、`GEMINI.md` 等）
- [ ] 不包含任何设计原稿、原型 HTML、内部草案或大体积二进制/压缩包
- [ ] 不包含运行数据库（`*.sqlite*` / `*.db*`）、离线备份包（`*.cnkore` / `*.linyan`）或模型权重
- [ ] 未在无授权情况下引入外发网络请求、自动扣费或跨作用域记忆读取
