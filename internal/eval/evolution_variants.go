package eval

import (
	"slices"

	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/scheduler"
)

func replayVariants(inputs []replayInput, proposals []learning.EvolutionProposal) []ReplayVariant {
	baseline := ReplayVariant{Name: learning.WeeklyBaseline, Category: "no_change"}
	general := ReplayVariant{Name: learning.WeeklyGeneral, Category: learning.WorkflowCandidate, Operations: []string{"review_risks"}}
	domain := ReplayVariant{Name: learning.WeeklyDomain, Category: learning.WorkflowCandidate, Operations: []string{"review_evidence"}}
	for _, proposal := range proposals {
		variant := &general
		if proposal.Kind == learning.WeeklyDomain {
			variant = &domain
		}
		variant.Category = proposal.Type
		variant.Operations = []string{proposal.Operation}
		switch proposal.Operation {
		case "keep_baseline", "review_risks", "review_evidence":
		case "risk_first":
			variant.Layout = scheduler.WeeklyRisksFirst
		case "reuse_adopted_layout":
			variant.Layout = developmentLayout(inputs)
			if variant.Layout == "" {
				variant.Blocked = "no_consistent_confirmed_development_layout"
			}
		case "prefer_local_writer":
			variant.Blocked = "needs_exact_paired_writer_contrast"
		default:
			variant.Blocked = "unsupported_operation"
		}
	}
	composite := ReplayVariant{Name: learning.WeeklyComposite, Category: learning.WorkflowCandidate}
	for _, part := range []ReplayVariant{general, domain} {
		if part.Blocked != "" {
			composite.Blocked = part.Blocked
		}
		for _, operation := range part.Operations {
			if operation != "keep_baseline" && !slices.Contains(composite.Operations, operation) {
				composite.Operations = append(composite.Operations, operation)
			}
		}
		if part.Layout != "" {
			if composite.Layout != "" && composite.Layout != part.Layout {
				composite.Blocked = "conflicting_layout_candidates"
			}
			composite.Layout = part.Layout
		}
	}
	return []ReplayVariant{baseline, general, domain, composite}
}

func developmentLayout(inputs []replayInput) string {
	layout := ""
	for _, in := range inputs {
		if in.holdout || in.adoptedLayout == "" {
			continue
		}
		if layout != "" && layout != in.adoptedLayout {
			return ""
		}
		layout = in.adoptedLayout
	}
	return layout
}
