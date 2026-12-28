package scheduler

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

const (
	WeeklyRisksFirst   = "risks_first"
	WeeklyChangesFirst = "changes_first"
)

// WeeklyReplayLayout projects the authored first section to a layout enum.
// No part of the draft escapes the local freeze step.
func WeeklyReplayLayout(content string) string {
	for _, line := range strings.Split(strings.TrimSpace(content), "\n") {
		if !weeklyHeading.MatchString(line) || strings.HasPrefix(line, "# ") {
			continue
		}
		switch line {
		case "## 风险与待确认":
			return WeeklyRisksFirst
		case "## 本周变更":
			return WeeklyChangesFirst
		default:
			return ""
		}
	}
	return ""
}

func weeklyTrialMaySetOrder(intent store.WeeklyIntentSnapshot) bool {
	return (intent.OrderSource == "local_default" || intent.OrderSource == "skill_default") &&
		!slices.Contains(intent.MissingInputs, "layout_rule_resolution")
}

// EvaluateWeeklyReplayLayout executes the production local writer on an
// identifier-free document and applies the production first-section verifier.
// The expected order comes from the frozen task, an exact adoption, or an
// explicit correction bound to this historical artifact.
func EvaluateWeeklyReplayLayout(sample WeeklyEvolutionSample, order, expected string) (actual string, hardViolation, missedExpectedOrder bool) {
	requested := sample.RiskFirst
	if sample.LayoutMutable && order != "" {
		requested = order == WeeklyRisksFirst
	}
	task := core.Task{Title: "周报", Scope: "project:replay", Kind: core.TaskKindWeeklyReport}
	content := buildWeeklyReportDraft(task, nil, requested, true, "", nil, "", "")
	actual = WeeklyReplayLayout(content)
	if !sample.LayoutMutable {
		var evidence core.Evidence
		intent := store.WeeklyIntentSnapshot{RiskFirst: sample.RiskFirst}
		verifyWeeklyIntent(BlindReviewInput{Task: task, WeeklyIntent: &intent, Artifact: core.Artifact{Content: content}}, &evidence)
		hardViolation = evidence.Verdict == "fail"
	}
	return actual, hardViolation, expected != "" && expected != actual
}

// weeklyEvolutionLayout only changes the layout default of future local tasks.
// The normal verifier independently binds and checks the resulting draft.
func weeklyEvolutionLayout(ctx context.Context, db *store.Store, task core.Task, intent *store.WeeklyIntentSnapshot,
	cutoff time.Time, rawCommits, releaseReceipts, localSources, forbiddenTerms []string) (string, []string, error) {
	if !weeklyTrialMaySetOrder(*intent) {
		return "", nil, nil
	}
	trial, err := learning.LoadWeeklyTrial(ctx, db, weeklyProjectID(task), WeeklyEvolutionCustomer(task), task.CreatedAt)
	if err != nil || trial.Layout == "" || (trial.Layout == WeeklyRisksFirst) == intent.RiskFirst {
		return "", nil, err
	}
	if trial.Layout != WeeklyRisksFirst && trial.Layout != WeeklyChangesFirst {
		return "", nil, nil
	}
	if weeklyRestrictedDraft("## 风险与待确认\n## 本周变更", forbiddenTerms) {
		return "", nil, nil
	}
	_, sources, err := weeklyReplayProjection(task, weekly.EvidenceWindow(task, cutoff), rawCommits, releaseReceipts, localSources)
	if err != nil {
		return "", nil, nil
	}
	sources = append(sources, trial.Sources...)
	sources = append(sources, task.ID)
	available, err := learning.EvolutionSourcesAvailable(ctx, db, weeklyProjectID(task), sources)
	if err != nil || !available {
		return "", nil, err
	}
	intent.RiskFirst = trial.Layout == WeeklyRisksFirst
	intent.OrderSource = "evolution_trial"
	intent.SkillCondition = ""
	return trial.ID, sources, nil
}

func recordWeeklyDraftTrial(ctx context.Context, db *store.Store, task core.Task, runID, trialID, before, after string, draftSources, trialSources []string) error {
	if before == after {
		return nil
	}
	return learning.New(db).RecordExecution(ctx, learning.ExecutionEvent{
		ProjectID: weeklyProjectID(task), TaskID: task.ID, RevisionID: task.Revision, RunID: runID,
		StepID: "weekly-evolution-layout", Role: "workflow", ModelID: learning.WeeklyProgramVersion,
		SkillID: trialID, SkillVersion: learning.WeeklyProgramVersion, SkillDigest: learning.ExecutionDigest([]byte(WeeklyReplayLayout(after))),
		InputDigest: learning.ExecutionDigest([]byte(before)), OutputDigest: learning.ExecutionDigest([]byte(after)),
		Condition: "confirmed_weekly_layout", Kind: learning.ExecutionExecuted, SourceIDs: append(slices.Clone(draftSources), trialSources...),
	})
}
