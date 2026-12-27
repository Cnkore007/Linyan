# 更新日志

本文件遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 规范，记录灵衍（Linyan）的公开演进与版本变更。

## [Unreleased]

### Added

- 建立仓库上传边界与防泄密体系：`.gitignore`、`.gitattributes`、本地守卫脚本 `scripts/repo-guard.py`（检查禁止路径、命名、扩展名、文件大小、常见密钥特征及公开 Markdown 相对链接）、`.githooks/pre-commit` 与 `scripts/setup-hooks.sh`。
- 建立 GitHub 仓库治理规则：`.github/CODEOWNERS`、`.github/PULL_REQUEST_TEMPLATE.md`、结构化 Issue Forms（Bug 报告、功能建议与私密漏洞报告入口）、`.github/dependabot.yml`。
- 建立全云端 CI/CD 工作流：`.github/workflows/ci.yml`（卫生守卫、Go/前端按需检查、macOS/Windows 交叉检查与 `CI Gate` 汇总门禁）与 `.github/workflows/release.yml`（三端云端构建、SHA-256 校验和与 GitHub Release 发布），所有 Actions 均固定到 40 位 Commit SHA。
- 发布美化后的公开文档：`README.md`、`ROADMAP.md`、`CHANGELOG.md`、`CONTRIBUTING.md` 与 `SECURITY.md`。
