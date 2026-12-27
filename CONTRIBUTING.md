# 贡献指南

感谢关注灵衍（Linyan）！为了保持仓库干净、安全且对本地硬盘空间友好，请遵守以下协作规范。

## 1. 分支与合并规范

- `main` 分支受保护，**禁止直接推送、强制推送或删除**。
- 所有改动均须通过独立分支提交 **Pull Request**，采用 **Squash** 或 **Rebase** 保持线性提交历史。
- 合并前必须通过 `Repo Hygiene & Guard` 与 `CI Gate` 两项必选状态检查。
- 正式版本通过推送 `v*` 标签（如 `v0.1.0`）触发云端发布，版本标签受保护且不可覆盖或删除。

## 2. 上传边界红线（仅限代码、流水线与公开文档）

提交前请确保**绝不**将以下内容加入 Git：

- **敏感信息**：`.env`、API 密钥、Token、私钥、证书、真实个人数据与任何凭据文件。
- **Agent 与 AI 工具配置**：`.agents/`、`.claude/`、`.codex/`、`.cursor/`、`.gemini/`、`AGENTS.md`、`CLAUDE.md`、`GEMINI.md` 等。
- **设计原稿与内部文档**：`docs/reference/`、`docs/internal/`、`docs/drafts/`、原型 HTML、设计源文件（`.fig` / `.sketch` / `.psd` 等）。
- **运行时数据与大体积产物**：SQLite 数据库、离线备份包（`.linyan` 等）、模型权重（`.gguf` / `.safetensors` / `.onnx` 等）、压缩包、安装包与构建缓存（超过 2 MiB 的单文件会被守卫拦截）。

## 3. 本地轻量化工作流

本仓库推荐**云端构建与验证优先**，避免在本地堆积大型交叉编译产物与发行包：

```bash
# 启用提交前本地守卫钩子（一次性）
bash scripts/setup-hooks.sh

# 运行全仓库卫生检查与公开文档链接检查
python3 scripts/repo-guard.py --all
```

所有跨平台编译、`macOS / Windows / Linux` 发行包打包及 `SHA256SUMS.txt` 生成均在 GitHub Actions 云端自动完成。

## 4. 安全与行为原则

- 所有 GitHub Actions 必须固定到完整的 **40 位 Commit SHA**，并遵循最小权限（默认 `contents: read`）。
- 涉及文件写入、网络外发、第三方计费或记忆删除的功能，必须附带可验证的边界说明与回归测试。
- 变更公开行为或里程碑状态时，请同步更新 `README.md`、`ROADMAP.md` 与 `CHANGELOG.md`。
