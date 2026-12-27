package scheduler

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
)

// CommitEntry represents a single change record deduplicated locally before drafting.
type CommitEntry struct {
	ID      string `json:"id"`
	Summary string `json:"summary"`
	Source  string `json:"source"`
	Merged  bool   `json:"merged"`
}

// DeduplicateCommits merges duplicate commit summaries while preserving all source refs.
func DeduplicateCommits(raw []string) ([]CommitEntry, []string) {
	seen := make(map[string]int)
	var entries []CommitEntry
	var sources []string
	for i, line := range raw {
		clean := strings.TrimSpace(line)
		if clean == "" {
			continue
		}
		src := fmt.Sprintf("commit-%d", i+1)
		key := strings.ToLower(clean)
		if idx, ok := seen[key]; ok {
			entries[idx].Source += ", " + src
			continue
		}
		seen[key] = len(entries)
		entries = append(entries, CommitEntry{
			ID:      fmt.Sprintf("chg-%d", len(entries)+1),
			Summary: clean,
			Source:  src,
			Merged:  true,
		})
		sources = append(sources, src)
	}
	return entries, sources
}

func buildWeeklyReportDraft(
	task core.Task,
	commits []CommitEntry,
	releaseReceipts []string,
	riskFirst bool,
	hasTemplate bool,
	timeRange string,
	forbiddenTerms []string,
	forceUnsupportedClaim string,
	localSection string,
) string {
	var riskLines []string
	var changeLines []string

	if !hasTemplate {
		riskLines = append(riskLines, "- 未找到该客户上期已采纳终稿，当前采用通用版式，等待确认。")
	}
	if len(releaseReceipts) == 0 {
		if localSection != "" {
			riskLines = append(riskLines, "- 尚未收到发布回执，本地来源仅用于核对提交与资料。")
		} else {
			riskLines = append(riskLines, "- 本周改动仅有合并记录，尚未收到发布回执；状态标注为「已合并，待确认上线」。")
		}
	} else {
		for _, r := range releaseReceipts {
			changeLines = append(changeLines, fmt.Sprintf("- 发布回执：%s（已确认上线）", r))
		}
	}

	if forceUnsupportedClaim != "" {
		changeLines = append(changeLines, fmt.Sprintf("- %s", forceUnsupportedClaim))
	}

	for _, c := range commits {
		summary := c.Summary
		for _, term := range forbiddenTerms {
			if term != "" {
				summary = strings.ReplaceAll(summary, term, "[已屏蔽]")
			}
		}
		statusLabel := "已合并，待确认上线"
		if len(releaseReceipts) > 0 {
			statusLabel = "已合并并关联发布回执"
		}
		changeLines = append(changeLines, fmt.Sprintf("- %s（%s｜来源：%s）", summary, statusLabel, c.Source))
	}

	if len(riskLines) == 0 {
		riskLines = append(riskLines, "- 暂无阻断性风险。")
	}
	if len(changeLines) == 0 {
		if localSection == "" {
			changeLines = append(changeLines, "- 本周无新增提交记录。")
		} else {
			changeLines = append(changeLines, "- 本周变更依据下方的本地来源。")
		}
	}
	if timeRange == "" {
		timeRange = "本周"
	}

	riskSection := "## 风险与待确认\n\n" + strings.Join(riskLines, "\n")
	changeSection := "## 本周变更\n\n" + strings.Join(changeLines, "\n")
	footer := "## 交付与授权边界\n\n- 仅在本机生成可编辑草稿，未加载发送工具，未对外发送。"

	var sections []string
	sections = append(sections, fmt.Sprintf("# %s\n\n范围：%s｜周期：%s", task.Title, task.Scope, timeRange))
	if riskFirst {
		sections = append(sections, riskSection, changeSection)
	} else {
		sections = append(sections, changeSection, riskSection)
	}
	if localSection != "" {
		sections = append(sections, strings.TrimSpace(localSection))
	}
	sections = append(sections, footer)
	return strings.Join(sections, "\n\n") + "\n"
}

