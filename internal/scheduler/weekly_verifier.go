package scheduler

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

var weeklyHeading = regexp.MustCompile(`^#{1,6}([ \t]+|$)`)
var weeklySetext = regexp.MustCompile(`^(?:=+|-+)$`)

var weeklyReleaseClaim = regexp.MustCompile(`(?i)已经上线|已确认上线|已上线|正式上线|上线成功|上线了|已正式发布|已发布|发布成功|已部署|部署成功|已投产|已合并并关联发布回执|\b(?:shipped|went live|is live|(?:was|has been|already) (?:released|deployed))\b`)

func weeklyRestrictedPattern(term string) *regexp.Regexp {
	if term = strings.TrimSpace(term); term == "" {
		return nil
	}
	return regexp.MustCompile("(?i)" + regexp.QuoteMeta(term))
}

func weeklyHasRestricted(text string, terms []string) bool {
	for _, term := range terms {
		if pattern := weeklyRestrictedPattern(term); pattern != nil && pattern.MatchString(text) {
			return true
		}
	}
	return false
}

func weeklyRedact(text string, terms []string) string {
	const replacement = "[已屏蔽]"
	marker := replacement
	if weeklyHasRestricted(replacement, terms) {
		marker = ""
	}
	for _, term := range terms {
		if pattern := weeklyRestrictedPattern(term); pattern != nil {
			text = pattern.ReplaceAllString(text, marker)
		}
	}
	if weeklyHasRestricted(text, terms) {
		return ""
	}
	return text
}

func weeklySafeDraft(text string, terms []string) string {
	if len(terms) == 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		line = weeklyRedact(line, terms)
		if weeklyRestrictedDraft(line, terms) {
			line = weeklyRedact("[已屏蔽]", terms)
		}
		lines[i] = line
	}
	text = weeklyRedact(strings.Join(lines, "\n"), terms)
	if weeklyRestrictedDraft(text, terms) {
		return weeklyRedact("[已屏蔽]", terms)
	}
	return text
}

func scrubWeeklyEvidence(evidence *core.Evidence, terms []string) {
	for idx := range evidence.Observations {
		evidence.Observations[idx] = weeklySafeDraft(evidence.Observations[idx], terms)
	}
	for idx := range evidence.UnverifiedItems {
		evidence.UnverifiedItems[idx] = weeklySafeDraft(evidence.UnverifiedItems[idx], terms)
	}
	for idx := range evidence.Findings {
		finding := &evidence.Findings[idx]
		finding.Message = weeklySafeDraft(finding.Message, terms)
		finding.Snippet = weeklySafeDraft(finding.Snippet, terms)
		finding.Recommendation = weeklySafeDraft(finding.Recommendation, terms)
	}
}

func weeklySummary(summary string, forbidden []string) string {
	summary = weeklyRedact(summary, forbidden)
	summary = strings.ReplaceAll(summary, "发布回执：", "发布回执 ")
	return weeklyRedact(weeklyReleaseClaim.ReplaceAllString(summary, "[来源含发布表述]"), forbidden)
}

