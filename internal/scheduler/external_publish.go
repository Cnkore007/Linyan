package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
)

// publishExternalResult finishes local delivery from the durable provider response.
func (s *Scheduler) publishExternalResult(ctx context.Context, task core.Task, action core.Action, receipt core.ExecutionReceipt, allowPaused bool) (RunResult, bool, error) {
	var result RunResult
	published := false
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		current, err := tx.GetTask(ctx, task.ID)
		if err != nil {
			return err
		}
		if current == nil || current.Revision != action.TaskRevision || current.Status == core.TaskStatusCancelled {
			return policy.ErrStaleTaskRevision
		}
		runs, err := tx.ListRunsByTask(ctx, task.ID)
		if err != nil {
			return err
		}
		arts, err := tx.ListArtifactsByTask(ctx, task.ID)
		if err != nil {
			return err
		}
		result.Task = *current
		for _, run := range runs {
			if run.ID == action.RunID {
				result.Run = run
				for _, artifact := range arts {
					if artifact.RunID == run.ID {
						result.Artifact = artifact
						break
					}
				}
				evidence, err := tx.ListEvidencesByTask(ctx, task.ID)
				if err != nil {
					return err
				}
				for _, ev := range evidence {
					if ev.RunID == run.ID {
						result.Evidence = ev
						break
					}
				}
				return nil
			}
		}
		if current.Status == core.TaskStatusPaused && !allowPaused {
			return errExternalPaused
		}
		now := time.Now().UTC()
		artifact := core.Artifact{
			ID: store.NewID("art"), TaskID: task.ID, RunID: action.RunID, Version: len(arts) + 1,
			Scope: task.Scope, Kind: "markdown_draft", Title: task.Title + " · 草稿",
			Content: receipt.ArtifactContent, ContentSHA256: digestString(receipt.ArtifactContent), Sources: receipt.Sources,
			CreatedAt: now,
		}
		policies, err := tx.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
		if err != nil {
			return err
		}
		reviewGrant := policy.BuildReviewerGrant(*current, action.RunID, []string{artifact.ID}, now)
		evidence, _, err := RunBlindVerification(BlindReviewInput{
			Task: *current, Grant: reviewGrant, Artifact: artifact,
			ForbiddenTerms: policy.ResolveEffectivePolicy(policies).ForbiddenTerms,
		})
		if err != nil {
			return err
		}
		status := core.TaskStatusCompleted
		const incomplete = "模型提前结束，当前草稿可能缺少内容。"
		if receipt.Status != "completed" {
			evidence.Verdict = "fail"
			evidence.UnverifiedItems = append(evidence.UnverifiedItems, incomplete)
			evidence.Findings = append(evidence.Findings, core.EvidenceFinding{Severity: "error", Code: "incomplete_model_output", Message: incomplete})
		}
		if evidence.Verdict == "fail" {
			status = core.TaskStatusWaitingUser
			waiting := core.WaitingItem{
				ID: "verify:" + action.ID, TaskID: current.ID, Scope: current.Scope, Kind: "missing_evidence",
				Title: "外部模型结果需要检查", Detail: evidence.Findings[0].Message, CreatedAt: now,
			}
			if err := tx.UpsertWaitingItem(ctx, waiting); err != nil {
				return err
			}
			result.Waiting = &waiting
		}
		run := core.Run{
			ID: action.RunID, TaskID: task.ID, TaskRevision: action.TaskRevision, EngineID: runtime.ConfiguredExternalID,
			ExecutorID: runtime.ConfiguredExternalID, Epoch: int64(len(runs) + 1), Status: status, CostCents: receipt.CostCents,
			ContextStats: receipt.ContextStats, StartedAt: action.CreatedAt, FinishedAt: &now,
		}
		if err := tx.UpsertArtifact(ctx, artifact); err != nil {
			return err
		}
		if err := tx.UpsertGrant(ctx, reviewGrant); err != nil {
			return err
		}
		if err := tx.InsertEvidence(ctx, evidence); err != nil {
			return err
		}
		if err := tx.UpsertRun(ctx, run); err != nil {
			return err
		}
		current.Status, current.ActiveRunID = status, run.ID
		if err := tx.UpsertTask(ctx, *current); err != nil {
			return err
		}
		result.Task, result.Run, result.Artifact, result.Evidence, result.ReviewGrant = *current, run, artifact, evidence, reviewGrant
		published = true
		return nil
	})
	return result, published, err
}

var errExternalPaused = errors.New("任务已暂停，继续执行时可恢复已保存的服务回执")

func (s *Scheduler) resumeExternalResult(ctx context.Context, task core.Task) (RunResult, bool, error) {
	action, err := s.store.GetAction(ctx, externalModelActionID(task))
	if err != nil || action == nil || action.State != core.ActionCompleted {
		return RunResult{}, false, err
	}
	receipt, err := s.store.GetExternalResult(ctx, action.ID)
	if err != nil || receipt == nil {
		return RunResult{}, false, err
	}
	result, _, err := s.publishExternalResult(ctx, task, *action, *receipt, true)
	return result, true, err
}
