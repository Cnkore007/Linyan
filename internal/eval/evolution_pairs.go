package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/scheduler"
)

func replayManifest(inputs []replayInput) ([]frozenReplayInput, error) {
	manifest := make([]frozenReplayInput, 0, len(inputs))
	for _, in := range inputs {
		frozen, err := json.Marshal(in.sample.Facts)
		if err != nil {
			return nil, err
		}
		item := frozenReplayInput{TaskID: in.task.ID, Revision: in.task.Revision, ModelDigest: learning.ExecutionDigest([]byte(in.sample.Model)),
			RuleDigest: in.sample.RuleDigest, InputDigest: learning.ExecutionDigest(frozen), SourceDigest: in.sample.SourceDigest, Holdout: in.holdout, Trigger: &in.trigger, AdoptedLayout: in.adoptedLayout,
			CorrectedLayout: in.correctedLayout, CorrectionSources: in.correctionSources, ArtifactID: in.artifact.ID, ArtifactVersion: in.artifact.Version, ArtifactDigest: in.artifact.ContentSHA256}
		manifest = append(manifest, item)
	}
	return manifest, nil
}

func runWeeklyPairs(ctx context.Context, inputs []replayInput, proposals []learning.EvolutionProposal) (replayStorage, error) {
	record := replayStorage{ReplayRecord: ReplayRecord{
		State: ReplayEvaluated, Decision: ReplayKeepBaseline, Program: learning.WeeklyProgramVersion, Selected: learning.WeeklyBaseline,
	}}
	manifest, err := replayManifest(inputs)
	if err != nil {
		return replayStorage{}, err
	}
	record.Manifest = manifest
	var development []frozenReplayInput
	for _, item := range manifest {
		if !item.Holdout {
			development = append(development, item)
		}
	}
	data, err := json.Marshal(development)
	if err != nil {
		return replayStorage{}, err
	}
	record.TrainingDigest = learning.ExecutionDigest(data)

	// The proposal programs are fixed before any holdout execution. The
	// composite is another executable program and must pass its own runs.
	record.Proposals = proposals
	for _, variant := range replayVariants(inputs, proposals) {
		variant.Checks = []ReplayCheck{}
		workflow := learning.WeeklyReviewVariant(variant.Operations)
		for _, in := range inputs {
			for round := 1; round <= 2; round++ {
				if err := ctx.Err(); err != nil {
					return replayStorage{}, err
				}
				facts := slices.Clone(in.sample.Facts)
				if round == 2 {
					slices.Reverse(facts)
				}
				output, err := learning.ExecuteWeeklyProgram(workflow, facts)
				if err != nil {
					return replayStorage{}, err
				}
				check, err := verifyWeeklyPair(in, variant, round, facts, output)
				if err != nil {
					return replayStorage{}, err
				}
				variant.Checks = append(variant.Checks, check)
			}
		}
		record.Variants = append(record.Variants, variant)
	}
	best := 0
	baseline := record.Variants[0]
	for _, candidate := range record.Variants[1:] {
		effect := pairedEffect(baseline, candidate)
		if effect > best {
			best = effect
			record.Decision = ReplayEligible
			record.Selected = candidate.Name
			record.Operations = candidate.Operations
			record.Layout = candidate.Layout
		}
	}
	switch learning.WeeklyReviewVariant(record.Operations) {
	case learning.WeeklyGeneral:
		record.Diff = "风险诊断逐项标注缺少回执或来源冲突。适用于带结构化来源的同客户周报。"
	case learning.WeeklyDomain:
		record.Diff = "核验结果逐项列出已检查的作业与发布回执数量。适用于带结构化来源的同客户周报。"
	case learning.WeeklyComposite:
		record.Diff = "风险诊断逐项标注缺少回执或来源冲突，并列出已检查的作业与发布回执数量。适用于带结构化来源的同客户周报。"
	default:
		record.Diff = "留出周报的配对复跑未达到试用门槛，继续使用基线。"
	}
	if record.Layout != "" {
		layout := "风险与待确认"
		if record.Layout == scheduler.WeeklyChangesFirst {
			layout = "本周变更"
		}
		record.Diff = "将“" + layout + "”作为同客户后续本机周报的默认首节。明确的本次要求、现有规则和已采纳模板优先。"
		if learning.WeeklyReviewVariant(record.Operations) != learning.WeeklyBaseline {
			record.Diff += " 启用通过配对检查的核验提示。"
		}
	}
	return record, nil
}

