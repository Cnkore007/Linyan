package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

type preparedExecutionGraph struct {
	record        store.ExecutionGraphRecord
	graph         executionGraph
	snapshot      graphSnapshot
	selection     skills.SelectionResult
	catalog       []skills.ExecutionCandidate
	readerOutputs map[string]string
}

func executionCatalogRequest(task core.Task, local bool, grants []string) skills.ExecutionCatalogRequest {
	request := skills.ExecutionCatalogRequest{
		Scope: task.Scope, TaskKind: string(task.Kind), Query: task.Title + "\n" + task.Goal,
		Grants: grants, RequireLocal: local, CustomerID: weekly.CustomerID(task),
	}
	switch task.Kind {
	case core.TaskKindWeeklyReport:
		request.Capabilities = []string{"local_dedup", "evidence_check"}
	case core.TaskKindExpenseAudit:
		request.Capabilities = []string{"exact_cent_math", "local_table_parse"}
	case core.TaskKindShortVideo:
		request.Capabilities = []string{"storyboard_local"}
	}
	return request
}

func selectExecutionSkill(ctx context.Context, st *store.Store, candidates []skills.ExecutionCandidate, chosen string) (skills.SelectionResult, error) {
	selection := skills.SelectionResult{SelectedID: "none"}
	for _, candidate := range candidates {
		selection.Candidates = append(selection.Candidates, skills.SelectCandidate{ID: candidate.ID, Score: candidate.Score, Selected: candidate.ID == chosen})
		selection.MetaBytes += len(candidate.ID) + len(candidate.Version) + len(candidate.Description)
	}
	if chosen == "" {
		return selection, nil
	}
	for _, candidate := range candidates {
		if candidate.ID != chosen {
			continue
		}
		body, err := skills.LoadExecutionBody(ctx, st, candidate)
		if err != nil {
			return selection, err
		}
		selection.SelectedID, selection.SelectedName, selection.SelectedVersion = candidate.ID, candidate.ID, candidate.Version
		selection.SelectedDigest, selection.Body, selection.BodyBytes = digestString(body), body, len(body)
		return selection, nil
	}
	return selection, errGraphInputsChanged
}

func prepareExecutionGraph(ctx context.Context, st *store.Store, task core.Task, snapshot graphSnapshot, local bool) (preparedExecutionGraph, error) {
	record, graph, previous, err := readExecutionGraph(ctx, st, task)
	if err != nil {
		return preparedExecutionGraph{}, err
	}
	catalog, err := skills.ExecutionCatalog(ctx, st, executionCatalogRequest(task, local, snapshot.AllowedActions))
	if err != nil {
		return preparedExecutionGraph{}, err
	}
	origin := "local"
	if record != nil && record.Origin == "cloud" {
		if !local && len(graph.MissingInputs) != 0 {
			return preparedExecutionGraph{}, errors.New("请先补充当前计划要求的资料，或在本机继续")
		}
		if !local || len(graph.MissingInputs) == 0 && previous.EvidenceDigest == snapshot.EvidenceDigest {
			origin = "cloud"
		}
	}
	if origin == "local" {
		chosen := ""
		if len(catalog) != 0 && catalog[0].Score > 0 {
			chosen = catalog[0].ID
		}
		graph = defaultExecutionGraph(chosen)
	}
	selection, err := selectExecutionSkill(ctx, st, catalog, graph.SkillID)
	if err != nil && local && origin == "cloud" {
		return prepareLocalGraphFallback(ctx, st, task, snapshot, catalog)
	}
	if err != nil {
		return preparedExecutionGraph{}, err
	}
	snapshot.SkillVersion, snapshot.SkillDigest = selection.SelectedVersion, selection.SelectedDigest
	prepared := preparedExecutionGraph{record: graphRecord(task, graph, snapshot, origin), graph: graph, snapshot: snapshot, selection: selection, catalog: catalog}
	if origin == "cloud" && prepared.record.Digest != record.Digest {
		if local {
			return prepareLocalGraphFallback(ctx, st, task, snapshot, catalog)
		}
		return preparedExecutionGraph{}, errGraphInputsChanged
	}
	return prepared, nil
}

func prepareLocalGraphFallback(ctx context.Context, st *store.Store, task core.Task, snapshot graphSnapshot, catalog []skills.ExecutionCandidate) (preparedExecutionGraph, error) {
	chosen := ""
	if len(catalog) != 0 && catalog[0].Score > 0 {
		chosen = catalog[0].ID
	}
	selection, err := selectExecutionSkill(ctx, st, catalog, chosen)
	if err != nil {
		return preparedExecutionGraph{}, err
	}
	snapshot.SkillVersion, snapshot.SkillDigest = selection.SelectedVersion, selection.SelectedDigest
	graph := defaultExecutionGraph(chosen)
	return preparedExecutionGraph{record: graphRecord(task, graph, snapshot, "local"), graph: graph, snapshot: snapshot, selection: selection, catalog: catalog}, nil
}