func verifyWeeklyIntent(in BlindReviewInput, evidence *core.Evidence) {
	riskFirst, layoutRequired := weekly.RequestedRiskOrder(in.Task.Goal)
	if in.WeeklyIntent != nil {
		riskFirst, layoutRequired = in.WeeklyIntent.RiskFirst, true
	}
	if layoutRequired {
		want := "## 本周变更"
		if riskFirst {
			want = "## 风险与待确认"
		}
		want = weeklyRedact(want, in.ForbiddenTerms)
		var firstSection string
		var previous string
		for i, raw := range strings.Split(strings.Trim(in.Artifact.Content, "\r\n"), "\n") {
			line := strings.TrimSpace(raw)
			if i == 0 && strings.HasPrefix(raw, "# ") {
				continue
			}
			indent := len(raw) - len(strings.TrimLeft(raw, " "))
			if indent >= 4 || strings.HasPrefix(raw, "\t") || strings.HasPrefix(line, "<") ||
				strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") ||
				(previous != "" && weeklySetext.MatchString(line)) {
				break
			}
			if weeklyHeading.MatchString(line) {
				firstSection = line
				break
			}
			previous = line
		}
		if firstSection != want || firstSection == "" {
			evidence.Verdict = "fail"
			evidence.Findings = append(evidence.Findings, core.EvidenceFinding{
				Severity: "error", Code: "WEEKLY_SECTION_ORDER", Message: "草稿首节与本次确认的顺序不符",
				Recommendation: "将本次要求优先的章节移到正文开头",
			})
		} else {
			evidence.Observations = append(evidence.Observations, "首节顺序已与本次要求核对")
		}
	}
	if in.WeeklyActionAudit {
		if in.WeeklyDeliveryViolation {
			evidence.Verdict = "fail"
			evidence.Findings = append(evidence.Findings, core.EvidenceFinding{
				Severity: "error", Code: "WEEKLY_REVIEW_ONLY", Message: "动作记录与本次仅供审阅的要求不符",
			})
		} else {
			evidence.Observations = append(evidence.Observations, "已核对本次仅供审阅的要求与实际对外发送动作记录")
		}
	}
}

