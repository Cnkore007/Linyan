package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
)

const (
	externalUploadGrant = "upload_task_text"
	externalPaidGrant   = "paid_model_call"
)

var errExternalUnknown = errors.New("外部请求结果未知，请核对服务回执")

func externalModelActionID(task core.Task) string {
	return fmt.Sprintf("external-inference:%s:%d", task.ID, task.Revision)
}

func (s *Scheduler) executeExternalModel(ctx context.Context, task core.Task, req core.CapabilityRequest, plan core.ExecutionPlan, adapter runtime.ExecutorAdapter, grant core.ContextGrant, opts RunOptions) (core.Action, core.ExecutionReceipt, error) {
	var action core.Action
	var empty core.ExecutionReceipt
	var reused *core.ExecutionReceipt
	var input ExternalApprovalPreview
	tokenDigest := digestString(opts.ExternalApprovalToken)
	weekly, err := collectExecutionWeekly(ctx, s.store, task, opts.ExternalStep)
	if err != nil {
		return action, empty, err
	}
	err = s.store.Transaction(ctx, func(tx *store.Store) error {
		current, err := getControlledTask(ctx, tx, task.ID)
		if err != nil {
			return err
		}
		if current.Revision != task.Revision {
			return errExternalApproval
		}
		configured := s.router.AdapterByID(runtime.ConfiguredExternalID)
		input, err = externalStepInput(ctx, tx, *current, configured, opts.ExpectedModelSettingsRevision, opts.BudgetCapCents, opts.ExternalStep, weekly)
		if err != nil {
			return err
		}
		if configured != adapter || input.EstimatedCostCents != plan.CostUpperCents {
			return errExternalApproval
		}
		binding := input.binding()
		action = core.Action{
			ID: input.OperationID, TaskID: task.ID, RunID: grant.RunID, TaskRevision: task.Revision,
			Operation: runtime.ExternalInferenceAction, ParamDigest: binding,
			AccountRef: opts.ExpectedModelSettingsRevision, State: core.ActionSubmitted, CostCents: plan.CostUpperCents,
		}
		approved, err := tx.HasExternalApproval(ctx, tokenDigest, task.ID, task.Revision, binding)
		if err != nil {
			return err
		}
		if !approved || !slices.Contains(grant.AllowedActions, externalUploadGrant) || !slices.Contains(grant.AllowedActions, externalPaidGrant) {
			return errExternalApproval
		}
		pols, err := tx.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
		if err != nil {
			return err
		}
		effective := policy.ResolveEffectivePolicy(append(pols, core.Policy{
			AllowUpload: req.AllowUpload, AllowPaidCall: req.AllowPaidCall, LocalOnly: req.LocalOnly,
			BudgetCapCents: req.BudgetCapCents,
		}))
		if err := policy.AuthorizeAction(effective, grant, task.Revision, externalUploadGrant, true, false, false, 0, time.Now().UTC()); err != nil {
			return err
		}
		if err := policy.AuthorizeAction(effective, grant, task.Revision, externalPaidGrant, false, true, false, plan.CostUpperCents, time.Now().UTC()); err != nil {
			return err
		}
		if err := policy.AuthorizeAction(effective, grant, task.Revision, runtime.ExternalInferenceAction, true, true, false, plan.CostUpperCents, time.Now().UTC()); err != nil {
			return err
		}
		prior, err := tx.GetAction(ctx, action.ID)
		if err != nil {
			return err
		}
		if prior != nil {
			switch prior.State {
			case core.ActionUnknown:
				return errExternalUnknown
			case core.ActionSubmitted:
				return errors.New("此次修订的外部请求正在处理")
			case core.ActionCompleted:
				if prior.ParamDigest != binding {
					return errors.New("此次修订已有不同参数的外部回执，请先修订任务")
				}
				action = *prior
				reused, err = tx.GetExternalResult(ctx, prior.ID)
				if err != nil {
					return err
				}
				if reused != nil {
					return nil
				}
				return errors.New("此次修订已完成，请查看原回执")
			default:
				return errors.New("此次修订的外部操作已关闭，请先修订任务")
			}
		}
		blocked, err := tx.HasUnresolvedExternalAction(ctx, task.ID, runtime.ExternalInferenceAction)
		if err != nil {
			return err
		}
		if blocked {
			return errExternalUnknown
		}
		reserved, err := tx.BeginExternalAction(ctx, action)
		if err != nil {
			return err
		}
		if !reserved {
			return errExternalApproval
		}
		if input.Step == externalDraft {
			if err := tx.SaveExecutionGraph(ctx, input.execution.record); err != nil {
				return err
			}
			if err := saveCloudClaimCheckpoints(ctx, tx, *current, input, action.RunID); err != nil {
				return err
			}
		}
		if input.Step == externalPlanning {
			step := store.StepCheckpoint{StepID: "planning", Role: rolePlanner, Model: input.Model, InputDigest: digestString(input.Prompt)}
			if err := recordGraphCandidates(ctx, tx, *current, action.RunID, step, input.plannerCandidates); err != nil {
				return err
			}
		}
		return tx.UpsertGrant(ctx, grant)
	})
	if err != nil {
		return action, empty, err
	}
	if reused != nil {
		return action, *reused, nil
	}

	req.Inputs = map[string]any{"prompt": input.Prompt, "external_settings_revision": input.SettingsRevision}
	receipt, callErr := adapter.Execute(ctx, req, grant)
	stateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if callErr != nil || receipt.ErrorMessage != "" {
		action.State = core.ActionUnknown
		if err := s.store.Transaction(stateCtx, func(tx *store.Store) error {
			if err := tx.UpsertAction(stateCtx, action); err != nil {
				return err
			}
			if err := failCloudWriter(stateCtx, tx, task, input, action, "provider_unknown"); err != nil {
				return err
			}
			role := roleWriter
			switch input.Step {
			case externalPlanning:
				role = rolePlanner
			case externalReview:
				role = roleVerifier
			}
			step := store.StepCheckpoint{StepID: previewGraphStep(input), Role: role, Model: input.Model, InputDigest: digestString(input.Prompt), Condition: "provider_outcome_unknown"}
			if err := recordGraphEvent(stateCtx, tx, task, action.RunID, step, learning.ExecutionFailed, cloudFailureClass(callErr), input.SourceRefs); err != nil {
				return err
			}
			return addExternalReview(stateCtx, tx, task, action)
		}); err != nil {
			return action, empty, err
		}
		return action, empty, errExternalUnknown
	}
	action.State = core.ActionCompleted
	action.CostCents = receipt.CostCents
	action.ExternalReceipt = "provider-response-received"
	if id, ok := receipt.Data["provider_receipt_id"].(string); ok && id != "" {
		action.ExternalReceipt = id
	}
	refreshedWeekly, evidenceErr := collectExecutionWeekly(stateCtx, s.store, task, opts.ExternalStep)
	accepted := false
	var rejected error
	if err := s.store.Transaction(stateCtx, func(tx *store.Store) error {
		if err := tx.UpsertAction(stateCtx, action); err != nil {
			return err
		}
		current, err := getControlledTask(stateCtx, tx, task.ID)
		if err != nil {
			return err
		}
		if current.Revision != task.Revision || current.Status == core.TaskStatusCancelled || current.Status == core.TaskStatusPaused {
			return failCloudWriter(stateCtx, tx, task, input, action, "stale_revision")
		}
		valid, err := tx.HasExternalApproval(stateCtx, tokenDigest, task.ID, task.Revision, action.ParamDigest)
		if err != nil {
			return err
		}
		if !valid {
			return failCloudWriter(stateCtx, tx, task, input, action, "approval_changed")
		}
		configured := s.router.AdapterByID(runtime.ConfiguredExternalID)
		refreshed, err := externalStepInput(stateCtx, tx, *current, configured, opts.ExpectedModelSettingsRevision, opts.BudgetCapCents, opts.ExternalStep, refreshedWeekly)
		if evidenceErr != nil || err != nil || refreshed.binding() != action.ParamDigest {
			return failCloudWriter(stateCtx, tx, task, input, action, "inputs_changed")
		}
		if err := checkExternalOutput(stateCtx, tx, *current, receipt.ArtifactContent); err != nil {
			rejected = err
			return failCloudWriter(stateCtx, tx, task, input, action, "restricted_output")
		}
		if input.Step != externalDraft {
			if receipt.Status != "completed" {
				rejected = errors.New("服务返回了不完整的步骤结果")
				return nil
			}
			content, err := persistCloudAdvisory(stateCtx, tx, current, refreshed, action, receipt)
			if errors.Is(err, errInvalidExecutionGraph) {
				rejected = err
				return nil
			}
			if err != nil {
				return err
			}
			receipt.ArtifactContent = content
			receipt.Sources = nil
			receipt.Data = map[string]any{"advisory_validated": true}
		}
		if receipt.Data == nil {
			receipt.Data = make(map[string]any)
		}
		receipt.Data["approval_token_digest"] = tokenDigest
		receipt.Data["graph_digest"] = input.GraphDigest
		receipt.Data["artifact_base"] = input.ArtifactBase
		if input.weeklyIntent != nil {
			data, err := json.Marshal(input.weeklyIntent)
			if err != nil {
				return err
			}
			receipt.Data["weekly_intent"] = string(data)
			data, err = json.Marshal(input.weeklyPreferences)
			if err != nil {
				return err
			}
			receipt.Data["weekly_preferences"] = string(data)
		}
		if weekly != nil {
			data, err := json.Marshal(weekly)
			if err != nil {
				return err
			}
			receipt.Data["weekly_input"] = string(data)
		}
		accepted = true
		return tx.SaveExternalResult(stateCtx, action.ID, receipt)
	}); err != nil {
		return action, empty, err
	}
	if rejected != nil {
		return action, empty, rejected
	}
	if !accepted {
		return action, empty, errExternalApproval
	}
	return action, receipt, nil
}

