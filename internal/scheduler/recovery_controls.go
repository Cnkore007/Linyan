package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

// ReconcileOnStartup pauses interrupted runs and reconciles their durable external ledger.
func (s *Scheduler) ReconcileOnStartup(ctx context.Context) (int, error) {
	count := 0
	tasks, err := s.store.ListTasks(ctx)
	if err != nil {
		return count, err
	}
	for _, task := range tasks {
		if task.Status == core.TaskStatusRunning {
			task.Status = core.TaskStatusPaused
			if err := s.store.UpsertTask(ctx, task); err != nil {
				return count, err
			}
			count++
		}
	}
	actions, err := s.store.ListAllActions(ctx)
	if err != nil {
		return count, err
	}
	for _, action := range actions {
		switch action.State {
		case core.ActionSubmitted, core.ActionUnknown:
			changed, err := s.reconcileInterruptedAction(ctx, action)
			if err != nil {
				return count, err
			}
			if changed {
				count++
			}
		case core.ActionCompleted:
			if action.Operation != runtime.ExternalInferenceAction {
				continue
			}
			task, err := s.store.GetTask(ctx, action.TaskID)
			if err != nil {
				return count, err
			}
			if task == nil || action.ID != externalModelActionID(*task) || task.Revision != action.TaskRevision || task.Status == core.TaskStatusCancelled || task.Status == core.TaskStatusPaused {
				continue
			}
			receipt, err := s.store.GetExternalResult(ctx, action.ID)
			if err != nil {
				return count, err
			}
			if receipt != nil {
				_, changed, err := s.publishExternalResult(ctx, *task, action, *receipt)
				if errors.Is(err, errGraphInputsChanged) || errors.Is(err, errExternalApproval) ||
					errors.Is(err, policy.ErrStaleTaskRevision) || errors.Is(err, errExternalPaused) {
					continue
				}
				if err != nil {
					return count, err
				}
				if changed {
					count++
				}
			}
		}
	}
	return count, nil
}

func (s *Scheduler) reconcileInterruptedAction(ctx context.Context, action core.Action) (bool, error) {
	changed := false
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		if action.State == core.ActionSubmitted {
			action.State, action.Replayable = core.ActionUnknown, false
			if err := tx.UpsertAction(ctx, action); err != nil {
				return err
			}
			changed = true
		}
		waiting, err := tx.GetWaitingItem(ctx, "review:"+action.ID)
		if err != nil || waiting != nil {
			return err
		}
		task, err := tx.GetTask(ctx, action.TaskID)
		if err != nil || task == nil {
			return err
		}
		changed = true
		return addExternalReview(ctx, tx, *task, action)
	})
	return changed, err
}

// ReviseTask atomically changes the task and invalidates permissions tied to the prior revision.
func (s *Scheduler) ReviseTask(ctx context.Context, taskID, updatedGoal string, localOnly bool, forbidActions []string) (core.Task, int64, error) {
	return s.ReviseTaskRevision(ctx, taskID, updatedGoal, localOnly, forbidActions, 0, nil)
}

func (s *Scheduler) ReviseTaskRevision(ctx context.Context, taskID, updatedGoal string, localOnly bool, forbidActions []string, revision int, customerID *string) (core.Task, int64, error) {
	return s.ReviseTaskWithPeriod(ctx, taskID, updatedGoal, localOnly, forbidActions, revision, customerID, false, nil)
}

