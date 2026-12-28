package scheduler

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

// CommitEntry represents a single change record deduplicated locally before drafting.
type CommitEntry struct {
	ID      string `json:"id"`
	Summary string `json:"summary"`
	Source  string `json:"source"`
	Merged  bool   `json:"merged"`
}

// DeduplicateCommits groups legacy summaries while preserving their stable source IDs.
func DeduplicateCommits(raw []string) ([]CommitEntry, []string) {
	seen := make(map[string]int)
	var entries []CommitEntry
	var sources []string
	for _, line := range raw {
		clean := strings.Join(strings.Fields(line), " ")
		if clean == "" {
			continue
		}
		source := weeklyLegacySource(clean)
		key := strings.ToLower(clean)
		if index, exists := seen[key]; exists {
			entry := &entries[index]
			if clean < entry.Summary {
				entry.Summary = clean
			}
			if !strings.Contains(entry.Source, source) {
				entry.Source += ", " + source
				sources = append(sources, source)
			}
			continue
		}
		seen[key] = len(entries)
		entries = append(entries, CommitEntry{ID: source, Summary: clean, Source: source, Merged: true})
		sources = append(sources, source)
	}
	for i := range entries {
		refs := strings.Split(entries[i].Source, ", ")
		sort.Strings(refs)
		entries[i].Source = strings.Join(refs, ", ")
		entries[i].ID = refs[0]
	}
	sort.Strings(sources)
	return entries, sources
}

const (
	weeklyMissingTemplateNote = "- 未找到该客户上期已采纳终稿，当前采用通用版式，等待确认。"
	weeklyNoAvailableChanges  = "- 未提供本期变更记录，无法确认进度。"
	weeklyNoSourceRelease     = "- 所附资料待核对，尚无本期发布依据。"
	weeklyNoBlockingRisk      = "- 暂无阻断性风险。"
	weeklyNoConfirmedRelease  = "- 暂无已核实的上线变更。"
	weeklyDeliveryBoundary    = "- 仅在本机生成可编辑草稿，未加载发送工具，未对外发送。"
)

func weeklyScopeLine(task core.Task, timeRange string) string {
	if label := weekly.PeriodLabel(task); label != "" && timeRange == "" {
		timeRange = label
	}
	if timeRange == "" {
		timeRange = "本周"
	}
	return fmt.Sprintf("范围：%s｜周期：%s", task.Scope, timeRange)
}

func buildWeeklyReportDraft(
	task core.Task,
	rows []weeklyReportRow,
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
		riskLines = append(riskLines, weeklyMissingTemplateNote)
	}
	if forceUnsupportedClaim != "" {
		changeLines = append(changeLines, fmt.Sprintf("- %s", forceUnsupportedClaim))
	}

	for _, row := range rows {
		summary := weeklySummary(row.Summary, forbiddenTerms)
		sources := row.changeReferences(forbiddenTerms)
		for _, change := range row.Changes {
			for _, check := range change.Checks {
				line := check.line(change, forbiddenTerms)
				switch check.Conclusion {
				case "success", "neutral":
					changeLines = append(changeLines, line)
				default:
					riskLines = append(riskLines, line)
				}
			}
		}
		if len(row.Receipts) == 0 {
			riskLines = append(riskLines, fmt.Sprintf("- %s（%s｜来源：%s）", summary, weeklyPending, sources))
			continue
		}
		changeLines = append(changeLines, fmt.Sprintf("- %s（%s｜来源：%s｜发布回执：%s）",
			summary, weeklyReleased, sources, row.receiptReferences(forbiddenTerms)))
	}
	if len(rows) == 0 {
		if localSection == "" {
			riskLines = append(riskLines, weeklyNoAvailableChanges)
		} else {
			riskLines = append(riskLines, weeklyNoSourceRelease)
		}
	}

	if len(riskLines) == 0 {
		riskLines = append(riskLines, weeklyNoBlockingRisk)
	}
	if len(changeLines) == 0 {
		changeLines = append(changeLines, weeklyNoConfirmedRelease)
	}

	riskSection := "## 风险与待确认\n\n" + strings.Join(riskLines, "\n")
	changeSection := "## 本周变更\n\n" + strings.Join(changeLines, "\n")
	footer := "## 交付与授权边界\n\n" + weeklyDeliveryBoundary

	var sections []string
	sections = append(sections, fmt.Sprintf("# %s\n\n%s", task.Title, weeklyScopeLine(task, timeRange)))
	if riskFirst {
		sections = append(sections, riskSection, changeSection)
	} else {
		sections = append(sections, changeSection, riskSection)
	}
	if localSection != "" {
		sections = append(sections, strings.TrimSpace(localSection))
	}
	sections = append(sections, footer)
	return weeklySafeDraft(strings.Join(sections, "\n\n")+"\n", forbiddenTerms)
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

func buildShortVideoStoryboard(task core.Task) string {
	return fmt.Sprintf(`# %s · 15 秒分镜草稿

创作要求　%s

| 镜头 | 时长 | 画面 | 素材 |
|---|---|---|---|
| 01 | 0–5 秒 | 从用户遇到的问题切入 | 使用场景 |
| 02 | 5–10 秒 | 展示解决问题的关键步骤 | 操作录屏 |
| 03 | 10–15 秒 | 展示完成后的效果 | 成果特写 |

已在本机整理分镜和素材清单，尚未生成或发布视频。
`, task.Title, task.Goal)
}
