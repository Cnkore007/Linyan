package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

// RunOptions customizes a single execution attempt without mutating task ownership.
type RunOptions struct {
	PreferredEngineID             string
	ExpectedModelSettingsRevision string
	ExternalApprovalToken         string
	ExternalStep                  string `json:"external_step"`
	RawCommits                    []string
	ReleaseReceipts               []string
	HasTemplate                   bool
	TimeRangeLabel                string
	ExpenseItems                  []ExpenseItem
	AllowUpload                   bool
	AllowPaidCall                 bool
	BudgetCapCents                int64
	HandoffNote                   string
	AuthorClaimOverride           string // Used to test blind verifier immunity to false author claims
	ForceUnsupportedPhrase        string // Used by Gate 4 acceptance test
	UseAdaptiveRanker             bool
}

// RunResult returns everything needed by the UI, CLI, and acceptance gates.
type RunResult struct {
	Task               core.Task              `json:"task"`
	Run                core.Run               `json:"run"`
	Plan               core.ExecutionPlan     `json:"plan"`
	SkillSelect        skills.SelectionResult `json:"skill_selection"`
	Artifact           core.Artifact          `json:"artifact"`
	Evidence           core.Evidence          `json:"evidence"`
	AuthorGrant        core.ContextGrant      `json:"author_grant"`
	ReviewGrant        core.ContextGrant      `json:"review_grant"`
	Recalled           memory.RecallResult    `json:"recalled"`
	Waiting            *core.WaitingItem      `json:"waiting_item,omitempty"`
	ExternalStepResult *ExternalStepResult    `json:"external_step_result,omitempty"`
}

type ExternalStepResult struct {
	Step        string `json:"step"`
	OperationID string `json:"operation_id"`
	Content     string `json:"content"`
}

// TaskDetail bundles a task with its complete history for the expanded multi-pane workbench.
type TaskDetail struct {
	WeeklyReuse           []WeeklyReuse       `json:"weekly_reuse,omitempty"`
	UnverifiedArtifactIDs []string            `json:"unverified_artifact_ids"`
	Task                  core.Task           `json:"task"`
	Runs                  []core.Run          `json:"runs"`
	Artifacts             []core.Artifact     `json:"artifacts"`
	Evidences             []core.Evidence     `json:"evidences"`
	Actions               []core.Action       `json:"actions"`
	Grants                []core.ContextGrant `json:"grants"`
	Waiting               []core.WaitingItem  `json:"waiting"`
	Adoptions             []memory.PinnedRef  `json:"adoptions"`
}

// Scheduler is Linyan's single unified task orchestrator.
type Scheduler struct {
	store                 *store.Store
	mem                   *memory.Service
	skills                *skills.Registry
	ranker                *learning.Ranker
	gov                   *governor.Governor
	router                *routing.Router
	multiNode             *MultiNodeCoordinator
	localRunsMu           sync.Mutex
	localRuns             map[string]context.CancelFunc
	localInferenceRunning bool
}

func New(
	st *store.Store,
	mem *memory.Service,
	sk *skills.Registry,
	ranker *learning.Ranker,
	gov *governor.Governor,
	router *routing.Router,
) *Scheduler {
	return &Scheduler{
		store:     st,
		mem:       mem,
		skills:    sk,
		ranker:    ranker,
		gov:       gov,
		router:    router,
		multiNode: NewMultiNodeCoordinator(st),
	}
}

func (s *Scheduler) MultiNode() *MultiNodeCoordinator { return s.multiNode }

// CreateTask persists a new task at revision 1.
func (s *Scheduler) CreateTask(ctx context.Context, t core.Task) (core.Task, error) {
	if t.ID == "" {
		t.ID = store.NewID("task")
	}
	if t.Scope == "" {
		t.Scope = string(core.ScopePersonal)
	}
	if t.Kind == "" {
		t.Kind = core.TaskKindGeneral
	}
	if t.Revision <= 0 {
		t.Revision = 1
	}
	if t.Status == "" {
		t.Status = core.TaskStatusPending
	}
	now := time.Now().UTC()
	t.CreatedAt = now
	t.UpdatedAt = now
	if err := s.store.UpsertTask(ctx, t); err != nil {
		return core.Task{}, err
	}
	return t, nil
}