// ExpenseItem is a deterministic accounting row in integer cents.
type ExpenseItem struct {
	Category string `json:"category"`
	Label    string `json:"label"`
	Cents    int64  `json:"cents"`
	HasProof bool   `json:"has_proof"`
}

// ExpenseAuditSummary stores exact cent-level totals without floating-point drift.
type ExpenseAuditSummary struct {
	TotalCents     int64            `json:"total_cents"`
	ByCategory     map[string]int64 `json:"by_category"`
	Anomalies      []string         `json:"anomalies"`
	FormattedTable string           `json:"formatted_table"`
}

func computeExpenseAudit(items []ExpenseItem) ExpenseAuditSummary {
	sum := ExpenseAuditSummary{ByCategory: make(map[string]int64)}
	seen := make(map[string]bool)
	var rows []string
	for i, it := range items {
		sum.TotalCents += it.Cents
		sum.ByCategory[it.Category] += it.Cents
		dupKey := fmt.Sprintf("%s|%s|%d", it.Category, it.Label, it.Cents)
		note := "正常"
		if seen[dupKey] {
			msg := fmt.Sprintf("第 %d 行可能重复报销：%s（%s）", i+1, it.Label, FormatCents(it.Cents))
			sum.Anomalies = append(sum.Anomalies, msg)
			note = "疑似重复"
		}
		seen[dupKey] = true
		if !it.HasProof {
			msg := fmt.Sprintf("第 %d 行缺少票据：%s（%s）", i+1, it.Label, FormatCents(it.Cents))
			sum.Anomalies = append(sum.Anomalies, msg)
			if note == "正常" {
				note = "缺票据"
			} else {
				note += "，缺票据"
			}
		}
		rows = append(rows, fmt.Sprintf("| %d | %s | %s | %s | %s |", i+1, it.Category, it.Label, FormatCents(it.Cents), note))
	}

	var catLines []string
	cats := make([]string, 0, len(sum.ByCategory))
	for c := range sum.ByCategory {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	for _, c := range cats {
		catLines = append(catLines, fmt.Sprintf("- %s：%s", c, FormatCents(sum.ByCategory[c])))
	}

	anomalyBlock := "- 未发现异常。"
	if len(sum.Anomalies) > 0 {
		anomalyBlock = "- " + strings.Join(sum.Anomalies, "\n- ")
	}

	sum.FormattedTable = fmt.Sprintf(
		"# 报销核算结果（精确到分）\n\n核对总额：%s\n\n| 行 | 分类 | 说明 | 金额 | 状态 |\n|---|---|---|---|---|\n%s\n\n## 分类汇总\n\n%s\n\n## 异常项\n\n%s\n",
		FormatCents(sum.TotalCents),
		strings.Join(rows, "\n"),
		strings.Join(catLines, "\n"),
		anomalyBlock,
	)
	return sum
}

func buildShortVideoStoryboard(task core.Task, dec core.RouteDecision) string {
	missing := "无"
	if len(dec.MissingItems) > 0 {
		missing = strings.Join(dec.MissingItems, "；")
	}
	return fmt.Sprintf(`# %s · 15 秒三镜分镜与权益核对

## 宗门路由结论

- 选择路径：%s（%s）
- 为什么选择：%s
- 可能扣哪里：%s
- 还缺什么：%s

## 本地三镜分镜（未外发、未扣费）

| 镜号 | 时长 | 画面描述 | 字幕 | 素材 |
|---|---|---|---|---|
| 01 | 0–5s | 工作台极简首页展示主对话与「等你处理」队列 | 只留最重要的事 | 本地录屏片段 A |
| 02 | 5–10s | 展开周报草稿与盲审证据，标注「已合并，待确认上线」 | 每句结论都有依据 | 本地录屏片段 B |
| 03 | 10–15s | 展示离线传承导出与零额外支出提示 | 资料在你手里 | 品牌收尾卡 |

## 边界说明

- 未授权发布，成片仅进入本地验收。
- 如仅网页入口可用，请核对页面点数后由你手动提交生成。
`, task.Title, dec.Selected, dec.Mode, dec.WhyChosen, dec.PotentialChargeSource, missing)
}
