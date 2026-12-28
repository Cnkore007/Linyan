package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

func saveWeeklyReviewInputs(ctx context.Context, db *store.Store, in BlindReviewInput) error {
	if in.Task.Kind != core.TaskKindWeeklyReport {
		return nil
	}
	return db.InsertWeeklyReviewInputs(ctx, in.Artifact.ID, store.WeeklyReviewInputs{
		Intent: in.WeeklyIntent,
		Scope:  in.Task.Scope, Goal: &in.Task.Goal, TaskRevision: in.Task.Revision, AsOf: in.EvidenceAsOf, RawCommits: in.RawCommits,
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
	if err != nil {
		return err
	}
	if artifact.Scope != task.Scope || !weekly.InputsMatchTask(*task, inputs) {
		return store.ErrDraftNotFound
	}
	forbidden, err := weeklyEditRestrictions(ctx, tx, *task, inputs)
	if err != nil {
		return err
	}
	if !weekly.ArtifactTextAllowed(artifact, forbidden) {
		return ErrWeeklyRestrictedDraft
	}
	if inputs == nil {
		return nil
	}
	if inputs.TaskRevision > 0 && inputs.TaskRevision != task.Revision {
		return store.ErrDraftConflict
	}
	if inputs.Goal != nil {
		task.Goal = *inputs.Goal
	}
	if inputs.TaskRevision > 0 {
		task.Revision = inputs.TaskRevision
	}
	now := time.Now().UTC()
	grant := policy.BuildReviewerGrant(*task, artifact.RunID, []string{artifact.ID}, now)
	grant.ID += fmt.Sprintf("-artifact-%s-v%d", artifact.ID, artifact.Version)
	review := BlindReviewInput{
		Task: *task, Grant: grant, Artifact: artifact, RawCommits: inputs.RawCommits,
		LocalSourceInput: inputs.LocalSourceInput, ReleaseReceipts: inputs.ReleaseReceipts, EvidenceAsOf: inputs.AsOf,
		ForbiddenTerms: forbidden, TimeRangeLabel: inputs.TimeRangeLabel, MissingTemplate: inputs.MissingTemplate,
		WeeklyIntent: inputs.Intent,
	}
	if err := loadWeeklyActionAudit(ctx, tx, &review); err != nil {
		return err
	}
	evidence, _, err := RunBlindVerification(review)
	if err != nil {
		return err
	}
	if err := tx.UpsertGrant(ctx, grant); err != nil {
		return err
	}
	if err := tx.InsertEvidence(ctx, evidence); err != nil {
		return err
	}
	if projectID := weekly.ProjectID(*task); projectID != "" && task.ActiveRunID == artifact.RunID {
		previous, err := tx.GetDraftVersion(ctx, task.ID, artifact.ID, artifact.Version-1)
		if err != nil {
			return err
		}
		return learning.New(tx).RecordExecutionFeedback(ctx, projectID, task.ID, task.Revision,
			learning.ExecutionEdited, previous.ContentSHA256, artifact.ID)
	}
	return nil
}

// ErrWeeklyRestrictedDraft reports only the issue class and never the matched term.
var ErrWeeklyRestrictedDraft = errors.New("草稿含受限词语，请删除后再保存或预览")

func weeklyRestrictedDraft(content string, terms []string) bool {
	return weekly.RestrictedText(content, terms)
}

func weeklyEditRestrictions(ctx context.Context, db *store.Store, task core.Task, inputs *store.WeeklyReviewInputs) ([]string, error) {
	return weekly.ForbiddenTerms(ctx, db, task, inputs)
}

// WeeklyOutputAllowed checks scope and current plus frozen restrictions before
// a caller exposes an exact artifact or sends it to a playback engine.
func WeeklyOutputAllowed(ctx context.Context, db *store.Store, task core.Task, artifact core.Artifact) (bool, error) {
	return weekly.OutputAllowed(ctx, db, task, artifact)
}

// CheckWeeklyEditPreview protects both sides of the server-returned diff.
func CheckWeeklyEditPreview(ctx context.Context, db *store.Store, taskID string, preview store.DraftPreview) error {
	task, err := db.GetTask(ctx, taskID)
	if err != nil || task == nil || task.Kind != core.TaskKindWeeklyReport {
		return err
	}
	for _, change := range preview.Changes {
		inputs, err := db.GetWeeklyReviewInputs(ctx, change.ArtifactID)
		if err != nil {
			return err
		}
		if !weekly.InputsMatchTask(*task, inputs) {
			return store.ErrDraftNotFound
		}
		if inputs != nil && inputs.TaskRevision > 0 && inputs.TaskRevision != task.Revision {
			return store.ErrDraftConflict
		}
		forbidden, err := weeklyEditRestrictions(ctx, db, *task, inputs)
		if err != nil {
			return err
		}
		if weeklyRestrictedDraft(change.Before, forbidden) || weeklyRestrictedDraft(change.After, forbidden) || weeklyRestrictedDraft(change.Title, forbidden) {
			return ErrWeeklyRestrictedDraft
		}
	}
	return nil
}

func loadWeeklyActionAudit(ctx context.Context, db *store.Store, in *BlindReviewInput) error {
	reviewOnly := weeklyReviewOnly.MatchString(in.Task.Goal)
	if in.WeeklyIntent != nil {
		reviewOnly = in.WeeklyIntent.ReviewOnly
	}
	if in.Task.Kind != core.TaskKindWeeklyReport || !reviewOnly {
		return nil
	}
	actions, err := db.ListActionsByTask(ctx, in.Task.ID)
	if err != nil {
		return err
	}
	grants, err := db.ListGrantsByTask(ctx, in.Task.ID)
	if err != nil {
		return err
	}
	in.WeeklyActionAudit = true
	for _, grant := range grants {
		if grant.RunID != in.Grant.RunID || grant.Role != "author" || grant.RevokedAt != nil {
			continue
		}
		for _, operation := range []string{"send_email", "publish"} {
			if slices.Contains(grant.AllowedActions, operation) && !slices.Contains(grant.DeniedActions, operation) {
				in.WeeklyDeliveryViolation = true
			}
		}
	}
	for _, action := range actions {
		if action.TaskRevision != in.Task.Revision || (action.Operation != "send_email" && action.Operation != "publish") {
			continue
		}
		switch action.State {
		case core.ActionSubmitted, core.ActionCompleted, core.ActionUnknown:
			in.WeeklyDeliveryViolation = true
		}
	}
	return nil
}
