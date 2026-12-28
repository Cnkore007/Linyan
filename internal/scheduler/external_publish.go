package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
)

// publishExternalResult finishes local delivery from the durable provider response.
func (s *Scheduler) publishExternalResult(ctx context.Context, task core.Task, action core.Action, receipt core.ExecutionReceipt) (RunResult, bool, error) {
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
		if current.Status == core.TaskStatusPaused {
			return errExternalPaused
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
		saved, err := tx.GetExternalResult(ctx, action.ID)
		if err != nil {
			return err
		}
		if saved == nil {
			return errExternalApproval
		}
		receipt = *saved
		if err := checkExternalOutput(ctx, tx, *current, receipt.ArtifactContent); err != nil {
			return err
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
		review := BlindReviewInput{
			Task: *current, Grant: reviewGrant, Artifact: artifact,
			ForbiddenTerms: policy.ResolveEffectivePolicy(policies).ForbiddenTerms,
		}
		if allowsCloudWeekly(*current) {
			var input cloudWeeklyInput
			data, _ := receipt.Data["weekly_input"].(string)
			if err := json.Unmarshal([]byte(data), &input); err != nil || len(input.Changes) == 0 {
				return errExternalApproval
			}
			rows := weeklyReportRows(*current, input.AsOf, input.Changes, input.Receipts, nil)
			artifact.Sources = weeklyArtifactSources(rows)
			for _, row := range rows {
				artifact.Sources = append(artifact.Sources, weeklySourceLinks(row, review.ForbiddenTerms)...)
			}
			artifact.Sources = safeWeeklySources(artifact.Sources, review.ForbiddenTerms)
			review.Artifact = artifact
			review.RawCommits, review.ReleaseReceipts, review.EvidenceAsOf = input.Changes, input.Receipts, input.AsOf
			if err := loadWeeklyActionAudit(ctx, tx, &review); err != nil {
				return err
			}
		}
		evidence, _, err := RunBlindVerification(review)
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
		if allowsCloudWeekly(*current) && !cloudWeeklyDraftVerified(evidence) {
			waiting := core.WaitingItem{
				ID: "verify:" + action.ID, TaskID: current.ID, Scope: current.Scope, Kind: "missing_evidence",
				Title: "云端周报未通过本机证据核对", Detail: "请从本机资料重新起草或修订当前任务。", CreatedAt: now,
			}
			if err := tx.UpsertWaitingItem(ctx, waiting); err != nil {
				return err
			}
			current.Status = core.TaskStatusWaitingUser
			result.Task, result.Waiting = *current, &waiting
			return tx.UpsertTask(ctx, *current)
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
		if err := saveWeeklyReviewInputs(ctx, tx, review); err != nil {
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

var errExternalPaused = errors.New("任务已暂停，请先明确继续，再预览云端步骤")
