package scheduler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

var errExternalApproval = errors.New("任务或服务配置已变化，请重新预览并明确授权上传和付费")

const (
	externalPlanning = "planning"
	externalDraft    = "draft"
	externalReview   = "review"
)

type ExternalInputField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type ExternalApprovalPreview struct {
	ApprovalToken           string               `json:"approval_token,omitempty"`
	OperationID             string               `json:"operation_id"`
	Step                    string               `json:"step"`
	Purpose                 string               `json:"purpose"`
	TaskRevision            int                  `json:"task_revision"`
	SettingsRevision        string               `json:"settings_revision"`
	Endpoint                string               `json:"endpoint"`
	Model                   string               `json:"model"`
	Prompt                  string               `json:"prompt"`
	Fields                  []ExternalInputField `json:"fields"`
	SourceRefs              []string             `json:"source_refs"`
	BudgetCapCents          int64                `json:"budget_cap_cents"`
	EstimatedCostCents      int64                `json:"estimated_cost_cents"`
	GraphDigest             string               `json:"graph_digest"`
	ArtifactBase            string               `json:"artifact_base,omitempty"`
	policyDigest            string
	execution               preparedExecutionGraph
	planningSnapshot        graphSnapshot
	plannerCandidates       []skills.ExecutionCandidate
	weeklySourceCount       int
	weeklyEvidenceAvailable bool
	weeklyIntent            *store.WeeklyIntentSnapshot
	weeklyPreferences       []string
}

func (s *Scheduler) PreviewExternalApproval(ctx context.Context, taskID, settingsRevision string, budget int64) (ExternalApprovalPreview, error) {
	return s.PreviewExternalStep(ctx, taskID, settingsRevision, budget, "")
}

func (s *Scheduler) PreviewExternalStep(ctx context.Context, taskID, settingsRevision string, budget int64, step string) (ExternalApprovalPreview, error) {
	var preview ExternalApprovalPreview
	adapter := s.router.AdapterByID(runtime.ConfiguredExternalID)
	var snapshot *core.Task
	var epoch int64
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		var err error
		snapshot, err = getControlledTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if snapshot.Status == core.TaskStatusPaused {
			return errExternalPaused
		}
		epoch, err = tx.TaskDispatchEpoch(ctx, taskID)
		return err
	})
	if err != nil {
		return preview, err
	}
	weekly, err := collectExecutionWeekly(ctx, s.store, *snapshot, step)
	if err != nil {
		return preview, err
	}
	err = s.store.Transaction(ctx, func(tx *store.Store) error {
		task, err := getControlledTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		currentEpoch, err := tx.TaskDispatchEpoch(ctx, taskID)
		if err != nil {
			return err
		}
		if task.Revision != snapshot.Revision || currentEpoch != epoch || adapter != s.router.AdapterByID(runtime.ConfiguredExternalID) {
			return errExternalApproval
		}
		preview, err = externalStepInput(ctx, tx, *task, adapter, settingsRevision, budget, step, weekly)
		if err != nil {
			return err
		}
		binding := preview.binding()
		preview.ApprovalToken = rand.Text()
		return tx.InsertExternalApproval(ctx, digestString(preview.ApprovalToken), task.ID, task.Revision, binding, time.Now().Add(15*time.Minute))
	})
	if err != nil {
		return ExternalApprovalPreview{}, err
	}
	return preview, nil
}

