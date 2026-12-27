package scheduler

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

var weeklyReleaseClaim = regexp.MustCompile(`(?i)已经上线|已确认上线|已上线|正式上线|上线成功|上线了|已正式发布|已发布|发布成功|已部署|部署成功|已投产|已合并并关联发布回执|\b(?:shipped|went live|is live|(?:was|has been|already) (?:released|deployed))\b`)

func weeklySummary(summary string, forbidden []string) string {
	for _, term := range forbidden {
		if term = strings.TrimSpace(term); term != "" {
			pattern := regexp.MustCompile("(?i)" + regexp.QuoteMeta(term))
			summary = pattern.ReplaceAllString(summary, "[已屏蔽]")
		}
	}
	summary = strings.ReplaceAll(summary, "发布回执：", "发布回执 ")
	return weeklyReleaseClaim.ReplaceAllString(summary, "[来源含发布表述]")
}

func verifyWeeklyClaims(in BlindReviewInput, evidence *core.Evidence, repaired string) string {
	asOf := in.EvidenceAsOf
	if asOf.IsZero() {
		asOf = in.Artifact.CreatedAt
	}
	rows := weeklyReportRows(in.Task, asOf, in.RawCommits, in.ReleaseReceipts, in.LocalSourceInput)
	if len(rows) == 0 {
		evidence.UnverifiedItems = append(evidence.UnverifiedItems, "未找到可逐项核对的本期变更记录")
		if evidence.Verdict == "pass" {
			evidence.Verdict = "warn"
		}
	}
	bySource := make(map[string]weeklyReportRow, len(rows))
	for _, row := range rows {
		bySource[strings.Join(row.Sources, ", ")] = row
		if len(row.Receipts) == 0 {
			evidence.UnverifiedItems = append(evidence.UnverifiedItems,
				fmt.Sprintf("%s（%s）缺少适用的生产发布回执", weeklySummary(row.Summary, in.ForbiddenTerms), strings.Join(row.Sources, ", ")))
			if evidence.Verdict == "pass" {
				evidence.Verdict = "warn"
			}
		}
	}

	// Ordinary local excerpts retain their source wording. Only a verbatim excerpt
	// with a matching raw reference, under the local sources heading, is quoted evidence.
	localQuotes := make(map[string]bool)
	localReferences := make(map[string][]string)
	for _, input := range in.LocalSourceInput {
		ref, text, ok := strings.Cut(input, "\n")
		if !ok {
			continue
		}
		switch {
		case strings.HasSuffix(ref, weeklyChangeSuffix):
			if change, valid := readWeeklyChange(text); valid && change.ProjectID == weeklyProjectID(in.Task) {
				localReferences[change.SourceID] = append(localReferences[change.SourceID], redactTerms(ref, in.ForbiddenTerms))
			}
		case strings.HasSuffix(ref, weeklyReleaseSuffix):
			if receipt, valid := readWeeklyReceipt(text); valid && receipt.ProjectID == weeklyProjectID(in.Task) {
				localReferences[receipt.SourceID] = append(localReferences[receipt.SourceID], redactTerms(ref, in.ForbiddenTerms))
			}
		case !strings.ContainsAny(text, "\r\n"):
			localQuotes[fmt.Sprintf("- %s（来源：%s）", redactTerms(text, in.ForbiddenTerms), redactTerms(ref, in.ForbiddenTerms))] = true
		}
	}
	artifactSources := make(map[string]bool, len(in.Artifact.Sources))
	for _, ref := range in.Artifact.Sources {
		artifactSources[ref] = true
	}

	inLocalSources := false
	seenSources := make(map[string]bool, len(rows))
	for _, raw := range strings.Split(in.Artifact.Content, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "## ") {
			inLocalSources = line == "## 本地来源"
		}
		if inLocalSources && localQuotes[line] {
			continue
		}
		if summary, sources, ok := parseWeeklyPending(line); ok && !weeklyReleaseClaim.MatchString(summary) {
			row, recognized := bySource[sources]
			if recognized && summary == weeklySummary(row.Summary, in.ForbiddenTerms) {
				seenSources[sources] = true
				for _, id := range row.Sources {
					if !artifactSources[id] {
						addWeeklyFinding(evidence, "MISSING_CHANGE_SOURCE", fmt.Sprintf("成品缺少变更来源 %s 的引用", id), line)
					}
				}
				continue
			}
		}
		if !weeklyReleaseClaim.MatchString(line) && !strings.Contains(line, "发布回执：") {
			if !weeklyReportFraming(line, in, inLocalSources) {
				evidence.Findings = append(evidence.Findings, core.EvidenceFinding{
					Severity: "warn", Code: "UNVERIFIED_WEEKLY_NARRATIVE",
					Message: "这段说明未能与本期的结构化证据逐项核对", Snippet: line,
					Recommendation: "补充资料，或将这段说明标为待核对",
				})
				if evidence.Verdict == "pass" {
					evidence.Verdict = "warn"
				}
			}
			continue
		}

		summary, sources, references, ok := parseWeeklyClaim(line)
		row, recognized := bySource[sources]
		if !ok || !recognized || summary != weeklySummary(row.Summary, in.ForbiddenTerms) {
			addWeeklyFinding(evidence, "UNSUPPORTED_RELEASE_CLAIM", "上线表述无法定位到相符的变更及其发布回执", line)
			repaired = strings.ReplaceAll(repaired, raw, weeklyReleaseClaim.ReplaceAllString(raw, "待确认上线"))
			continue
		}

		seenSources[sources] = true
		valid := true
		availableReceipts := make(map[string]weeklyReceipt, len(row.Receipts))
		for _, receipt := range row.Receipts {
			availableReceipts[receipt.SourceID] = receipt
		}
		var verified []weeklyReceipt
		for _, id := range strings.Split(references, ", ") {
			if receipt, exists := availableReceipts[id]; exists && artifactSources[id] {
				verified = append(verified, receipt)
			} else {
				addWeeklyFinding(evidence, "INVALID_RELEASE_RECEIPT_LINK", fmt.Sprintf("回执 %s 无法支持变更 %s 的上线结论", id, sources), line)
				valid = false
			}
		}
		for _, id := range row.Sources {
			if !artifactSources[id] {
				addWeeklyFinding(evidence, "MISSING_CHANGE_SOURCE", fmt.Sprintf("成品缺少变更来源 %s 的引用", id), line)
				valid = false
			}
		}
		if valid {
			for _, receipt := range verified {
				evidence.Observations = append(evidence.Observations, fmt.Sprintf("项目 %s 的变更 %s，版本 %s（%s 合并），由回执 %s 确认在 %s 发布（%s）",
					row.Change.ProjectID, sources, row.Change.Version, row.Change.MergedAt.Format(time.RFC3339), receipt.SourceID,
					receipt.Environment, receipt.ReleasedAt.Format(time.RFC3339)))
				for _, id := range []string{row.Change.SourceID, receipt.SourceID} {
					if refs := localReferences[id]; len(refs) > 0 {
						evidence.Observations = append(evidence.Observations, fmt.Sprintf("%s 的本机来源为 %s", id, strings.Join(refs, "、")))
					}
				}
			}
		} else {
			repaired = strings.ReplaceAll(repaired, raw, fmt.Sprintf("- %s（%s｜来源：%s）", summary, weeklyPending, sources))
		}
	}
	for _, row := range rows {
		sources := strings.Join(row.Sources, ", ")
		if !seenSources[sources] {
			evidence.UnverifiedItems = append(evidence.UnverifiedItems, fmt.Sprintf("草稿未引用变更 %s（%s）", weeklySummary(row.Summary, in.ForbiddenTerms), sources))
			if evidence.Verdict == "pass" {
				evidence.Verdict = "warn"
			}
		}
	}
	return repaired
}

