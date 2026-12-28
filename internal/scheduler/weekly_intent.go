package scheduler

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

// A skill may supply a default layout. Only one complete directive in the
// selected Markdown body is accepted, outside fenced examples. The directive
// cannot alter permissions, sources, or the independent evidence checks.
func weeklySkillOrder(body string) (riskFirst, applies bool) {
	var fence byte
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			if fence == 0 {
				fence = line[0]
			} else if fence == line[0] {
				fence = 0
			}
			continue
		}
		if fence != 0 {
			continue
		}
		line = strings.TrimPrefix(line, "- ")
		value, ok := strings.CutPrefix(line, "默认周报顺序：")
		if !ok {
			continue
		}
		if applies || (value != "风险优先" && value != "变更优先") {
			return false, false
		}
		applies = true
		riskFirst = value == "风险优先"
	}
	return riskFirst, applies
}

func compileWeeklyIntent(task core.Task, rules []core.MemoryNode, hasTemplate, templateRiskFirst bool, sel skills.SelectionResult) (store.WeeklyIntentSnapshot, []core.MemoryNode, bool) {
	intent := store.WeeklyIntentSnapshot{
		ProjectID: weekly.ProjectID(task), CustomerID: weekly.CustomerID(task),
		AcceptanceCriteria: slices.Clone(task.AcceptanceCriteria),
		ReviewOnly:         weeklyReviewOnly.MatchString(task.Goal),
		SkillID:            sel.SelectedID,
		SkillVersion:       sel.SelectedVersion,
		SkillDigest:        sel.SelectedDigest,
		OrderSource:        "local_default",
	}
	for _, criterion := range task.AcceptanceCriteria {
		intent.ReviewOnly = intent.ReviewOnly || weeklyReviewOnly.MatchString(criterion)
	}
	if !hasTemplate {
		intent.MissingInputs = append(intent.MissingInputs, "adopted_weekly_template")
	}
	fallback := templateRiskFirst
	if hasTemplate {
		intent.OrderSource = "adopted_template"
	} else if riskFirst, applies := weeklySkillOrder(sel.Body); applies && sel.SelectedID != "" && sel.SelectedID != "none" {
		fallback = riskFirst
		intent.OrderSource = "skill_default"
		intent.SkillCondition = "weekly_changes_first"
		if riskFirst {
			intent.SkillCondition = "weekly_risks_first"
		}
	}
	conditionTask := task
	criteria := strings.Join(task.AcceptanceCriteria, "\n")
	if _, explicit := weekly.RequestedRiskOrder(task.Goal); !explicit {
		conditionTask.Goal = criteria
	}
	riskFirst, matched, conflict := resolveWeeklyRiskOrder(conditionTask, rules, fallback)
	intent.RiskFirst = riskFirst
	if _, explicit := weekly.RequestedRiskOrder(conditionTask.Goal); explicit {
		intent.OrderSource = "explicit"
	} else if conflict {
		intent.MissingInputs = append(intent.MissingInputs, "layout_rule_resolution")
	} else if len(matched) != 0 {
		intent.OrderSource = "project_rule"
		if matched[0].Scope == string(core.ScopePersonal) {
			intent.OrderSource = "personal_rule"
		}
	}
	if intent.OrderSource != "skill_default" || conflict {
		intent.SkillCondition = ""
	}
	return intent, matched, conflict
}

func safeWeeklyRules(rules []core.MemoryNode, terms []string) []core.MemoryNode {
	return slices.DeleteFunc(slices.Clone(rules), func(rule core.MemoryNode) bool {
		return weeklyRestrictedDraft(rule.Text, terms) || weeklyRestrictedDraft(rule.Title, terms)
	})
}

func bindWeeklyInputs(in *BlindReviewInput, allowedActions, preferenceSources []string) error {
	intent := in.WeeklyIntent
	if intent == nil {
		return nil
	}
	window := weekly.EvidenceWindow(in.Task, in.EvidenceAsOf)
	intent.Start, intent.End, intent.TimeZone = window.Start, window.End, window.TimeZone
	intent.EndExclusive = window.Exclusive
	if label := weekly.PeriodLabel(in.Task); label != "" {
		in.TimeRangeLabel = label
	}
	intent.AllowedActions = slices.Clone(allowedActions)
	intent.PreferenceSources = slices.Clone(preferenceSources)
	rows := weeklyReportRowsInWindow(in.Task, window, in.RawCommits, in.ReleaseReceipts, in.LocalSourceInput)
	if !slices.ContainsFunc(rows, func(row weeklyReportRow) bool { return len(row.Changes) > 0 }) {
		intent.MissingInputs = append(intent.MissingInputs, "structured_changes")
	}
	if slices.ContainsFunc(rows, func(row weeklyReportRow) bool { return len(row.Receipts) == 0 }) {
		intent.MissingInputs = append(intent.MissingInputs, "production_receipts")
	}
	encoded, err := json.Marshal([3][]string{in.RawCommits, in.LocalSourceInput, in.ReleaseReceipts})
	if err != nil {
		return err
	}
	intent.SourceDigest = fmt.Sprintf("%x", sha256.Sum256(encoded))
	return nil
}