func externalStepInput(ctx context.Context, st *store.Store, task core.Task, adapter runtime.ExecutorAdapter, settingsRevision string, budget int64, step string, weekly *cloudWeeklyInput) (ExternalApprovalPreview, error) {
	var empty ExternalApprovalPreview
	if task.Status == core.TaskStatusCancelled || task.Status == core.TaskStatusPaused || task.LocalOnly ||
		(task.Kind != core.TaskKindGeneral || HasLocalSources(task)) && !allowsCloudWeekly(task) || task.BudgetCapCents <= 0 || budget <= 0 || settingsRevision == "" {
		return empty, errExternalApproval
	}
	if step == "" {
		step = externalDraft
	}
	goal := externalTaskPrompt(task)
	preview := ExternalApprovalPreview{
		Step: step, TaskRevision: task.Revision, SettingsRevision: settingsRevision,
		BudgetCapCents: minCap(task.BudgetCapCents, budget),
		Fields:         []ExternalInputField{{Name: "task_text", Value: goal}},
		SourceRefs:     []string{fmt.Sprintf("task:%s@%d", task.ID, task.Revision)},
	}
	policies, err := st.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
	if err != nil {
		return empty, err
	}
	preview.policyDigest = graphDigest(policies)
	evidenceDigest := ""
	if weekly != nil {
		evidenceDigest = graphDigest(weekly)
	}
	snapshot := executionSnapshot(task, evidenceDigest, preview.policyDigest)
	effective := policy.ResolveEffectivePolicy(policies)
	if !executionPermitted(snapshot, effective.ForbiddenActions) {
		return empty, errExternalApproval
	}
	var weeklyPrefs weeklyExecutionPreferences
	if allowsCloudWeekly(task) && (step == externalDraft || step == externalPlanning) {
		weeklyPrefs, err = weeklyGraphPreferences(ctx, st, task, time.Now().UTC())
		if err != nil {
			return empty, err
		}
		snapshot.PreferenceDigest = weeklyPrefs.digest()
	}
	if step == externalDraft || step == externalPlanning {
		preview.ArtifactBase, err = artifactBase(ctx, st, task.ID)
		if err != nil {
			return empty, err
		}
	}
	switch step {
	case externalPlanning:
		draft, err := st.GetAction(ctx, externalModelActionID(task))
		if err != nil {
			return empty, err
		}
		if draft != nil || task.ActiveRunID != "" {
			return empty, errors.New("本次修订已起草，请修订任务后重新规划")
		}
		preview.Purpose = "规划当前任务"
		preview.planningSnapshot = snapshot
		if weekly != nil {
			preview.weeklySourceCount = weekly.sourceCount
			preview.weeklyEvidenceAvailable = len(weekly.Changes) != 0
		}
		preview.plannerCandidates, err = plannerCatalog(ctx, st, task, snapshot.AllowedActions)
		if err != nil {
			return empty, err
		}
		preview.GraphDigest = graphDigest(snapshot)
		addPlannerFields(&preview, preview.plannerCandidates)
		if len(task.AcceptanceCriteria) != 0 {
			criteria, _ := json.Marshal(task.AcceptanceCriteria)
			preview.Fields = append(preview.Fields, ExternalInputField{Name: "acceptance_conditions", Value: string(criteria)})
			preview.Prompt += "\n\n验收条件：\n" + string(criteria)
		}
	case externalDraft:
		if task.ActiveRunID != "" {
			prior, err := st.GetAction(ctx, externalModelActionID(task))
			if err != nil {
				return empty, err
			}
			if prior != nil && prior.RunID == task.ActiveRunID && prior.State == core.ActionCompleted {
				saved, err := st.GetExternalResult(ctx, prior.ID)
				if err != nil {
					return empty, err
				}
				if saved != nil {
					if base, ok := saved.Data["artifact_base"].(string); ok {
						preview.ArtifactBase = base
					}
				}
			}
		}
		preview.Purpose = "起草当前任务"
		preview.Prompt = goal
		preview.execution, err = prepareExecutionGraph(ctx, st, task, snapshot, false)
		if err != nil {
			return empty, err
		}
		preview.GraphDigest = preview.execution.record.Digest
		if allowsCloudWeekly(task) {
			if weekly == nil {
				return empty, errExternalApproval
			}
			preview.execution.readerOutputs = weekly.readerOutputs
			if !preview.execution.hasReaderOutputs() {
				return empty, errGraphInputsChanged
			}
			intent, matched, conflict := compileWeeklyIntent(task, safeWeeklyRules(weeklyPrefs.rules, effective.ForbiddenTerms), weeklyPrefs.template != nil, weeklyPrefs.riskFirst, preview.execution.selection)
			if conflict {
				return empty, errors.New("请先确认本次周报的风险与变更顺序")
			}
			preview.weeklyIntent, preview.weeklyPreferences = &intent, weeklyPrefs.sources(matched)
			weekly.addDraftFields(&preview, task, preview.weeklyIntent)
		}
		addWriterFields(&preview, task, preview.execution)
	case externalReview:
		preview.Purpose = "复核当前任务草稿"
		draftAction, err := st.GetAction(ctx, externalModelActionID(task))
		if err != nil {
			return empty, err
		}
		if draftAction == nil || draftAction.State != core.ActionCompleted || draftAction.RunID != task.ActiveRunID {
			return empty, errors.New("请先完成当前修订的外部草稿")
		}
		artifacts, err := st.ListArtifactsByTask(ctx, task.ID)
		if err != nil {
			return empty, err
		}
		var draft core.Artifact
		for _, artifact := range artifacts {
			if artifact.RunID == draftAction.RunID && artifact.Version >= draft.Version {
				draft = artifact
			}
		}
		if draft.ID == "" {
			return empty, errors.New("当前修订没有可供复核的草稿")
		}
		if err := checkCloudReviewEvidence(ctx, st, task, draft); err != nil {
			return empty, err
		}
		record, graph, frozen, err := readExecutionGraph(ctx, st, task)
		if err != nil {
			return empty, err
		}
		if record == nil || frozen.PolicyDigest != preview.policyDigest {
			return empty, errGraphInputsChanged
		}
		preview.GraphDigest = record.Digest
		preview.execution = preparedExecutionGraph{record: *record, graph: graph, snapshot: frozen}
		const instruction = "独立对照任务要求复核草稿，列出具体遗漏和不确定项。只返回复核意见。"
		preview.Fields = append(preview.Fields, ExternalInputField{Name: "instructions", Value: instruction}, ExternalInputField{Name: "draft_text", Value: draft.Content})
		preview.SourceRefs = append(preview.SourceRefs, fmt.Sprintf("artifact:%s@%d#%s", draft.ID, draft.Version, digestString(draft.Content)))
		preview.Prompt = instruction + "\n\n任务文字：\n" + goal + "\n\n草稿：\n" + draft.Content
	default:
		return empty, errors.New("未知的云端步骤")
	}
	preview.OperationID = graphStepOperationID(task, preview)
	req := core.CapabilityRequest{Inputs: map[string]any{"prompt": preview.Prompt, "external_settings_revision": settingsRevision}}
	if _, err := runtime.ConfiguredPrompt(req); err != nil {
		return empty, err
	}
	configuration, ok := adapter.(interface {
		MatchesExternalSettings(core.CapabilityRequest) bool
	})
	if !ok || !configuration.MatchesExternalSettings(req) {
		return empty, errExternalApproval
	}
	target, ok := adapter.(interface{ ExternalDestination() (string, string) })
	if !ok {
		return empty, errExternalApproval
	}
	preview.Endpoint, preview.Model = target.ExternalDestination()
	if preview.Endpoint == "" || preview.Model == "" {
		return empty, errExternalApproval
	}
	preview.EstimatedCostCents = adapter.EstimatedCostCents(req)
	if preview.EstimatedCostCents <= 0 || preview.EstimatedCostCents > preview.BudgetCapCents {
		return empty, errors.New("配置的单次费用估算超过本次上限")
	}
	if len(policies) > 0 {
		if !effective.AllowUpload || !effective.AllowPaidCall || effective.LocalOnly {
			return empty, errExternalApproval
		}
		preview.BudgetCapCents = min(preview.BudgetCapCents, effective.BudgetCapCents)
		if preview.EstimatedCostCents > preview.BudgetCapCents {
			return empty, errExternalApproval
		}
	}
	if err := checkExternalTerms(preview.Prompt, task.Kind, effective.ForbiddenTerms); err != nil {
		return empty, err
	}
	for _, ref := range preview.SourceRefs {
		if err := checkExternalTerms(ref, task.Kind, effective.ForbiddenTerms); err != nil {
			return empty, err
		}
	}
	prior, err := st.GetAction(ctx, preview.OperationID)
	if err != nil {
		return empty, err
	}
	if prior == nil {
		spent, err := st.ExternalSpend(ctx, task.ID, runtime.ExternalInferenceAction, preview.OperationID)
		if err != nil {
			return empty, err
		}
		if spent > preview.BudgetCapCents || preview.EstimatedCostCents > preview.BudgetCapCents-spent {
			return empty, errors.New("本次调用将超过任务剩余费用上限")
		}
	}
	return preview, nil
}

