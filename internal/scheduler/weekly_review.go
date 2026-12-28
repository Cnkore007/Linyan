package scheduler

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"slices"
	"sort"
	"strings"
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
		Scope: in.Task.Scope, Goal: &in.Task.Goal, TaskRevision: in.Task.Revision, AsOf: in.EvidenceAsOf, RawCommits: in.RawCommits,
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
	if artifact.Scope != task.Scope || (inputs != nil && inputs.Scope != task.Scope) {
		return store.ErrDraftNotFound
	}
	forbidden, err := weeklyEditRestrictions(ctx, tx, *task, inputs)
	if err != nil {
		return err
	}
	if weeklyRestrictedDraft(artifact.Content, forbidden) {
		return ErrWeeklyRestrictedDraft
	}
	if inputs == nil {
		return nil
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
	return tx.InsertEvidence(ctx, evidence)
}

// ErrWeeklyRestrictedDraft reports only the issue class and never the matched term.
var ErrWeeklyRestrictedDraft = errors.New("草稿含受限词语，请删除后再保存或预览")

func weeklyRestrictedDraft(content string, terms []string) bool {
	if len(terms) == 0 {
		return false
	}
	if weeklyHasRestricted(content, terms) || weeklyHasRestricted(html.UnescapeString(content), terms) {
		return true
	}
	for _, field := range strings.Fields(content) {
		if !strings.Contains(field, "%") {
			continue
		}
		if decoded, err := url.PathUnescape(field); err == nil && weeklyHasRestricted(html.UnescapeString(decoded), terms) {
			return true
		}
	}
	return false
}

func weeklyEditRestrictions(ctx context.Context, db *store.Store, task core.Task, inputs *store.WeeklyReviewInputs) ([]string, error) {
	policies, err := db.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
	if err != nil {
		return nil, err
	}
	forbidden := policy.ResolveEffectivePolicy(policies).ForbiddenTerms
	if inputs != nil {
		forbidden = append(forbidden, inputs.ForbiddenTerms...)
	}
	sort.Strings(forbidden)
	return slices.Compact(forbidden), nil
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
	if in.Task.Kind != core.TaskKindWeeklyReport || !weeklyReviewOnly.MatchString(in.Task.Goal) {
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