func weeklyReportFraming(line string, in BlindReviewInput, localSources bool) bool {
	switch line {
	case "", "# " + in.Task.Title, weeklyScopeLine(in.Task, in.TimeRangeLabel),
		"## 风险与待确认", "## 本周变更", "## 本地来源", "## 交付与授权边界",
		weeklyMissingTemplateNote, weeklyNoAvailableChanges, weeklyNoSourceRelease,
		weeklyNoBlockingRisk, weeklyNoConfirmedRelease, weeklyDeliveryBoundary:
		return true
	}
	if !localSources {
		return false
	}
	switch line {
	case "- 未读取到符合条件的文本文件。", "- 过去七天无提交记录。", "- 已达到本地读取上限，仅列出已读取部分。":
		return true
	}
	for _, ref := range in.Artifact.Sources {
		ref = redactTerms(ref, in.ForbiddenTerms)
		if (strings.HasPrefix(ref, "local-folder-") && line == "### 文件夹摘录（"+ref+"）") ||
			(strings.HasPrefix(ref, "local-git-") && line == "### Git 提交记录 · 过去七天（"+ref+"）") {
			return true
		}
	}
	return false
}

func parseWeeklyPending(line string) (summary, sources string, ok bool) {
	body, ok := strings.CutPrefix(line, "- ")
	if !ok {
		return "", "", false
	}
	body, ok = strings.CutSuffix(body, "）")
	if !ok {
		return "", "", false
	}
	const pendingMarker = "（" + weeklyPending + "｜来源："
	index := strings.LastIndex(body, pendingMarker)
	if index < 0 {
		return "", "", false
	}
	return body[:index], body[index+len(pendingMarker):], true
}

func parseWeeklyClaim(line string) (summary, sources, receipts string, ok bool) {
	body, ok := strings.CutPrefix(line, "- ")
	if !ok {
		return "", "", "", false
	}
	body, ok = strings.CutSuffix(body, "）")
	if !ok {
		return "", "", "", false
	}
	const releaseMarker = "（" + weeklyReleased + "｜来源："
	index := strings.LastIndex(body, releaseMarker)
	if index < 0 {
		return "", "", "", false
	}
	sources, receipts, ok = strings.Cut(body[index+len(releaseMarker):], "｜发布回执：")
	return body[:index], sources, receipts, ok && sources != "" && receipts != ""
}

func addWeeklyFinding(evidence *core.Evidence, code, message, line string) {
	evidence.Findings = append(evidence.Findings, core.EvidenceFinding{
		Severity:       "error",
		Code:           code,
		Message:        message,
		Snippet:        line,
		Recommendation: "核对变更与回执，缺少匹配证据时标记为待确认上线",
	})
	evidence.Verdict = "fail"
}
