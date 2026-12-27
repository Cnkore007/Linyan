package scheduler

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/store"
)

func saveWeeklyReviewInputs(ctx context.Context, db *store.Store, in BlindReviewInput) error {
	if in.Task.Kind != core.TaskKindWeeklyReport {
		return nil
	}
	return db.InsertWeeklyReviewInputs(ctx, in.Artifact.ID, store.WeeklyReviewInputs{
		Scope: in.Task.Scope, AsOf: in.EvidenceAsOf, RawCommits: in.RawCommits,
		LocalSourceInput: in.LocalSourceInput, ReleaseReceipts: in.ReleaseReceipts,
		ForbiddenTerms: in.ForbiddenTerms, TimeRangeLabel: in.TimeRangeLabel, MissingTemplate: in.MissingTemplate,
	})
}

// ReviewEditedWeeklyDraft checks an edited version using the original run's evidence
// snapshot and current task restrictions. It runs within the same draft transaction.
func ReviewEditedWeeklyDraft(ctx context.Context, tx *store.Store, artifact core.Artifact) error {
	task, err := tx.GetTask(ctx, artifact.TaskID)
	if err != nil || task == nil || task.Kind != core.TaskKindWeeklyReport {
		return err
	}
	inputs, err := tx.GetWeeklyReviewInputs(ctx, artifact.ID)
	if err != nil || inputs == nil || inputs.Scope != task.Scope || artifact.Scope != task.Scope {
		return err
	}
	policies, err := tx.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
	if err != nil {
		return err
	}
	forbidden := append(inputs.ForbiddenTerms, policy.ResolveEffectivePolicy(policies).ForbiddenTerms...)
	sort.Strings(forbidden)
	forbidden = slices.Compact(forbidden)
	now := time.Now().UTC()
	grant := policy.BuildReviewerGrant(*task, artifact.RunID, []string{artifact.ID}, now)
	grant.ID += fmt.Sprintf("-artifact-%s-v%d", artifact.ID, artifact.Version)
	evidence, _, err := RunBlindVerification(BlindReviewInput{
		Task: *task, Grant: grant, Artifact: artifact, RawCommits: inputs.RawCommits,
		LocalSourceInput: inputs.LocalSourceInput, ReleaseReceipts: inputs.ReleaseReceipts, EvidenceAsOf: inputs.AsOf,
		ForbiddenTerms: forbidden, TimeRangeLabel: inputs.TimeRangeLabel, MissingTemplate: inputs.MissingTemplate,
	})
	if err != nil {
		return err
	}
	if err := tx.UpsertGrant(ctx, grant); err != nil {
		return err
	}
	return tx.InsertEvidence(ctx, evidence)
}
