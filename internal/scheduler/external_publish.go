package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

// publishExternalResult finishes local delivery from the durable provider response.
func (s *Scheduler) publishExternalResult(ctx context.Context, task core.Task, action core.Action, receipt core.ExecutionReceipt) (RunResult, bool, error) {
	var result RunResult
	published := false
	currentWeekly, weeklyErr := collectExecutionWeekly(ctx, s.store, task, externalDraft)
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
				if current.ActiveRunID != action.RunID {
					return errGraphInputsChanged
				}
				var publishedArtifact core.Artifact
				for _, artifact := range arts {
					if artifact.RunID == run.ID {
						if artifact.ContentSHA256 != digestString(artifact.Content) || artifact.ContentSHA256 != digestString(receipt.ArtifactContent) {
							return errGraphInputsChanged
						}
						allowed, err := weekly.OutputAllowed(ctx, tx, *current, artifact)
						if err != nil {
							return err
						}
						if !allowed {
							return errGraphInputsChanged
						}
						if err := checkExternalOutput(ctx, tx, *current, artifact.Content); err != nil {
							return err
						}
						publishedArtifact = artifact
						break
					}
				}
				if publishedArtifact.ID == "" {
					return errGraphInputsChanged
				}
				evidence, err := tx.ListEvidencesByTask(ctx, task.ID)
				if err != nil {
					return err
				}
				for _, ev := range evidence {
					if ev.RunID == run.ID && ev.ArtifactID == publishedArtifact.ID &&
						ev.ArtifactVersion == publishedArtifact.Version && ev.ArtifactContentSHA256 == publishedArtifact.ContentSHA256 {
						result.Run, result.Artifact, result.Evidence = run, publishedArtifact, ev
						return nil
					}
				}
				return errGraphInputsChanged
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
		graph, writer, err := loadCloudPublication(ctx, tx, *current, action, receipt, currentWeekly)
		if err != nil {
			return err
		}
		if allowsCloudWeekly(*current) && (weeklyErr != nil || currentWeekly == nil || graphDigest(currentWeekly) != graph.snapshot.EvidenceDigest) {
			return errGraphInputsChanged
		}
		if err := checkExternalOutput(ctx, tx, *current, receipt.ArtifactContent); err != nil {
			return err
		}
		now := time.Now().UTC()
		artifact := core.Artifact{
			ID: store.NewID("art"), TaskID: task.ID, RunID: action.RunID, Version: nextArtifactVersion(arts),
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
			intentData, _ := receipt.Data["weekly_intent"].(string)
			var intent store.WeeklyIntentSnapshot
			if err := json.Unmarshal([]byte(intentData), &intent); err != nil {
				return errGraphInputsChanged
			}
			prefData, _ := receipt.Data["weekly_preferences"].(string)
			var prefs []string
			if err := json.Unmarshal([]byte(prefData), &prefs); err != nil {
				return errGraphInputsChanged
			}
			review.WeeklyIntent = &intent
			review.MissingTemplate = slices.Contains(intent.MissingInputs, "adopted_weekly_template")
			if err := bindWeeklyInputs(&review, graph.snapshot.AllowedActions, prefs); err != nil {
				return err
			}
			artifact.Sources = safeWeeklySources(append(artifact.Sources, prefs...), review.ForbiddenTerms)
			review.Artifact = artifact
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
			writer.Status, writer.OutputDigest = "completed", artifact.ContentSHA256
			if err := tx.SaveStepCheckpoint(ctx, graph.record, action.RunID, writer); err != nil {
				return err
			}
			if err := saveVerifierCheckpoint(ctx, tx, *current, graph, action.RunID, evidence, nil); err != nil {
				return err
			}
			if err := tx.DeleteExternalResult(ctx, action.ID); err != nil {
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
		writer.Status, writer.OutputDigest = "completed", artifact.ContentSHA256
		condition := ""
		if review.WeeklyIntent != nil {
			condition = review.WeeklyIntent.SkillCondition
		} else if graph.selection.Body != "" {
			condition = "skill_body_in_prompt"
		}
		if err := saveWriterAttribution(ctx, tx, *current, graph, action.RunID, writer, condition, artifact.Sources); err != nil {
			return err
		}
		if err := saveVerifierCheckpoint(ctx, tx, *current, graph, action.RunID, evidence, artifact.Sources); err != nil {
			return err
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
		if err := ApplyWeeklyEvolutionTrial(ctx, tx, review, &evidence); err != nil {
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
