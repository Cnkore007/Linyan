package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
)

func isLocalModel(engineID string) bool {
	return engineID == runtime.ConfiguredOllamaID || engineID == runtime.ConfiguredMLXID
}

func (s *Scheduler) cancelLocalRunLocked(taskID string) {
	if cancel := s.localRuns[taskID]; cancel != nil {
		cancel()
	}
}

// beginLocalModelRun holds a single slot for a non-preemptible loopback backend.
// The model process is user-owned and may keep running briefly after HTTP cancellation.
func (s *Scheduler) beginLocalModelRun(ctx context.Context, task core.Task, runID string, dispatchEpoch int64, memMiB int, resume bool) (context.Context, func(), error) {
	s.localRunsMu.Lock()
	defer s.localRunsMu.Unlock()
	if s.localRuns[task.ID] != nil {
		return nil, nil, errors.New("任务的本机模型请求正在结束，请稍后继续")
	}
	if !resume && s.localInferenceRunning {
		return nil, nil, errors.New("已有本机模型请求正在运行，请等待其结束")
	}

	stopInference := func() {}
	if !resume && s.gov != nil && memMiB >= governor.HeavyMemoryMinMiB {
		admission := s.gov.TryAdmit(runID, memMiB, governor.WorkHeavy)
		if !admission.Admitted {
			return nil, nil, errors.New(admission.Reason)
		}
		stopInference = func() { s.gov.Release(runID) }
	}
	if err := s.store.Transaction(ctx, func(tx *store.Store) error {
		currentEpoch, err := tx.TaskDispatchEpoch(ctx, task.ID)
		if err != nil {
			return err
		}
		if currentEpoch != dispatchEpoch {
			return errors.New("任务已冻结，请明确继续")
		}
		return tx.SetLocalModelRunStatus(ctx, task, runID, core.TaskStatusRunning)
	}); err != nil {
		stopInference()
		return nil, nil, err
	}
	if s.localRuns == nil {
		s.localRuns = make(map[string]context.CancelFunc)
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.localRuns[task.ID] = cancel
	if !resume {
		s.localInferenceRunning = true
	}
	return runCtx, func() {
		s.localRunsMu.Lock()
		defer s.localRunsMu.Unlock()
		cancel()
		stopInference()
		if !resume {
			s.localInferenceRunning = false
		}
		delete(s.localRuns, task.ID)
	}, nil
}

// checkpointLocalModel keeps a later resume from starting a second request. Only a
// fully received response, including an explicitly incomplete draft, is staged.
func (s *Scheduler) checkpointLocalModel(ctx context.Context, task core.Task, checkpoint store.LocalModelCheckpoint) (core.Task, error) {
	var persisted core.Task
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		current, err := tx.GetTask(ctx, task.ID)
		if err != nil {
			return err
		}
		if current == nil || current.Revision != task.Revision || current.ActiveRunID != checkpoint.RunID || current.Status == core.TaskStatusCancelled {
			return errors.New("任务已修订或取消，已丢弃旧的本机模型结果")
		}
		persisted = *current
		if err := tx.SaveLocalModelCheckpoint(ctx, *current, checkpoint); err != nil {
			return err
		}
		if s.gov != nil && checkpoint.Result.Plan.EstimatedMemMiB >= governor.HeavyMemoryMinMiB &&
			!s.gov.Status().HeavyAllowed && current.Status == core.TaskStatusRunning {
			persisted.Status = core.TaskStatusPaused
			return tx.SetLocalModelRunStatus(ctx, *current, checkpoint.RunID, persisted.Status)
		}
		return nil
	})
	return persisted, err
}

func (s *Scheduler) pauseFailedLocalModel(ctx context.Context, task core.Task, runID string) {
	// A disconnected HTTP client cannot leave its already-started task marked running.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	current, err := s.store.GetTask(cleanup, task.ID)
	if err == nil && current != nil && current.Revision == task.Revision && current.ActiveRunID == runID && current.Status == core.TaskStatusRunning {
		_ = s.store.SetLocalModelRunStatus(cleanup, *current, runID, core.TaskStatusPaused)
	}
}