func cloudFailureClass(err error) string {
	var status *runtime.InferenceHTTPError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return learning.FailureTimeout
	case errors.Is(err, runtime.ErrInferenceTransport):
		return learning.FailureNetwork
	case errors.Is(err, runtime.ErrInferenceCredential):
		return learning.FailureAuth
	case errors.Is(err, runtime.ErrInferenceApproval), errors.Is(err, runtime.ErrUploadNotPermitted), errors.Is(err, runtime.ErrPaidNotPermitted):
		return learning.FailureDenied
	case errors.As(err, &status):
		switch status.StatusCode {
		case http.StatusTooManyRequests:
			return learning.FailureRateLimit
		case http.StatusUnauthorized, http.StatusForbidden:
			return learning.FailureAuth
		case http.StatusRequestTimeout, http.StatusGatewayTimeout:
			return learning.FailureTimeout
		}
	}
	return learning.FailureRuntime
}

func addExternalReview(ctx context.Context, st *store.Store, task core.Task, action core.Action) error {
	current, err := st.GetTask(ctx, task.ID)
	if err != nil {
		return err
	}
	if current != nil && current.Revision == action.TaskRevision && current.Status != core.TaskStatusPaused &&
		current.Status != core.TaskStatusCancelled && current.ActiveRunID == "" {
		current.Status = core.TaskStatusWaitingUser
		if err := st.SetRunStatusAtRevision(ctx, *current); err != nil {
			return err
		}
	}
	return st.UpsertWaitingItem(ctx, core.WaitingItem{
		ID: "review:" + action.ID, TaskID: task.ID, Scope: task.Scope, Kind: "reconcile_receipt",
		Title: "外部请求结果未知", Detail: "请核对服务回执和费用。此次修订已保留提交记录。", CreatedAt: time.Now().UTC(),
	})
}

