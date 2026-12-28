package weekly

import (
	"context"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/store"
)

func ProjectID(task core.Task) string {
	if task.ProjectID != "" {
		return task.ProjectID
	}
	project, ok := strings.CutPrefix(task.Scope, "project:")
	if !ok {
		return ""
	}
	return project
}

var customerIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

func ValidCustomerID(value string) bool {
	return value == "" || customerIDPattern.MatchString(value)
}

func CustomerID(task core.Task) string {
	customer, _ := task.Metadata["customer_id"].(string)
	return customer
}

func InputsMatchTask(task core.Task, inputs *store.WeeklyReviewInputs) bool {
	if inputs == nil || inputs.Intent == nil {
		return CustomerID(task) == "" && (inputs == nil || inputs.Scope == task.Scope)
	}
	return inputs.Scope == task.Scope && inputs.Intent.ProjectID == ProjectID(task) && inputs.Intent.CustomerID == CustomerID(task)
}

func MemoryMatchesCustomer(task core.Task, node core.MemoryNode) bool {
	customer, bound := node.Metadata["customer_id"].(string)
	if bound {
		return customer == CustomerID(task)
	}
	if CustomerID(task) == "" {
		return true
	}
	_, fromCorrection := node.Metadata["correction_episode_id"]
	_, fromTask := node.Metadata["task_id"]
	return !fromCorrection && !fromTask && node.Result != "user_corrected"
}

func ForbiddenTerms(ctx context.Context, db *store.Store, task core.Task, inputs *store.WeeklyReviewInputs) ([]string, error) {
	policies, err := db.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
	if err != nil {
		return nil, err
	}
	terms := policy.ResolveEffectivePolicy(policies).ForbiddenTerms
	if inputs != nil {
		terms = append(terms, inputs.ForbiddenTerms...)
	}
	slices.Sort(terms)
	return slices.Compact(terms), nil
}

var percentEscape = regexp.MustCompile(`(?:%[0-9a-fA-F]{2})+`)

// RestrictedText checks both display text and encodings accepted by the
// Markdown/link renderer. Decode only valid percent escapes so an unrelated
// literal percent sign cannot hide an encoded value elsewhere in the text.
func RestrictedText(text string, terms []string) bool {
	var patterns []*regexp.Regexp
	for _, term := range terms {
		if term = strings.TrimSpace(term); term != "" {
			patterns = append(patterns, regexp.MustCompile("(?i)"+regexp.QuoteMeta(term)))
		}
	}
	if len(patterns) == 0 {
		return false
	}
	for {
		for _, pattern := range patterns {
			if pattern.MatchString(text) {
				return true
			}
		}
		decoded := html.UnescapeString(percentEscape.ReplaceAllStringFunc(text, decodePercent))
		if decoded == text {
			return false
		}
		text = decoded
	}
}

func decodePercent(value string) string {
	decoded, err := url.PathUnescape(value)
	if err != nil || !utf8.ValidString(decoded) {
		return value
	}
	return decoded
}

func ArtifactTextAllowed(artifact core.Artifact, terms []string) bool {
	return !RestrictedText(artifact.Title, terms) && !RestrictedText(artifact.Content, terms) &&
		!slices.ContainsFunc(artifact.Sources, func(source string) bool { return RestrictedText(source, terms) })
}

func OutputAllowed(ctx context.Context, db *store.Store, task core.Task, artifact core.Artifact) (bool, error) {
	if task.Kind != core.TaskKindWeeklyReport {
		return true, nil
	}
	if artifact.TaskID != task.ID || artifact.Scope != task.Scope {
		return false, nil
	}
	inputs, err := db.GetWeeklyReviewInputs(ctx, artifact.ID)
	if err != nil || !InputsMatchTask(task, inputs) {
		return false, err
	}
	terms, err := ForbiddenTerms(ctx, db, task, inputs)
	if err != nil {
		return false, err
	}
	return ArtifactTextAllowed(artifact, terms), nil
}
