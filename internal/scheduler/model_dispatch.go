package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

func (s *Scheduler) executeExternalModel(ctx context.Context, task core.Task, req core.CapabilityRequest, plan core.ExecutionPlan, adapter runtime.ExecutorAdapter, grant core.ContextGrant) (core.ExecutionReceipt, error) {
	var empty core.ExecutionReceipt
	prompt, err := runtime.ConfiguredPrompt(req)
	if err != nil {
		return empty, err
	}
	// Re-read effective policy immediately before reserving the irreversible call.
	pols, err := s.store.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
	if err != nil {
		return empty, err
	}
	effective := policy.ResolveEffectivePolicy(append(pols, core.Policy{
		AllowUpload: req.AllowUpload, AllowPaidCall: req.AllowPaidCall, LocalOnly: req.LocalOnly,
		BudgetCapCents: req.BudgetCapCents,
	}))
	if err := policy.AuthorizeAction(effective, grant, task.Revision, runtime.ExternalInferenceAction,
		true, true, false, plan.CostUpperCents, time.Now().UTC()); err != nil {
		return empty, err
	}
	digest := sha256.Sum256([]byte(prompt))
	action := core.Action{
		ID:           fmt.Sprintf("external-inference:%s:%d", task.ID, task.Revision),
		TaskID:       task.ID,
		RunID:        grant.RunID,
		TaskRevision: task.Revision,
		Operation:    runtime.ExternalInferenceAction,
		ParamDigest:  hex.EncodeToString(digest[:]),
		AccountRef:   plan.EngineID,
		State:        core.ActionSubmitted,
		CostCents:    plan.CostUpperCents,
	}
	reserved, err := s.store.BeginExternalAction(ctx, action)
	if err != nil {
		return empty, err
	}
	if !reserved {
		return empty, errors.New("此次修订已提交过外部请求或任务状态已变化")
	}

	receipt, callErr := adapter.Execute(ctx, req, grant)
	// Persist the outcome even when the client disconnected during the provider call.
	stateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if callErr != nil || receipt.ErrorMessage != "" {
		action.State = core.ActionUnknown
		if err := s.store.UpsertAction(stateCtx, action); err != nil {
			return empty, err
		}
		if err := s.addExternalReview(stateCtx, task, action); err != nil {
			return empty, err
		}
		return empty, errors.New("外部请求结果未知，请核对服务回执")
	}
	action.State = core.ActionCompleted
	action.CostCents = receipt.CostCents
	action.ExternalReceipt = "provider-response-received"
	if err := s.store.UpsertAction(stateCtx, action); err != nil {
		return empty, err
	}
	return receipt, nil
}

func (s *Scheduler) addExternalReview(ctx context.Context, task core.Task, action core.Action) error {
	if task.Revision == action.TaskRevision {
		task.Status = core.TaskStatusWaitingUser
		task.ActiveRunID = ""
		if err := s.store.SetRunStatusAtRevision(ctx, task); err != nil {
			return err
		}
	}
	return s.store.UpsertWaitingItem(ctx, core.WaitingItem{
		ID:        "review:" + action.ID,
		TaskID:    task.ID,
		Scope:     task.Scope,
		Kind:      "reconcile_receipt",
		Title:     "外部请求结果未知",
		Detail:    "请核对服务回执和费用。此次修订已保留提交记录。",
		CreatedAt: time.Now().UTC(),
	})
}