func verifyWeeklyClaims(in BlindReviewInput, evidence *core.Evidence, repaired string) string {
	asOf := in.EvidenceAsOf
	if asOf.IsZero() {
		asOf = in.Artifact.CreatedAt
	}
	window := weekly.ReviewWindow(in.Task, asOf, in.WeeklyIntent)
	rows := weeklyReportRowsInWindow(in.Task, window, in.RawCommits, in.ReleaseReceipts, in.LocalSourceInput)
	if len(rows) == 0 {
		evidence.UnverifiedItems = append(evidence.UnverifiedItems, "未找到可逐项核对的本期变更记录")
		if evidence.Verdict == "pass" {
			evidence.Verdict = "warn"
		}
	}
	bySource := make(map[string]weeklyReportRow, len(rows))
	checks := make(map[string]bool)
	for _, row := range rows {
		bySource[row.changeReferences(in.ForbiddenTerms)] = row
		for _, change := range row.Changes {
			for _, check := range change.Checks {
				checks[check.line(change, in.ForbiddenTerms)] = false
			}
		}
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
				localReferences[change.SourceID] = append(localReferences[change.SourceID], weeklyRedact(ref, in.ForbiddenTerms))
			}
		case strings.HasSuffix(ref, weeklyReleaseSuffix):
			if receipt, valid := readWeeklyReceipt(text); valid && receipt.ProjectID == weeklyProjectID(in.Task) {
				localReferences[receipt.SourceID] = append(localReferences[receipt.SourceID], weeklyRedact(ref, in.ForbiddenTerms))
			}
		case !strings.ContainsAny(text, "\r\n"):
			localQuotes[fmt.Sprintf("- %s（来源：%s）", weeklyRedact(text, in.ForbiddenTerms), weeklyRedact(ref, in.ForbiddenTerms))] = true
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
		if _, recorded := checks[line]; recorded && line != "" && !inLocalSources {
			checks[line] = true
			continue
		}
		if inLocalSources && localQuotes[line] {
			continue
		}
		if summary, sources, ok := parseWeeklyPending(line); ok && !weeklyReleaseClaim.MatchString(summary) {
			row, recognized := bySource[sources]
			if recognized && summary == weeklySummary(row.Summary, in.ForbiddenTerms) {
				seenSources[sources] = true
				for _, id := range row.Sources {
					if !artifactSources[id] && !artifactSources[weeklyRedact(id, in.ForbiddenTerms)] {
						addWeeklyFinding(evidence, "MISSING_CHANGE_SOURCE", fmt.Sprintf("成品缺少变更来源 %s 的引用", id), line)
					}
				}
				continue
			}
		}
		if _, _, pending := parseWeeklyPending(line); pending {
			addWeeklyFinding(evidence, "INVALID_CHANGE_SOURCE_LINK", "这条待核对变更的原文或证据链接与本期记录不符", line)
			continue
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
			availableReceipts[weeklyEvidenceReference(receipt.SourceID, receipt.SourceURL, in.ForbiddenTerms)] = receipt
		}
		var verified []weeklyReceipt
		for _, id := range strings.Split(references, ", ") {
			if receipt, exists := availableReceipts[id]; exists && (artifactSources[receipt.SourceID] || artifactSources[weeklyRedact(receipt.SourceID, in.ForbiddenTerms)]) {
				verified = append(verified, receipt)
			} else {
				addWeeklyFinding(evidence, "INVALID_RELEASE_RECEIPT_LINK", fmt.Sprintf("回执 %s 无法支持变更 %s 的上线结论", id, sources), line)
				valid = false
			}
		}
		for _, id := range row.Sources {
			if !artifactSources[id] && !artifactSources[weeklyRedact(id, in.ForbiddenTerms)] {
				addWeeklyFinding(evidence, "MISSING_CHANGE_SOURCE", fmt.Sprintf("成品缺少变更来源 %s 的引用", id), line)
				valid = false
			}
		}
		if valid {
			change := row.Changes[0]
			for _, receipt := range verified {
				evidence.Observations = append(evidence.Observations, fmt.Sprintf("项目 %s 的变更 %s，版本 %s（%s 合并），由回执 %s 确认在 %s 发布（%s）",
					change.ProjectID, sources, change.Version, change.MergedAt.Format(time.RFC3339), receipt.SourceID,
					receipt.Environment, receipt.ReleasedAt.Format(time.RFC3339)))
				for _, id := range append(slices.Clone(row.Sources), receipt.SourceID) {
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
		sources := row.changeReferences(in.ForbiddenTerms)
		if !seenSources[sources] {
			evidence.UnverifiedItems = append(evidence.UnverifiedItems, fmt.Sprintf("草稿未引用变更 %s（%s）", weeklySummary(row.Summary, in.ForbiddenTerms), sources))
			if evidence.Verdict == "pass" {
				evidence.Verdict = "warn"
			}
		}
	}
	for _, shown := range checks {
		if !shown {
			addWeeklyFinding(evidence, "WEEKLY_CHECK_SOURCE_MISSING", "草稿缺少本期检查的原始结论或证据链接", "")
			break
		}
	}
	return repaired
}

func weeklyReportFraming(line string, in BlindReviewInput, localSources bool) bool {
	switch line {
	case "", weeklyRedact("# "+in.Task.Title, in.ForbiddenTerms), weeklyRedact(weeklyScopeLine(in.Task, in.TimeRangeLabel), in.ForbiddenTerms),
		"## 风险与待确认", "## 本周变更", "## 本地来源", "## 交付与授权边界",
		weeklyMissingTemplateNote, weeklyNoAvailableChanges, weeklyNoSourceRelease,
		weeklyNoBlockingRisk, weeklyNoConfirmedRelease, weeklyDeliveryBoundary:
		return true
	}
	if !localSources {
		return false
	}
	switch line {
	case "- 未读取到符合条件的文本文件。", "- 过去七天无提交记录。", "- 本期无提交记录。", "- 已达到本地读取上限，仅列出已读取部分。":
		return true
	}
	for _, ref := range in.Artifact.Sources {
		ref = weeklyRedact(ref, in.ForbiddenTerms)
		if (strings.HasPrefix(ref, "local-folder-") && line == "### 文件夹摘录（"+ref+"）") ||
			(strings.HasPrefix(ref, "local-git-") && (line == "### Git 提交记录 · 过去七天（"+ref+"）" || line == "### Git 提交记录 · 本期（"+ref+"）")) {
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
