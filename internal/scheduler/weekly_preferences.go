package scheduler

import (
	"regexp"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

var weeklyReviewOnly = regexp.MustCompile(`(?i)仅供审阅|只供审阅|只(?:留|给我|要)(?:看|过目|审阅|(?:本地|本机)?草稿)|仅(?:给我|保存|留)(?:看|审阅|(?:本地|本机)?草稿)|先给我(?:看|过目)|(?:别|不要|不用|暂不|先不|不必|不准|禁止)(?:对外|向外|直接)?(?:发(?:送|布)?|外发|提交)|(?:review only|for review only|(?:do not|don't) (?:send|publish))`)

func resolveWeeklyRiskOrder(task core.Task, rules []core.MemoryNode, templateRiskFirst bool) (riskFirst bool, matched []core.MemoryNode, conflict bool) {
	if riskFirst, explicit := weekly.RequestedRiskOrder(task.Goal); explicit {
		return riskFirst, nil, false
	}
	for _, scope := range []string{task.Scope, string(core.ScopePersonal)} {
		for _, rule := range rules {
			if rule.Scope != scope || rule.RevokedAt != nil || rule.SupersededBy != "" {
				continue
			}
			if !weekly.MemoryMatchesCustomer(task, rule) {
				continue
			}
			order, applies := weekly.RequestedRiskOrder(rule.Text)
			if !applies {
				continue
			}
			if len(matched) == 0 {
				riskFirst = order
			} else if order != riskFirst {
				conflict = true
			}
			matched = append(matched, rule)
		}
		if len(matched) != 0 {
			break
		}
	}
	if len(matched) == 0 || conflict {
		riskFirst = templateRiskFirst
	}
	return riskFirst, matched, conflict
}
