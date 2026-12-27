package scheduler

import (
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
)

func weeklyRiskOrder(text string) (riskFirst, applies bool) {
	// A negated instruction must not also match its positive spelling.
	negative := []string{"不要先列风险", "不要先写风险", "不先列风险", "不先写风险", "不要风险前置", "不再风险前置"}
	for _, phrase := range negative {
		text = strings.ReplaceAll(text, phrase, "风险后置")
	}
	first := len(text)
	for _, phrase := range []string{"先列风险", "先写风险", "风险前置"} {
		if index := strings.Index(text, phrase); index >= 0 && index < first {
			first, riskFirst, applies = index, true, true
		}
	}
	for _, phrase := range []string{"先列变更", "先写变更", "变更前置", "风险后置"} {
		if index := strings.Index(text, phrase); index >= 0 && index < first {
			first, riskFirst, applies = index, false, true
		}
	}
	return riskFirst, applies
}

func resolveWeeklyRiskOrder(task core.Task, rules []core.MemoryNode, templateRiskFirst bool) (riskFirst bool, matched []core.MemoryNode, conflict bool) {
	if riskFirst, explicit := weeklyRiskOrder(task.Goal); explicit {
		return riskFirst, nil, false
	}
	for _, rule := range rules {
		order, applies := weeklyRiskOrder(rule.Text)
		if !applies {
			continue
		}
		if len(matched) == 0 {
			riskFirst = order
		} else if rule.Scope != matched[0].Scope {
			break
		} else if order != riskFirst {
			conflict = true
		}
		matched = append(matched, rule)
	}
	if len(matched) == 0 || conflict {
		riskFirst = templateRiskFirst
	}
	return riskFirst, matched, conflict
}
