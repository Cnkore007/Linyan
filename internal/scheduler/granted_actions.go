package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/store"
)

// SubmitExternalAction enforces consent, task revision, and durable single dispatch.
func (s *Scheduler) SubmitExternalAction(
	ctx context.Context,
	taskID, runID, actionID, operation, paramDigest, accountRef string,
	grant core.ContextGrant,
	isUpload, isPaid, isDownload bool,
	costCents int64,
	execFn func(ctx context.Context, idempotencyKey string) (receipt string, timedOut bool, err error),
) (core.Action, error) {
	var action core.Action
	var task core.Task
	reuse := false
	if actionID == "" || operation == "" || paramDigest == "" || costCents < 0 || grant.TaskID != taskID || grant.RunID != "" && grant.RunID != runID {
		return action, policy.ErrActionNotGranted
	}
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		current, err := getControlledTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		task = *current
		existing, err := tx.GetAction(ctx, actionID)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.TaskID != taskID || existing.RunID != runID || existing.Operation != operation ||
				existing.ParamDigest != paramDigest || existing.AccountRef != accountRef || existing.TaskRevision != grant.TaskRevision {
				return policy.ErrActionNotGranted
			}
			switch existing.State {
			case core.ActionCompleted, core.ActionUnknown:
				action, reuse = *existing, true
				return nil
			default:
				return errors.New("scheduler: action already exists and cannot be dispatched")
			}
		}
		policies, err := tx.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+taskID)
		if err != nil {
			return err
		}
		effective := policy.ResolveEffectivePolicy(policies)
		if task.LocalOnly && (isUpload || isPaid || isDownload) {
			return policy.ErrUploadDenied
		}
		if err := policy.AuthorizeAction(effective, grant, task.Revision, operation, isUpload, isPaid, isDownload, costCents, time.Now().UTC()); err != nil {
			return err
		}
		action = core.Action{
			ID: actionID, TaskID: taskID, RunID: runID, TaskRevision: task.Revision, Operation: operation,
			ParamDigest: paramDigest, AccountRef: accountRef, State: core.ActionSubmitted, CostCents: costCents,
		}
		reserved, err := tx.ReserveGrantedAction(ctx, action)
		if err != nil {
			return err
		}
		if !reserved {
			return errors.New("scheduler: action could not be reserved")
		}
		return nil
	})
	if err != nil || reuse {
		return action, err
	}

	receipt, timedOut, callErr := execFn(ctx, actionID)
	stateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if timedOut || callErr != nil {
		action.State = core.ActionUnknown
		if err := s.store.Transaction(stateCtx, func(tx *store.Store) error {
			if err := tx.UpsertAction(stateCtx, action); err != nil {
				return err
			}
			return addExternalReview(stateCtx, tx, task, action)
		}); err != nil {
			return action, err
		}
		return action, errExternalUnknown
	}
	action.State, action.ExternalReceipt = core.ActionCompleted, receipt
	return action, s.store.UpsertAction(stateCtx, action)
}