func plannerCatalog(ctx context.Context, st *store.Store, task core.Task, grants []string) ([]skills.ExecutionCandidate, error) {
	catalog, err := skills.ExecutionCatalog(ctx, st, executionCatalogRequest(task, false, grants))
	if err != nil {
		return nil, err
	}
	allowed := make([]skills.ExecutionCandidate, 0, min(len(catalog), 8))
	for _, candidate := range catalog {
		if !graphID.MatchString(candidate.ID) || len(candidate.Version) > 80 || len(candidate.Description) > 320 ||
			checkExternalOutput(ctx, st, task, candidate.ID+"\n"+candidate.Version+"\n"+candidate.Description) != nil {
			continue
		}
		allowed = append(allowed, candidate)
		if len(allowed) == 8 {
			break
		}
	}
	return allowed, nil
}

func addPlannerFields(preview *ExternalApprovalPreview, candidates []skills.ExecutionCandidate) {
	example, _ := json.Marshal(defaultExecutionGraph(""))
	instruction := `为当前任务返回一个 JSON 对象。按示例结构返回三个角色及其依赖，步骤 ID 可改，但须同步更新依赖。skill_id 从候选 ID 中选一个，或用空字符串表示无需技能。确实缺资料时，返回空 skill_id、空 steps，并在 missing_inputs 中用 scope、requirements、time_range、evidence、acceptance 标记缺项。只能按此模式规划，不得添加工具、外部动作或自由文本字段。`
	if preview.weeklySourceCount != 0 {
		status := fmt.Sprintf("本机已选来源数：%d。存在可核对记录：%t。", preview.weeklySourceCount, preview.weeklyEvidenceAvailable)
		if preview.weeklySourceCount > 1 {
			status += " 可用一个 reader 读取全部来源，也可用多个 reader 并行读取。分组时，每个 reader 的 source_indexes 列出从 1 开始的来源编号，所有分组完整覆盖选定编号且互不重叠。每个 reader 无依赖，唯一 writer 依赖所有 reader，唯一 verifier 依赖所有 reader 和 writer。"
		}
		preview.Fields = append(preview.Fields, ExternalInputField{Name: "source_groups", Value: status})
		instruction += " " + status
	}
	catalogJSON, _ := json.Marshal(candidates)
	preview.Fields = append(preview.Fields,
		ExternalInputField{Name: "instructions", Value: instruction},
		ExternalInputField{Name: "graph_example", Value: string(example)},
		ExternalInputField{Name: "eligible_skills", Value: string(catalogJSON)},
	)
	preview.Prompt = strings.Join([]string{instruction, "结构示例：" + string(example), "候选：" + string(catalogJSON), "任务文字：\n" + preview.Fields[0].Value}, "\n\n")
}

func addWriterFields(preview *ExternalApprovalPreview, task core.Task, graph preparedExecutionGraph) {
	if preview.Step != externalDraft {
		return
	}
	if len(task.AcceptanceCriteria) != 0 {
		criteria, _ := json.Marshal(task.AcceptanceCriteria)
		preview.Fields = append(preview.Fields, ExternalInputField{Name: "acceptance_conditions", Value: string(criteria)})
		preview.Prompt += "\n\n验收条件：\n" + string(criteria)
	}
	if graph.selection.Body != "" && task.Kind != core.TaskKindWeeklyReport {
		preview.Fields = append(preview.Fields, ExternalInputField{Name: "skill_body", Value: graph.selection.Body})
		preview.Prompt += "\n\n当前技能的起草要求（仅用于撰写草稿）：\n" + graph.selection.Body
	}
}

func plannerSummary(graph executionGraph) string {
	if len(graph.MissingInputs) != 0 {
		labels := make([]string, 0, len(graph.MissingInputs))
		for _, key := range graph.MissingInputs {
			labels = append(labels, missingInputLabels[key])
		}
		return strings.Join(labels, "\n")
	}
	return "本机已验证计划。请分别预览并确认起草和复核。"
}

func previewGraphStep(preview ExternalApprovalPreview) string {
	switch preview.Step {
	case externalPlanning:
		return "planning"
	case externalReview:
		return "cloud-review"
	default:
		return preview.execution.graph.step(roleWriter).ID
	}
}

func graphStepOperationID(task core.Task, preview ExternalApprovalPreview) string {
	id := externalModelActionID(task)
	switch preview.Step {
	case externalDraft:
		// Existing draft ledgers use the base ID. A custom writer ID is bound
		// in the consent digest and in its own durable graph checkpoint.
		return id
	default:
		return fmt.Sprintf("%s:%s", id, preview.Step)
	}
}

