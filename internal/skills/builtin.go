package skills

import "github.com/Cnkore007/Linyan/internal/core"

type builtinSkillDef struct {
	id      string
	scope   string
	content string
}

var builtinSkillMarkdowns = []builtinSkillDef{
	{
		id:    "weekly-report",
		scope: string(core.ScopePersonal),
		content: `---
name: 客户周报
version: 1.0.0
description: 根据本周提交、验收记录和客户上期口径整理本地周报草稿，无发布回执时保留待确认状态。
triggers: 周报, 客户周报, 本周改动, 交付报告, weekly report, report
anti_triggers: 视频, 短片, 报销, 发票
required_capabilities: local_dedup, evidence_check
offline_capable: true
---

# 客户周报 · 执行步骤

1. 先定位当前项目范围与该客户上期已采纳的终稿；找不到终稿就明确标注缺项，绝不借用其他客户报告。
2. 遵循该客户已确认的版式偏好（例如「先列风险，再列变更」）。
3. 将重复提交在本地去重合并，保留原始来源引用。
4. 逐条核验发布证据：仅有合并记录而无发布回执时，标注「已合并，待确认上线」，不得写成「已上线」。
5. 扫描并阻断所有内部代号；未获发送授权时仅交付可编辑本地草稿与证据索引，不加载发送工具。
`,
	},
	{
		id:    "expense-audit",
		scope: string(core.ScopePersonal),
		content: `---
name: 报销核算
version: 1.0.0
description: 在本地以分币整数精确汇总报销与退款记录，标记异常项并生成核对说明。
triggers: 报销, 核算, 订单总额, 发票, 金额, 差额, expense, audit
anti_triggers: 短片, 视频, 周报
required_capabilities: exact_cent_math, local_table_parse
offline_capable: true
---

# 报销核算 · 执行步骤

1. 原始表格留在本机，全部金额转换为整数分（int64）进行汇总与差异核对。
2. 识别重复报销、超限额和缺失票据等异常项，保留原始行号依据。
3. 仅在必要时生成解释文字；说明文本中的每个金额必须由独立校验器与精确分币总额逐项核对。
4. 未获授权外发时，禁止将明细上传云端。
`,
	},
	{
		id:    "short-video-plan",
		scope: string(core.ScopePersonal),
		content: `---
name: 短片分镜
version: 1.0.0
description: 根据产品要点在本机生成 15 秒三镜分镜脚本与素材清单，并核对宗门已有权益与费用边界。
triggers: 短片, 视频, 分镜, 15秒, 产品演示, video, flow, storyboard
anti_triggers: 报销, 周报, 核算
required_capabilities: storyboard_local, sect_entitlement_check
offline_capable: true
---

# 短片分镜 · 执行步骤

1. 先在本机输出 15 秒三镜分镜（镜号、时长、画面、字幕、素材需求）。
2. 通过宗门目录核对可用入口（网页权益 vs API 额度 vs 本地准备），区分已核实与推测项。
3. 追加支出上限为零且无法证明零扣款时，只交付本地分镜或手动生成包，绝不自动发起付费生成。
4. 未获发布授权时，禁止调用任何发布工具。
`,
	},
}