func (s *Scheduler) ReviseTaskWithPeriod(ctx context.Context, taskID, updatedGoal string, localOnly bool, forbidActions []string, revision int, customerID *string, setPeriod bool, period *weekly.Period) (core.Task, int64, error) {
	if setPeriod && period != nil {
		frozen, err := weekly.FreezePeriod(*period)
		if err != nil {
			return core.Task{}, 0, err
		}
		period = frozen
	}
	s.localRunsMu.Lock()
	defer s.localRunsMu.Unlock()
	var revised core.Task
	var invalidated int64
	var changedPolicy *core.Policy
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		task, err := getControlledTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if (revision != 0 || customerID != nil || setPeriod) && task.Revision != revision {
			return policy.ErrStaleTaskRevision
		}
		if customerID != nil && (task.Kind != core.TaskKindWeeklyReport || weekly.ProjectID(*task) == "" || !weekly.ValidCustomerID(*customerID)) {
			return errors.New("项目周报客户标识无效")
		}
		if setPeriod && task.Kind != core.TaskKindWeeklyReport {
			return errors.New("只有周报任务可以选择日期范围")
		}
		if err := recordGraphEvent(ctx, tx, *task, task.ActiveRunID,
			store.StepCheckpoint{StepID: "task-revision", Role: "user", Model: "manual"}, learning.ExecutionRevised, "", []string{task.ID}); err != nil {
			return err
		}
		task.Revision++
		if setPeriod {
			weekly.SetTaskPeriod(task, period)
		}
		if customerID != nil {
			if *customerID == "" {
				delete(task.Metadata, "customer_id")
			} else {
				if task.Metadata == nil {
					task.Metadata = make(map[string]any)
				}
				task.Metadata["customer_id"] = *customerID
			}
		}
		if strings.TrimSpace(updatedGoal) != "" {
			task.Goal = updatedGoal
		}
		if localOnly {
			task.LocalOnly = true
		}
		if task.Status != core.TaskStatusPaused && task.Status != core.TaskStatusCancelled {
			task.Status = core.TaskStatusPending
		}
		task.ActiveRunID = ""
		if len(forbidActions) > 0 || localOnly {
			taskPolicy := core.Policy{
				ID: fmt.Sprintf("policy-%s-rev%d", task.ID, task.Revision), Scope: "task:" + task.ID, Version: task.Revision,
				AllowUpload: !task.LocalOnly, AllowPaidCall: !task.LocalOnly, AllowDownload: false,
				LocalOnly: task.LocalOnly, BudgetCapCents: task.BudgetCapCents, ForbiddenActions: forbidActions, UpdatedAt: time.Now().UTC(),
			}
			if err := tx.UpsertPolicy(ctx, taskPolicy); err != nil {
				return err
			}
			changedPolicy = &taskPolicy
		}
		if err := tx.UpsertTask(ctx, *task); err != nil {
			return err
		}
		if err := tx.DeleteLocalModelCheckpoint(ctx, taskID); err != nil {
			return err
		}
		if err := tx.FreezeTaskDispatch(ctx, taskID); err != nil {
			return err
		}
		invalidated, err = tx.InvalidatePendingActions(ctx, task.ID, task.Revision)
		revised = *task
		return err
	})
	if err == nil {
		s.cancelLocalRunLocked(taskID)
		if changedPolicy != nil {
			if err := policy.EnsureHistorySchema(ctx, s.store.DB()); err == nil {
				_, _ = policy.RecordPolicyVersion(ctx, s.store.DB(), *changedPolicy, "user", "任务中途修订边界")
			}
		}
	}
	return revised, invalidated, err
}

func (s *Scheduler) PauseTask(ctx context.Context, taskID string) (core.Task, error) {
	return s.PauseTaskRevision(ctx, taskID, 0)
}

func (s *Scheduler) PauseTaskRevision(ctx context.Context, taskID string, revision int) (core.Task, error) {
	s.localRunsMu.Lock()
	defer s.localRunsMu.Unlock()
	if s.gov != nil {
		_ = s.gov.TryAdmit("", 0, governor.WorkControl)
	}
	var paused core.Task
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		task, err := getControlledTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if revision > 0 && task.Revision != revision {
			return policy.ErrStaleTaskRevision
		}
		if task.Status == core.TaskStatusPaused {
			paused = *task
			return nil
		}
		if task.Status == core.TaskStatusCancelled {
			return errors.New("任务已取消")
		}
		task.Status = core.TaskStatusPaused
		paused = *task
		if err := tx.FreezeTaskDispatch(ctx, taskID); err != nil {
			return err
		}
		return tx.UpsertTask(ctx, paused)
	})
	return paused, err
}

func (s *Scheduler) ResumeTask(ctx context.Context, taskID string, revision int) (core.Task, error) {
	var resumed core.Task
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		task, err := getControlledTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if task.Revision != revision {
			return policy.ErrStaleTaskRevision
		}
		if task.Status != core.TaskStatusPaused {
			return errors.New("任务当前未暂停")
		}
		task.Status = core.TaskStatusPending
		resumed = *task
		return tx.UpsertTask(ctx, resumed)
	})
	return resumed, err
}

func (s *Scheduler) CancelTask(ctx context.Context, taskID string) (core.Task, int64, error) {
	s.localRunsMu.Lock()
	defer s.localRunsMu.Unlock()
	if s.gov != nil {
		_ = s.gov.TryAdmit("", 0, governor.WorkControl)
	}
	var cancelled core.Task
	var invalidated int64
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		task, err := getControlledTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		cancelled = *task
		if task.Status == core.TaskStatusCancelled {
			return nil
		}
		cancelled.Revision++
		cancelled.Status = core.TaskStatusCancelled
		if err := tx.UpsertTask(ctx, cancelled); err != nil {
			return err
		}
		if err := tx.DeleteLocalModelCheckpoint(ctx, taskID); err != nil {
			return err
		}
		if err := tx.FreezeTaskDispatch(ctx, taskID); err != nil {
			return err
		}
		invalidated, err = tx.InvalidatePendingActions(ctx, taskID, cancelled.Revision)
		return err
	})
	if err == nil {
		s.cancelLocalRunLocked(taskID)
	}
	return cancelled, invalidated, err
}

func getControlledTask(ctx context.Context, st *store.Store, id string) (*core.Task, error) {
	task, err := st.GetTask(ctx, id)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, fmt.Errorf("scheduler: task %s not found", id)
	}
	return task, nil
}