func collectExecutionWeekly(ctx context.Context, st *store.Store, task core.Task, step string) (*cloudWeeklyInput, error) {
	if !allowsCloudWeekly(task) || step != externalPlanning && step != externalDraft && step != "" {
		return nil, nil
	}
	policies, err := st.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
	if err != nil {
		return nil, err
	}
	if slices.Contains(policy.ResolveEffectivePolicy(policies).ForbiddenActions, "read_local") {
		return nil, errExternalApproval
	}
	var graph executionGraph
	if step == externalDraft || step == "" {
		_, planned, _, err := readExecutionGraph(ctx, st, task)
		if err != nil {
			return nil, err
		}
		graph = planned
	}
	return collectCloudWeeklyInput(ctx, task, step, graph)
}

func checkCloudReviewEvidence(ctx context.Context, st *store.Store, task core.Task, draft core.Artifact) error {
	allowed, err := weekly.OutputAllowed(ctx, st, task, draft)
	if err != nil {
		return err
	}
	if !allowed || draft.Scope != task.Scope {
		return errGraphInputsChanged
	}
	evidence, err := st.ListEvidencesByTask(ctx, task.ID)
	if err != nil {
		return err
	}
	for _, entry := range evidence {
		if entry.ArtifactID != draft.ID || entry.ArtifactVersion != draft.Version ||
			entry.ArtifactContentSHA256 != digestString(draft.Content) || !entry.IndependentReview {
			continue
		}
		if entry.Verdict == "pass" || allowsCloudWeekly(task) && cloudWeeklyDraftVerified(entry) {
			return nil
		}
		break
	}
	return errors.New("请先通过当前草稿的本机证据核对")
}

func persistCloudAdvisory(ctx context.Context, st *store.Store, task *core.Task, preview ExternalApprovalPreview, action core.Action, receipt core.ExecutionReceipt) (string, error) {
	if preview.Step == externalReview {
		checkpoint := store.StepCheckpoint{
			StepID: "cloud-review", Role: roleVerifier, Status: "completed", Condition: "advisory_review",
			InputDigest: digestString(preview.Prompt), OutputDigest: digestString(receipt.ArtifactContent), Model: preview.Model,
		}
		if err := st.SaveStepCheckpoint(ctx, preview.execution.record, action.RunID, checkpoint); err != nil {
			return "", err
		}
		if err := recordGraphEvent(ctx, st, *task, action.RunID, checkpoint, learning.ExecutionExecuted, "", preview.SourceRefs); err != nil {
			return "", err
		}
		return receipt.ArtifactContent, nil
	}
	ids := make([]string, 0, len(preview.plannerCandidates))
	for _, candidate := range preview.plannerCandidates {
		ids = append(ids, candidate.ID)
	}
	graph, err := parseExecutionGraph(receipt.ArtifactContent, ids, preview.weeklySourceCount)
	if err != nil {
		return "", err
	}
	if preview.weeklySourceCount != 0 && !preview.weeklyEvidenceAvailable {
		if !slices.Contains(graph.MissingInputs, "evidence") {
			graph.MissingInputs = append(graph.MissingInputs, "evidence")
		}
		graph.SkillID, graph.Steps = "", []executionStep{}
	}
	selection, err := selectExecutionSkill(ctx, st, preview.plannerCandidates, graph.SkillID)
	if err != nil {
		return "", err
	}
	snapshot := preview.planningSnapshot
	snapshot.SkillVersion, snapshot.SkillDigest = selection.SelectedVersion, selection.SelectedDigest
	record := graphRecord(*task, graph, snapshot, "cloud")
	if err := st.SaveExecutionGraph(ctx, record); err != nil {
		return "", err
	}
	checkpoint := store.StepCheckpoint{
		StepID: "planning", Role: rolePlanner, Status: "completed", Condition: "valid_execution_graph",
		InputDigest: digestString(preview.Prompt), OutputDigest: graphDigest(graph), Model: preview.Model,
	}
	if err := st.SaveStepCheckpoint(ctx, record, action.RunID, checkpoint); err != nil {
		return "", err
	}
	if err := recordGraphEvent(ctx, st, *task, action.RunID, checkpoint, learning.ExecutionExecuted, "", preview.SourceRefs); err != nil {
		return "", err
	}
	if len(graph.MissingInputs) != 0 {
		waiting := core.WaitingItem{ID: "plan:" + action.ID, TaskID: task.ID, Scope: task.Scope, Kind: "missing_evidence",
			Title: "执行计划需要补充资料", Detail: plannerSummary(graph), CreatedAt: time.Now().UTC()}
		if err := st.UpsertWaitingItem(ctx, waiting); err != nil {
			return "", err
		}
		task.Status = core.TaskStatusWaitingUser
		if err := st.UpsertTask(ctx, *task); err != nil {
			return "", err
		}
	}
	return plannerSummary(graph), nil
}