// RunTask executes one complete, isolated, evidence-verified attempt for taskID.
func (s *Scheduler) RunTask(ctx context.Context, taskID string, opts RunOptions) (RunResult, error) {
	var t *core.Task
	var dispatchEpoch int64
	var startingArtifactBase string
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		var err error
		t, err = getControlledTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		dispatchEpoch, err = tx.TaskDispatchEpoch(ctx, taskID)
		if err != nil {
			return err
		}
		startingArtifactBase, err = artifactBase(ctx, tx, taskID)
		return err
	})
	if err != nil {
		return RunResult{}, err
	}
	if t.Status == core.TaskStatusCancelled {
		return RunResult{}, errors.New("scheduler: task is cancelled")
	}
	initialStatus := t.Status

	if t.Kind == core.TaskKindExpenseAudit && len(opts.ExpenseItems) == 0 {
		return RunResult{}, errors.New("未提供费用明细，无法核算")
	}
	selections, err := taskLocalSources(*t)
	if err != nil {
		return RunResult{}, err
	}
	sourceBacked := HasLocalSources(*t)
	externalRequested := opts.PreferredEngineID == runtime.ConfiguredExternalID
	if opts.ExternalStep != "" && !externalRequested {
		return RunResult{}, errExternalApproval
	}
	if externalRequested && t.Status == core.TaskStatusPaused {
		return RunResult{}, errExternalPaused
	}
	if externalRequested && ((sourceBacked || t.Kind != core.TaskKindGeneral) && !allowsCloudWeekly(*t) || t.LocalOnly ||
		!opts.AllowUpload || !opts.AllowPaidCall || opts.ExternalApprovalToken == "" || t.BudgetCapCents <= 0 || opts.BudgetCapCents <= 0) {
		return RunResult{}, errors.New("云端步骤需要符合范围的任务、明确授权上传及付费，以及正数费用上限")
	}
	localExecutionOnly := t.LocalOnly || sourceBacked && !externalRequested
	if sourceBacked && !externalRequested {
		opts.PreferredEngineID = ""
	}

	now := time.Now().UTC()
	evidenceAsOf := now
	if t.Kind == core.TaskKindWeeklyReport && !t.CreatedAt.IsZero() {
		evidenceAsOf = t.CreatedAt.UTC()
	}
	runID := store.NewID("run")

	var localCheckpoint *store.LocalModelCheckpoint
	if t.Kind == core.TaskKindGeneral && !sourceBacked {
		s.localRunsMu.Lock()
		localActive := s.localRuns[t.ID] != nil
		s.localRunsMu.Unlock()
		if localActive {
			return RunResult{}, errors.New("任务的本机模型请求正在运行，请稍后继续")
		}
		localCheckpoint, err = s.store.GetLocalModelCheckpoint(ctx, *t)
		if err != nil {
			return RunResult{}, err
		}
		if localCheckpoint != nil {
			if opts.PreferredEngineID != "" && opts.PreferredEngineID != localCheckpoint.EngineID {
				return RunResult{}, errors.New("此任务已有待继续的本机草稿，请先处理当前任务")
			}
			opts.PreferredEngineID = localCheckpoint.EngineID
			runID = localCheckpoint.RunID
		}
	}

	// Resolve effective policy across personal, project and task.
	polList, err := s.store.ListPolicies(ctx, string(core.ScopePersonal), t.Scope, "task:"+t.ID)
	if err != nil {
		return RunResult{}, err
	}
	effPol := policy.ResolveEffectivePolicy(append(polList, core.Policy{
		Scope:          "task:" + t.ID,
		AllowUpload:    opts.AllowUpload && !localExecutionOnly,
		AllowPaidCall:  opts.AllowPaidCall,
		AllowDownload:  false,
		LocalOnly:      localExecutionOnly,
		BudgetCapCents: minCap(t.BudgetCapCents, opts.BudgetCapCents),
	}))

	var recalled memory.RecallResult
	var sel skills.SelectionResult
	var execution preparedExecutionGraph
	var weeklyPrefs weeklyExecutionPreferences
	var snapshots []localsource.Snapshot
	if !externalRequested {
		rules, err := s.mem.ScopedRules(ctx, t.Scope, now)
		if err != nil {
			return RunResult{}, err
		}
		recalled, err = s.mem.Recall(ctx, memory.RecallQuery{
			Scope: t.Scope, CustomerID: weekly.CustomerID(*t), Query: t.Title + " " + t.Goal,
			IncludePersonal: true, SkipRules: true, Limit: 20, Now: now,
		})
		if err != nil {
			return RunResult{}, err
		}
		recalled.Rules = slices.DeleteFunc(rules, func(rule core.MemoryNode) bool { return !weekly.MemoryMatchesCustomer(*t, rule) })
		var window weekly.Window
		if t.Kind == core.TaskKindWeeklyReport {
			window = weekly.EvidenceWindow(*t, evidenceAsOf)
			if label := weekly.PeriodLabel(*t); label != "" {
				opts.TimeRangeLabel = label
			}
			weeklyPrefs, err = weeklyGraphPreferences(ctx, s.store, *t, now)
			if err != nil {
				return RunResult{}, err
			}
			recalled.Rules = weeklyPrefs.rules
		}
		if sourceBacked {
			snapshots, err = localsource.CollectWindow(ctx, selections, window.Start, window.EndExclusive())
			if err != nil {
				return RunResult{}, err
			}
			filterWeeklyPeriodSnapshots(*t, window, snapshots)
		}
		snapshot := executionSnapshot(*t, graphEvidenceForLocal(snapshots, opts), graphDigest(polList))
		if !executionPermitted(snapshot, effPol.ForbiddenActions) {
			return RunResult{}, errors.New("当前策略禁止执行此任务所需的本机步骤")
		}
		if t.Kind == core.TaskKindWeeklyReport {
			snapshot.PreferenceDigest = weeklyPrefs.digest()
		}
		execution, err = prepareExecutionGraph(ctx, s.store, *t, snapshot, true)
		if err != nil {
			return RunResult{}, err
		}
		sel = execution.selection
	}

	// Build CapabilityRequest and route via unified router.
	capReq := core.CapabilityRequest{
		RequestID:         store.NewID("req"),
		Operation:         string(t.Kind),
		OperationVersion:  "1.0",
		TaskID:            t.ID,
		TaskRevision:      t.Revision,
		Scope:             t.Scope,
		LocalOnly:         effPol.LocalOnly,
		AllowUpload:       effPol.AllowUpload,
		AllowPaidCall:     effPol.AllowPaidCall,
		BudgetCapCents:    effPol.BudgetCapCents,
		PreferredEngineID: opts.PreferredEngineID,
		Deterministic:     sourceBacked || t.Kind == core.TaskKindExpenseAudit || t.Kind == core.TaskKindWeeklyReport || t.Kind == core.TaskKindShortVideo,
	}
	if externalRequested {
		capReq.Deterministic = false
		capReq.Inputs = map[string]any{"external_settings_revision": opts.ExpectedModelSettingsRevision}
	} else if t.Kind == core.TaskKindGeneral && !sourceBacked {
		localInput := ExternalApprovalPreview{Step: externalDraft, Prompt: externalTaskPrompt(*t)}
		addWriterFields(&localInput, *t, execution)
		capReq.Inputs = map[string]any{"prompt": localInput.Prompt}
	}
	var plan core.ExecutionPlan
	var adapter runtime.ExecutorAdapter
	if localCheckpoint != nil {
		plan = localCheckpoint.Result.Plan
	} else {
		plan, adapter = s.router.Plan(ctx, capReq)
	}
	if adapter == nil && localCheckpoint == nil {
		t.Status = core.TaskStatusWaitingUser
		_ = s.store.SetRunStatusAtRevision(ctx, *t)
		return RunResult{Task: *t, Plan: plan, SkillSelect: sel, Recalled: recalled}, errors.New(plan.Decision.WhyChosen)
	}

	// Author grant explicitly excludes send_email/publish/pay unless authorized.
	exp := now.Add(30 * time.Minute)
	authorGrant := core.ContextGrant{
		ID:             fmt.Sprintf("grant-author-%s-%s", t.ID, runID),
		TaskID:         t.ID,
		RunID:          runID,
		TaskRevision:   t.Revision,
		Role:           "author",
		AllowedScopes:  []string{t.Scope},
		AllowedActions: []string{"read_local", "draft_local", "dedup_commits"},
		DeniedActions:  []string{"send_email", "publish", "pay", "merge"},
		ExpiresAt:      &exp,
	}
	if externalRequested && plan.EngineID == runtime.ConfiguredExternalID {
		authorGrant.Role = runtime.ExternalModelExecutionRole
		authorGrant.AllowedActions = []string{runtime.ExternalInferenceAction, externalUploadGrant, externalPaidGrant}
	}
	if !externalRequested {
		if t.Kind == core.TaskKindWeeklyReport {
			authorGrant.AllowedActions = slices.DeleteFunc(authorGrant.AllowedActions, func(action string) bool {
				return slices.Contains(effPol.ForbiddenActions, action)
			})
		}
		if err := s.store.UpsertGrant(ctx, authorGrant); err != nil {
			return RunResult{}, err
		}
	}

	var modelReceipt core.ExecutionReceipt
	if externalRequested {
		if plan.EngineID != runtime.ConfiguredExternalID || plan.CostUpperCents <= 0 {
			return RunResult{}, errors.New("外部模型当前不可用")
		}
		action, receipt, err := s.executeExternalModel(ctx, *t, capReq, plan, adapter, authorGrant, opts)
		if err != nil {
			return RunResult{}, err
		}
		if opts.ExternalStep == externalPlanning || opts.ExternalStep == externalReview {
			return s.externalAdvisoryResult(ctx, *t, action, opts, plan)
		}
		result, _, err := s.publishExternalResult(ctx, *t, action, receipt)
		result.Plan, result.SkillSelect, result.Recalled = plan, sel, recalled
		if action.RunID == authorGrant.RunID {
			result.AuthorGrant = authorGrant
		}
		return result, err
	}
	writerStep := execution.graph.step(roleWriter)
	writerAdapter := adapter
	if localCheckpoint != nil {
		writerAdapter = s.router.AdapterByID(plan.EngineID)
	}
	model := localWriterModel(writerAdapter, plan)
	var requestIdentity string
	if configured, ok := writerAdapter.(interface{ ConfiguredRequestIdentity() string }); ok {
		requestIdentity = digestString(configured.ConfiguredRequestIdentity())
	}
	if localCheckpoint != nil && writerAdapter == nil && localCheckpoint.Result.Model != "" {
		model = localCheckpoint.Result.Model
		requestIdentity = localCheckpoint.Result.ModelConfigDigest
	}
	writerCheckpoint := store.StepCheckpoint{StepID: writerStep.ID, Role: writerStep.Role, Status: "running",
		Condition: writerStep.Accept, Model: model, InputDigest: localWriterInput(execution, capReq, plan, model, requestIdentity), ArtifactBase: startingArtifactBase}
	if err := startLocalGraph(ctx, s.store, *t, execution, runID, dispatchEpoch, writerCheckpoint, localCheckpoint != nil); err != nil {
		return RunResult{}, err
	}
	if isLocalModel(plan.EngineID) {
		runCtx, endLocalRun, err := s.beginLocalModelRun(ctx, *t, runID, dispatchEpoch, plan.EstimatedMemMiB, localCheckpoint != nil)
		if err != nil {
			return RunResult{}, err
		}
		defer endLocalRun()
		defer s.pauseFailedLocalModel(ctx, *t, runID)
		if localCheckpoint == nil {
			modelReceipt, err = adapter.Execute(runCtx, capReq, authorGrant)
			if err != nil {
				return RunResult{}, err
			}
			if modelReceipt.ErrorMessage != "" {
				return RunResult{}, errors.New(modelReceipt.ErrorMessage)
			}
			localCheckpoint = &store.LocalModelCheckpoint{
				RunID: runID, EngineID: plan.EngineID, StartedAt: now,
				Result: store.LocalModelResult{Plan: plan, Receipt: modelReceipt, Model: model, ModelConfigDigest: requestIdentity},
			}
			persisted, err := s.checkpointLocalModel(runCtx, *t, *localCheckpoint)
			if err != nil {
				return RunResult{}, err
			}
			if persisted.Status == core.TaskStatusPaused {
				return RunResult{Task: persisted, Plan: plan, SkillSelect: sel, Recalled: recalled}, nil
			}
		}
		modelReceipt = localCheckpoint.Result.Receipt
	} else if !sourceBacked {
		_, _ = adapter.Execute(ctx, capReq, authorGrant)
	}
	localRefs, localRaw, localBytes := localEvidence(snapshots)
	if t.Kind == core.TaskKindWeeklyReport {
		snapshots = weeklySourceExcerpts(snapshots)
	}
	localSection := renderLocalSources(snapshots, effPol.ForbiddenTerms, t.Kind == core.TaskKindWeeklyReport)

	draftContent := ""
	artifactTitle := t.Title + " · 草稿"
	artifactKind := "markdown_draft"
	var sources []string
	var expectedTotal int64
	hasExpectedTotal := false
	hasTemplate := false
	var weeklyPreferenceSources []string
	var weeklyIntent *store.WeeklyIntentSnapshot
	var waitingItem *core.WaitingItem

	switch t.Kind {
	case core.TaskKindWeeklyReport:
		template, templateRiskFirst := weeklyPrefs.template, weeklyPrefs.riskFirst
		hasTemplate = template != nil
		if template != nil {
			weeklyPreferenceSources = append(weeklyPreferenceSources, template.Reference())
		}
		intent, matched, conflict := compileWeeklyIntent(*t, safeWeeklyRules(recalled.Rules, effPol.ForbiddenTerms), hasTemplate, templateRiskFirst, sel)
		weeklyIntent = &intent
		for _, rule := range matched {
			weeklyPreferenceSources = append(weeklyPreferenceSources, "memory:"+rule.ID)
		}
		if conflict {
			item := core.WaitingItem{
				ID: store.NewID("wait"), TaskID: t.ID, Scope: t.Scope, Kind: "conflicting_preference",
				Title: "周报排版规则冲突", Detail: "请确认本次先列风险还是先列变更。", CreatedAt: now,
			}
			waitingItem = &item
		}
		rows := weeklyReportRows(*t, evidenceAsOf, opts.RawCommits, opts.ReleaseReceipts, localRaw)
		sources = weeklyArtifactSources(rows)
		for _, row := range rows {
			sources = append(sources, weeklySourceLinks(row, effPol.ForbiddenTerms)...)
		}
		draftContent = buildWeeklyReportDraft(
			*t, rows, intent.RiskFirst, hasTemplate, opts.TimeRangeLabel,
			effPol.ForbiddenTerms, opts.ForceUnsupportedPhrase, localSection,
		)
	case core.TaskKindExpenseAudit:
		audit := computeExpenseAudit(opts.ExpenseItems)
		draftContent = audit.FormattedTable
		expectedTotal = audit.TotalCents
		hasExpectedTotal = true
		artifactTitle = t.Title + " · 核算表"
		artifactKind = "expense_audit"
		sources = []string{"local-expense-table"}
	case core.TaskKindShortVideo:
		draftContent = buildShortVideoStoryboard(*t)
		artifactTitle = t.Title + " · 本地分镜草稿"
		artifactKind = "storyboard"
		sources = []string{"user-request"}
	default:
		draftContent = fmt.Sprintf("# %s\n\n%s\n\n- 状态：已在本机完成初步整理，未执行外发或付费操作。\n", t.Title, t.Goal)
		sources = []string{"user-request"}
	}

	if t.Kind == core.TaskKindGeneral && runtime.IsConfiguredModel(plan.EngineID) && !sourceBacked {
		draftContent = modelReceipt.ArtifactContent
		sources = modelReceipt.Sources
	}
	if t.Kind != core.TaskKindWeeklyReport && localSection != "" {
		draftContent = strings.TrimRight(draftContent, "\n") + "\n\n" + localSection
	}
	sources = append(sources, weeklyPreferenceSources...)
	sources = append(sources, localRefs...)
	if t.Kind == core.TaskKindWeeklyReport {
		artifactTitle = weeklySafeDraft(artifactTitle, effPol.ForbiddenTerms)
		sources = safeWeeklySources(sources, effPol.ForbiddenTerms)
	}

	var currentLocalTask *core.Task
	persistRun := func(runStore *store.Store) (RunResult, error) {
		if weeklyIntent != nil {
			currentTerms, err := weeklyEditRestrictions(ctx, runStore, *t, &store.WeeklyReviewInputs{ForbiddenTerms: effPol.ForbiddenTerms})
			if err != nil {
				return RunResult{}, err
			}
			effPol.ForbiddenTerms = currentTerms
			artifactTitle = weeklySafeDraft(artifactTitle, currentTerms)
			draftContent = weeklySafeDraft(draftContent, currentTerms)
			sources = safeWeeklySources(sources, currentTerms)
			if slices.Contains(authorGrant.AllowedActions, "draft_local") {
				trialID, trialSources, err := weeklyEvolutionLayout(ctx, runStore, *t, weeklyIntent, evidenceAsOf, opts.RawCommits, opts.ReleaseReceipts, localRaw, currentTerms)
				if err != nil {
					return RunResult{}, err
				}
				if trialID != "" {
					before := draftContent
					rows := weeklyReportRows(*t, evidenceAsOf, opts.RawCommits, opts.ReleaseReceipts, localRaw)
					draftContent = buildWeeklyReportDraft(*t, rows, weeklyIntent.RiskFirst, hasTemplate, opts.TimeRangeLabel,
						currentTerms, opts.ForceUnsupportedPhrase, localSection)
					if err := recordWeeklyDraftTrial(ctx, runStore, *t, runID, trialID, before, draftContent, sources, trialSources); err != nil {
						return RunResult{}, err
					}
				}
			}
		}
		sum := sha256.Sum256([]byte(draftContent))
		existingArts, err := runStore.ListArtifactsByTask(ctx, t.ID)
		if err != nil {
			return RunResult{}, err
		}
		art := core.Artifact{
			ID:            store.NewID("art"),
			TaskID:        t.ID,
			RunID:         runID,
			Version:       nextArtifactVersion(existingArts),
			Scope:         t.Scope,
			Kind:          artifactKind,
			Title:         artifactTitle,
			Content:       draftContent,
			ContentSHA256: hex.EncodeToString(sum[:]),
			Sources:       sources,
			CreatedAt:     now,
		}
		if err := runStore.UpsertArtifact(ctx, art); err != nil {
			return RunResult{}, err
		}

		// Independent blind review with restricted read-only grant (author claims NEVER passed in).
		reviewGrant := policy.BuildReviewerGrant(*t, runID, []string{art.ID}, now)
		if err := runStore.UpsertGrant(ctx, reviewGrant); err != nil {
			return RunResult{}, err
		}

		reviewInput := BlindReviewInput{
			Task:             *t,
			Grant:            reviewGrant,
			Artifact:         art,
			RawCommits:       opts.RawCommits,
			LocalSourceInput: localRaw,
			ReleaseReceipts:  opts.ReleaseReceipts,
			EvidenceAsOf:     evidenceAsOf,
			ForbiddenTerms:   effPol.ForbiddenTerms,
			ExpectedTotalCts: expectedTotal,
			HasExpectedTotal: hasExpectedTotal,
			TimeRangeLabel:   opts.TimeRangeLabel,
			MissingTemplate:  t.Kind == core.TaskKindWeeklyReport && !hasTemplate,
			WeeklyIntent:     weeklyIntent,
		}
		if err := bindWeeklyInputs(&reviewInput, authorGrant.AllowedActions, weeklyPreferenceSources); err != nil {
			return RunResult{}, err
		}
		if err := loadWeeklyActionAudit(ctx, runStore, &reviewInput); err != nil {
			return RunResult{}, err
		}
		ev, _, err := RunBlindVerification(reviewInput)
		if err != nil {
			return RunResult{}, err
		}
		if err := saveWeeklyReviewInputs(ctx, runStore, reviewInput); err != nil {
			return RunResult{}, err
		}
		if modelReceipt.Status == "incomplete" {
			const incompleteDraft = "模型提前结束，当前草稿可能缺少内容。"
			ev.Verdict = "fail"
			ev.UnverifiedItems = append(ev.UnverifiedItems, incompleteDraft)
			ev.Findings = append(ev.Findings, core.EvidenceFinding{
				Severity:       "error",
				Code:           "INCOMPLETE_MODEL_OUTPUT",
				Message:        incompleteDraft,
				Recommendation: "检查已生成的草稿并补齐缺项。",
			})
		}
		if err := ApplyWeeklyEvolutionTrial(ctx, runStore, reviewInput, &ev); err != nil {
			return RunResult{}, err
		}
		writerCheckpoint.Status, writerCheckpoint.OutputDigest = "completed", art.ContentSHA256
		condition := ""
		if weeklyIntent != nil {
			condition = weeklyIntent.SkillCondition
		} else if isLocalModel(plan.EngineID) && sel.Body != "" {
			condition = "skill_body_in_prompt"
		}
		if err := saveWriterAttribution(ctx, runStore, *t, execution, runID, writerCheckpoint, condition, sources); err != nil {
			return RunResult{}, err
		}
		if err := saveVerifierCheckpoint(ctx, runStore, *t, execution, runID, ev, sources); err != nil {
			return RunResult{}, err
		}
		if err := runStore.InsertEvidence(ctx, ev); err != nil {
			return RunResult{}, err
		}

		ctxStats := core.ContextStats{
			RoutingBytes:    len(t.Title) + len(t.Goal),
			SkillMetaBytes:  sel.MetaBytes,
			SkillBodyBytes:  sel.BodyBytes,
			ToolSchemaBytes: 0, // Deterministic local path loads zero external tool schemas.
			OfflineBytes:    localBytes,
		}

		fin := time.Now().UTC()
		finalStatus := core.TaskStatusCompleted
		if ev.Verdict == "fail" || waitingItem != nil {
			finalStatus = core.TaskStatusWaitingUser
			if waitingItem == nil {
				w := core.WaitingItem{
					ID:        store.NewID("wait"),
					TaskID:    t.ID,
					Scope:     t.Scope,
					Kind:      "missing_evidence",
					Title:     "盲审发现证据缺项或违规表述",
					Detail:    ev.Findings[0].Message,
					CreatedAt: now,
				}
				waitingItem = &w
			}
			if err := runStore.UpsertWaitingItem(ctx, *waitingItem); err != nil {
				return RunResult{}, err
			}
		}

		prevRuns, _ := runStore.ListRunsByTask(ctx, t.ID)
		cost := plan.CostUpperCents
		if runtime.IsConfiguredModel(plan.EngineID) && !sourceBacked {
			cost = modelReceipt.CostCents
		}
		run := core.Run{
			ID:           runID,
			TaskID:       t.ID,
			TaskRevision: t.Revision,
			EngineID:     plan.EngineID,
			ExecutorID:   plan.EngineID,
			Epoch:        int64(len(prevRuns) + 1),
			Status:       finalStatus,
			HandoffNote:  opts.HandoffNote,
			CostCents:    cost,
			ContextStats: ctxStats,
			StartedAt:    now,
			FinishedAt:   &fin,
		}
		if localCheckpoint != nil {
			run.StartedAt = localCheckpoint.StartedAt
		}
		if err := runStore.UpsertRun(ctx, run); err != nil {
			return RunResult{}, err
		}

		if currentLocalTask != nil {
			err = runStore.SetLocalModelRunStatus(ctx, *currentLocalTask, runID, finalStatus)
			if err == nil {
				err = runStore.DeleteLocalModelCheckpoint(ctx, t.ID)
			}
		} else {
			t.Status = finalStatus
			t.ActiveRunID = runID
			err = runStore.UpsertTask(ctx, *t)
		}
		if err != nil {
			return RunResult{}, err
		}

		if currentLocalTask != nil {
			updatedTask, err := runStore.GetTask(ctx, t.ID)
			if err != nil {
				return RunResult{}, err
			}
			t = updatedTask
		}

		return RunResult{
			Task:        *t,
			Run:         run,
			Plan:        plan,
			SkillSelect: sel,
			Artifact:    art,
			Evidence:    ev,
			AuthorGrant: authorGrant,
			ReviewGrant: reviewGrant,
			Recalled:    recalled,
			Waiting:     waitingItem,
		}, nil
	}
	var result RunResult
	err = s.store.Transaction(ctx, func(tx *store.Store) error {
		current, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if current == nil || current.Revision != t.Revision || current.Status == core.TaskStatusCancelled {
			return errors.New("任务已修订或取消，已丢弃旧结果")
		}
		if isLocalModel(plan.EngineID) && current.ActiveRunID != runID {
			return errors.New("本机模型运行已被替代")
		}
		if current.Status == core.TaskStatusPaused && (isLocalModel(plan.EngineID) || initialStatus != core.TaskStatusPaused) {
			result = RunResult{Task: *current, Plan: plan, SkillSelect: sel, Recalled: recalled}
			return nil
		}
		currentEpoch, err := tx.TaskDispatchEpoch(ctx, t.ID)
		if err != nil {
			return err
		}
		if currentEpoch != dispatchEpoch {
			return errors.New("任务已冻结，已丢弃旧结果")
		}
		if err := validateLocalGraphInputs(ctx, tx, *current, execution, startingArtifactBase); err != nil {
			return err
		}
		graph, err := tx.GetExecutionGraph(ctx, current.ID, current.Revision)
		if err != nil {
			return err
		}
		if graph == nil || graph.Digest != execution.record.Digest {
			return errGraphInputsChanged
		}
		if isLocalModel(plan.EngineID) {
			currentLocalTask = current
		}
		result, err = persistRun(tx)
		return err
	})
	return result, err
}