func (s *Scheduler) ReconcileExternalAction(ctx context.Context, taskID, actionID, outcome, receipt string) (core.Action, error) {
	var reconciled core.Action
	receipt = strings.TrimSpace(receipt)
	if receipt == "" || outcome != "completed" && outcome != "not_completed" {
		return reconciled, errors.New("请填写可核对的服务回执和结果")
	}
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		action, err := tx.GetAction(ctx, actionID)
		if err != nil {
			return err
		}
		if action == nil || action.TaskID != taskID || action.State != core.ActionUnknown {
			return errors.New("只有结果未知的操作可以核对")
		}
		action.State = core.ActionCompleted
		if outcome == "not_completed" {
			action.State = core.ActionCancelled
		}
		action.ExternalReceipt = receipt
		if err := tx.UpsertAction(ctx, *action); err != nil {
			return err
		}
		waiting, err := tx.GetWaitingItem(ctx, "review:"+action.ID)
		if err != nil {
			return err
		}
		if waiting != nil {
			now := time.Now().UTC()
			waiting.Resolved, waiting.Resolution, waiting.ResolvedAt = true, outcome, &now
			if err := tx.UpsertWaitingItem(ctx, *waiting); err != nil {
				return err
			}
		}
		current, err := tx.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		if current != nil && current.Revision == action.TaskRevision && current.Status == core.TaskStatusWaitingUser {
			current.Status = core.TaskStatusPending
			if err := tx.UpsertTask(ctx, *current); err != nil {
				return err
			}
		}
		reconciled = *action
		return nil
	})
	return reconciled, err
}

// externalAdvisoryResult exposes only the current, approved planning or review result.
func (s *Scheduler) externalAdvisoryResult(ctx context.Context, task core.Task, action core.Action, opts RunOptions, plan core.ExecutionPlan) (RunResult, error) {
	var result RunResult
	weekly, err := collectExecutionWeekly(ctx, s.store, task, opts.ExternalStep)
	if err != nil {
		return result, err
	}
	err = s.store.Transaction(ctx, func(tx *store.Store) error {
		current, err := getControlledTask(ctx, tx, task.ID)
		if err != nil {
			return err
		}
		if current.Revision != task.Revision {
			return errExternalApproval
		}
		adapter := s.router.AdapterByID(runtime.ConfiguredExternalID)
		input, err := externalStepInput(ctx, tx, *current, adapter, opts.ExpectedModelSettingsRevision, opts.BudgetCapCents, opts.ExternalStep, weekly)
		if err != nil || input.binding() != action.ParamDigest {
			return errExternalApproval
		}
		approved, err := tx.HasExternalApproval(ctx, digestString(opts.ExternalApprovalToken), task.ID, task.Revision, action.ParamDigest)
		if err != nil {
			return err
		}
		if !approved {
			return errExternalApproval
		}
		receipt, err := tx.GetExternalResult(ctx, action.ID)
		if err != nil {
			return err
		}
		if receipt == nil || receipt.Data["advisory_validated"] != true {
			return errExternalApproval
		}
		if err := checkExternalOutput(ctx, tx, *current, receipt.ArtifactContent); err != nil {
			return err
		}
		result = RunResult{Task: *current, Plan: plan, ExternalStepResult: &ExternalStepResult{
			Step: input.Step, OperationID: action.ID, Content: receipt.ArtifactContent,
		}}
		return nil
	})
	return result, err
}