func externalTaskPrompt(task core.Task) string {
	if strings.TrimSpace(task.Goal) == "" {
		return task.Title
	}
	return task.Goal
}

func (preview ExternalApprovalPreview) binding() string {
	data, _ := json.Marshal(preview)
	binding := preview.policyDigest + string(data)
	if len(preview.execution.readerOutputs) != 0 {
		binding += graphDigest(preview.execution.readerOutputs)
	}
	return digestString(binding)
}

func checkExternalOutput(ctx context.Context, st *store.Store, task core.Task, prompt string) error {
	policies, err := st.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
	if err != nil {
		return err
	}
	return checkExternalTerms(prompt, task.Kind, policy.ResolveEffectivePolicy(policies).ForbiddenTerms)
}

func checkExternalTerms(content string, kind core.TaskKind, terms []string) error {
	if kind == core.TaskKindWeeklyReport && weeklyRestrictedDraft(content, terms) {
		return ErrWeeklyRestrictedDraft
	}
	for _, term := range terms {
		term = strings.TrimSpace(term)
		if term != "" && strings.Contains(strings.ToLower(content), strings.ToLower(term)) {
			return errors.New("内容包含策略限制的字段")
		}
	}
	return nil
}

func digestString(value string) string {
	result := sha256.Sum256([]byte(value))
	return hex.EncodeToString(result[:])
}

func (s *Scheduler) WithdrawExternalApproval(ctx context.Context, taskID, token string) error {
	return s.store.RevokeExternalApproval(ctx, digestString(token), taskID)
}
