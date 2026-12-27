# 安全政策

## 支持版本

| 版本 | 支持状态 |
| --- | --- |
| 最新 `main` / 后续正式版本 | ✅ 支持 |
| 历史预发布版本 | ⚠️ 尽力支持 |

## 私密漏洞报告

如发现安全漏洞、权限越界、记忆串用、异常外发或敏感信息泄露风险，请**不要创建公开 Issue**。

请通过 [GitHub Private Vulnerability Reporting](https://github.com/Cnkore007/Linyan/security/advisories/new) 私下提交，建议包含：

- 受影响的版本号或 Commit SHA
- 最小复现步骤
- 预期行为与实际行为
- 已脱敏的相关日志或影响评估

我们目标在 7 日内确认收到报告。

## 仓库范围与卫生边界

- 本仓库仅包含源代码、云端 CI/CD 流水线与公开文档。
- 本仓库**不包含**任何 API 密钥、私钥、登录凭据、Agent 内部配置/提示词、产品设计原稿、运行数据库、离线备份包或本地模型权重。
- 仓库启用了 GitHub Secret Scanning、Push Protection、Dependabot 安全更新、Actions 40 位 SHA 固定及 CI 卫生守卫（`scripts/repo-guard.py`）。
