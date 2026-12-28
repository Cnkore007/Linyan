package scheduler

import (
	"regexp"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
)

// Match explicit layout instructions, including the conversational wording used
// in local transcription. A later instruction can replace an earlier one.
const (
	weeklyLayoutVerb      = `(?:列出?|写|讲|说|放)`
	weeklyRiskPlacement   = `风险(?:(?:放|排|列)(?:在|到)?)?(?:最前(?:面)?|开头|第一(?:节|项)?|前置|优先|首列)`
	weeklyRiskInstruction = `(?:把)?` + weeklyRiskPlacement + `|(?:先|首先)(?:把)?` + weeklyLayoutVerb + `(?:一下)?风险|(?:最先|开头|第一节)(?:先)?(?:` + weeklyLayoutVerb + `|是)风险`
)

var weeklyOrderPhrases = regexp.MustCompile(`(?i)(?:不要|别|不再|不)(?:` + weeklyRiskInstruction + `)|` + weeklyRiskInstruction + `|先` + weeklyLayoutVerb + `(?:一下)?变更|变更前置|风险后置|(?:don't|do not) (?:put|list|show) risks? first|risks? first|(?:changes?|updates?) first`)

var weeklyChangesFirst = regexp.MustCompile(`(?i)^(?:不要|别|不|don't|do not)|变更|后置|changes?|updates?`)

var weeklyReviewOnly = regexp.MustCompile(`(?i)仅供审阅|只供审阅|只(?:留|给我|要)(?:看|审阅|(?:本地|本机)?草稿)|仅(?:给我|保存|留)(?:看|审阅|(?:本地|本机)?草稿)|先给我看|(?:别|不要|不用|暂不|先不|不必)(?:对外|向外|直接)?(?:发(?:送|布)?|外发|提交)|(?:review only|for review only|(?:do not|don't) (?:send|publish))`)

func weeklyRiskOrder(text string) (riskFirst, applies bool) {
	matches := weeklyOrderPhrases.FindAllStringIndex(text, -1)
	for i := len(matches) - 1; i >= 0; i-- {
		start, end := matches[i][0], matches[i][1]
		phrase := text[start:end]
		if strings.HasSuffix(phrase, "优先") && strings.HasPrefix(text[end:], "级") {
			continue
		}
		return !weeklyChangesFirst.MatchString(phrase), true
	}
	return false, false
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