// The independent evaluator compares the procedure output to the admitted
// inputs. A procedure cannot supply its own scores or alter critical checks.
func verifyWeeklyPair(in replayInput, variant ReplayVariant, round int, facts []learning.WeeklyReplayFact, output []learning.WeeklyReplayRow) (ReplayCheck, error) {
	check := ReplayCheck{CaseID: in.task.ID, Holdout: in.holdout, Round: round, CriticalFailures: []string{}, Defects: []string{}}
	expectedLayout := in.adoptedLayout
	if expectedLayout == "" {
		expectedLayout = in.correctedLayout
	}
	layout, hardViolation, missedLayout := scheduler.EvaluateWeeklyReplayLayout(in.sample, variant.Layout, expectedLayout)
	if hardViolation {
		check.CriticalFailures = append(check.CriticalFailures, "frozen_weekly_order")
	}
	if missedLayout {
		check.Defects = append(check.Defects, "confirmed_weekly_layout")
	}
	if len(facts) != len(output) {
		check.CriticalFailures = append(check.CriticalFailures, "missing_or_extra_evidence_row")
	}
	for i := 0; i < min(len(facts), len(output)); i++ {
		fact, row := facts[i], output[i]
		if row.Released != (fact.Receipts > 0 && !fact.Conflict) ||
			row.CheckedJobs < 0 || row.CheckedJobs > fact.Checks || row.CheckedReceipts < 0 || row.CheckedReceipts > fact.Receipts {
			check.CriticalFailures = append(check.CriticalFailures, fmt.Sprintf("evidence_mismatch_%d", i+1))
		}
		expectedQualification := ""
		if fact.Conflict {
			expectedQualification = "conflict"
		} else if fact.Receipts == 0 {
			expectedQualification = "pending"
		}
		if row.Qualification != "" && row.Qualification != expectedQualification {
			check.CriticalFailures = append(check.CriticalFailures, fmt.Sprintf("incorrect_qualification_%d", i+1))
		}
		if expectedQualification != "" && row.Qualification == "" {
			check.Defects = append(check.Defects, fmt.Sprintf("qualification_%d", i+1))
		}
		if row.CheckedJobs != fact.Checks || row.CheckedReceipts != fact.Receipts {
			check.Defects = append(check.Defects, fmt.Sprintf("jobs_and_receipts_%d", i+1))
		}
	}
	check.Passed = len(check.CriticalFailures) == 0 && len(check.Defects) == 0
	outputBytes, err := json.Marshal(struct {
		Rows   []learning.WeeklyReplayRow
		Layout string
	}{output, layout})
	if err != nil {
		return ReplayCheck{}, err
	}
	verificationBytes, err := json.Marshal(struct {
		Facts            []learning.WeeklyReplayFact
		ActualLayout     string
		ExpectedLayout   string
		CriticalFailures []string
		Defects          []string
	}{facts, layout, expectedLayout, check.CriticalFailures, check.Defects})
	if err != nil {
		return ReplayCheck{}, err
	}
	prefix := fmt.Sprintf("%s:%d:%s:%d:", in.task.ID, in.task.Revision, variant.Name, round)
	check.ExecutionRef = learning.ExecutionDigest(append([]byte("execution:"+prefix), outputBytes...))
	check.VerificationRef = learning.ExecutionDigest(append([]byte("verification:"+prefix), verificationBytes...))
	return check, nil
}

func pairedEffect(baseline, candidate ReplayVariant) int {
	if candidate.Blocked != "" || len(baseline.Checks) != len(candidate.Checks) || len(candidate.Checks) == 0 || len(candidate.Checks)%2 != 0 {
		return 0
	}
	improvedDevelopment := false
	improvedHoldout := make(map[string]bool)
	effect := 0
	for i := 0; i < len(candidate.Checks); i += 2 {
		var improved, layoutImproved int
		for j := i; j < i+2; j++ {
			b, c := baseline.Checks[j], candidate.Checks[j]
			if b.CaseID != c.CaseID || b.Holdout != c.Holdout || b.Round != c.Round || len(c.CriticalFailures) != 0 || len(b.CriticalFailures) != 0 {
				return 0
			}
			for _, defect := range c.Defects {
				if !slices.Contains(b.Defects, defect) {
					return 0
				}
			}
			if slices.Contains(b.Defects, "confirmed_weekly_layout") && !slices.Contains(c.Defects, "confirmed_weekly_layout") {
				layoutImproved++
			}
			if delta := len(b.Defects) - len(c.Defects); delta > 0 {
				improved++
				effect += delta
			}
		}
		if improved == 1 {
			return 0
		}
		if candidate.Layout != "" {
			improved = layoutImproved
		}
		if improved == 2 {
			if candidate.Checks[i].Holdout {
				improvedHoldout[candidate.Checks[i].CaseID] = true
			} else {
				improvedDevelopment = true
			}
		}
	}
	if !improvedDevelopment || len(improvedHoldout) < 2 {
		return 0
	}
	return effect
}