// GetTaskDetail returns the full expanded workbench view for a task.
func (s *Scheduler) GetTaskDetail(ctx context.Context, taskID string) (*TaskDetail, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil || t == nil {
		return nil, err
	}
	runs, _ := s.store.ListRunsByTask(ctx, taskID)
	arts, _ := s.store.ListArtifactsByTask(ctx, taskID)
	evs, _ := s.store.ListEvidencesByTask(ctx, taskID)
	acts, _ := s.store.ListActionsByTask(ctx, taskID)
	grants, _ := s.store.ListGrantsByTask(ctx, taskID)
	allWait, _ := s.store.ListWaitingItems(ctx, false)
	var taskWait []core.WaitingItem
	for _, w := range allWait {
		if w.TaskID == taskID {
			taskWait = append(taskWait, w)
		}
	}
	adoptions, err := s.mem.Adoptions(ctx, *t)
	if err != nil {
		return nil, err
	}
	unverified, err := s.store.UnverifiedEditedArtifacts(ctx, taskID)
	if err != nil {
		return nil, err
	}
	detail := &TaskDetail{
		UnverifiedArtifactIDs: unverified,
		Task:                  *t,
		Runs:                  runs,
		Artifacts:             arts,
		Evidences:             evs,
		Actions:               acts,
		Grants:                grants,
		Waiting:               taskWait,
		Adoptions:             adoptions,
	}
	if err := weeklyDetailView(ctx, s.store, detail); err != nil {
		return nil, err
	}
	return detail, nil
}

func minCap(a, b int64) int64 {
	if a <= 0 && b <= 0 {
		return 0
	}
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}
