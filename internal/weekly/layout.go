package weekly

import (
	"regexp"
	"strings"
)

// Match explicit layout instructions, including the conversational wording used
// in local transcription. A later instruction can replace an earlier one.
const (
	weeklyLayoutVerb      = `(?:列出?|写|讲|说|放)`
	weeklyRiskPlacement   = `风险(?:(?:放|排|列|移|挪)(?:在|到)?)?(?:最前(?:面)?|前面|开头|第一(?:节|项)?|前置|优先|首列|先` + weeklyLayoutVerb + `)`
	weeklyRiskInstruction = `(?:把)?` + weeklyRiskPlacement + `|(?:先|首先)(?:把)?` + weeklyLayoutVerb + `(?:一下)?风险|(?:最先|开头|第一节)(?:先)?(?:` + weeklyLayoutVerb + `|是)风险`
)

var weeklyOrderPhrases = regexp.MustCompile(`(?i)(?:不要|别|不再|不)(?:` + weeklyRiskInstruction + `)|` + weeklyRiskInstruction + `|先` + weeklyLayoutVerb + `(?:一下)?变更|变更前置|风险后置|(?:don't|do not) (?:put|list|show) risks? first|risks? first|(?:changes?|updates?) first`)

var weeklyChangesFirst = regexp.MustCompile(`(?i)^(?:不要|别|不|don't|do not)|变更|后置|changes?|updates?`)

// RequestedRiskOrder returns the last explicit weekly layout instruction.
func RequestedRiskOrder(text string) (riskFirst, applies bool) {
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
