package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/sect"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

// RunOptions customizes a single execution attempt without mutating task ownership.
type RunOptions struct {
	PreferredEngineID             string
	ExpectedModelSettingsRevision string
	RawCommits                    []string
	ReleaseReceipts               []string
	HasTemplate                   bool
	TimeRangeLabel                string
	ExpenseItems                  []ExpenseItem
	BillingEntity                 string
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
	Task        core.Task              `json:"task"`
	Run         core.Run               `json:"run"`
	Plan        core.ExecutionPlan     `json:"plan"`
	SkillSelect skills.SelectionResult `json:"skill_selection"`
	Artifact    core.Artifact          `json:"artifact"`
	Evidence    core.Evidence          `json:"evidence"`
	AuthorGrant core.ContextGrant      `json:"author_grant"`
	ReviewGrant core.ContextGrant      `json:"review_grant"`
	Recalled    memory.RecallResult    `json:"recalled"`
	Waiting     *core.WaitingItem      `json:"waiting_item,omitempty"`
}

// TaskDetail bundles a task with its complete history for the expanded multi-pane workbench.
type TaskDetail struct {
	Task      core.Task           `json:"task"`
	Runs      []core.Run          `json:"runs"`
	Artifacts []core.Artifact     `json:"artifacts"`
	Evidences []core.Evidence     `json:"evidences"`
	Actions   []core.Action       `json:"actions"`
	Grants    []core.ContextGrant `json:"grants"`
	Waiting   []core.WaitingItem  `json:"waiting"`
}

// Scheduler is Linyan's single unified task orchestrator.
type Scheduler struct {
	store     *store.Store
	mem       *memory.Service
	skills    *skills.Registry
	ranker    *learning.Ranker
	sect      *sect.Ledger
	gov       *governor.Governor
	router    *routing.Router
	multiNode *MultiNodeCoordinator
}

func New(
	st *store.Store,
	mem *memory.Service,
	sk *skills.Registry,
	ranker *learning.Ranker,
	sectLedger *sect.Ledger,
	gov *governor.Governor,
	router *routing.Router,
) *Scheduler {
	return &Scheduler{
		store:     st,
		mem:       mem,
		skills:    sk,
		ranker:    ranker,
		sect:      sectLedger,
		gov:       gov,
		router:    router,
		multiNode: NewMultiNodeCoordinator(st),
	}
}

func (s *Scheduler) MultiNode() *MultiNodeCoordinator { return s.multiNode }

// ReconcileOnStartup marks any interrupted "running" tasks as paused and flags unknown
// external actions in the "等你处理" queue — never auto-replaying side effects.
func (s *Scheduler) ReconcileOnStartup(ctx context.Context) (int, error) {
	count := 0
	tasks, err := s.store.ListTasks(ctx)
	if err != nil {
		return 0, err
	}
	for _, t := range tasks {
		if t.Status == core.TaskStatusRunning {
			t.Status = core.TaskStatusPaused
			if err := s.store.UpsertTask(ctx, t); err != nil {
				return count, err
			}
			count++
		}
	}

	actions, err := s.store.ListAllActions(ctx)
	if err != nil {
		return count, err
	}
	openWait, _ := s.store.ListWaitingItems(ctx, true)
	hasWaitFor := make(map[string]bool)
	for _, w := range openWait {
		if w.Kind == "reconcile_receipt" {
			hasWaitFor[w.TaskID] = true
		}
	}
	for _, a := range actions {
		if a.Operation == runtime.ExternalInferenceAction && (a.State == core.ActionSubmitted || a.State == core.ActionUnknown) {
			if a.State == core.ActionSubmitted {
				a.State = core.ActionUnknown
				if err := s.store.UpsertAction(ctx, a); err != nil {
					return count, err
				}
			}
			waiting, err := s.store.GetWaitingItem(ctx, "review:"+a.ID)
			if err != nil {
				return count, err
			}
			if waiting == nil {
				task, err := s.store.GetTask(ctx, a.TaskID)
				if err != nil {
					return count, err
				}
				if task != nil {
					if err := s.addExternalReview(ctx, *task, a); err != nil {
						return count, err
					}
					count++
				}
			}
			continue
		}
		if a.State == core.ActionUnknown && !hasWaitFor[a.TaskID] {
			_ = s.store.UpsertWaitingItem(ctx, core.WaitingItem{
				ID:        store.NewID("wait"),
				TaskID:    a.TaskID,
				Scope:     string(core.ScopePersonal),
				Kind:      "reconcile_receipt",
				Title:     "存在结果未知的外部操作，请先核实回执",
				Detail:    fmt.Sprintf("操作 %s（编号 %s）状态为 unknown，系统不会自动重放。", a.Operation, a.ID),
				CreatedAt: time.Now().UTC(),
			})
			count++
		}
	}
	return count, nil
}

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

// ReviseTask increments the task revision (e.g., when user says "别发" mid-flight),
// immediately invalidating any pending/reserved actions from older revisions.
func (s *Scheduler) ReviseTask(ctx context.Context, taskID, updatedGoal string, localOnly bool, forbidActions []string) (core.Task, int64, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil || t == nil {
		return core.Task{}, 0, fmt.Errorf("scheduler: task %s not found", taskID)
	}
	t.Revision++
	if strings.TrimSpace(updatedGoal) != "" {
		t.Goal = updatedGoal
	}
	if localOnly {
		t.LocalOnly = true
	}
	if err := s.store.UpsertTask(ctx, *t); err != nil {
		return core.Task{}, 0, err
	}
	if len(forbidActions) > 0 || localOnly {
		taskPol := core.Policy{
			ID:               fmt.Sprintf("policy-%s-rev%d", t.ID, t.Revision),
			Scope:            "task:" + t.ID,
			Version:          t.Revision,
			AllowUpload:      !localOnly,
			AllowPaidCall:    false,
			AllowDownload:    false,
			LocalOnly:        localOnly,
			BudgetCapCents:   t.BudgetCapCents,
			ForbiddenActions: forbidActions,
			UpdatedAt:        time.Now().UTC(),
		}
		_ = s.store.UpsertPolicy(ctx, taskPol)
		if err := policy.EnsureHistorySchema(ctx, s.store.DB()); err == nil {
			_, _ = policy.RecordPolicyVersion(ctx, s.store.DB(), taskPol, "user", "任务中途修订边界")
		}
	}
	invalidated, err := s.store.InvalidatePendingActions(ctx, t.ID, t.Revision)
	return *t, invalidated, err
}

// Control actions (pause / cancel) ALWAYS bypass heavy governor restrictions.
func (s *Scheduler) PauseTask(ctx context.Context, taskID string) (core.Task, error) {
	if s.gov != nil {
		_ = s.gov.TryAdmit("", 0, governor.WorkControl)
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil || t == nil {
		return core.Task{}, fmt.Errorf("scheduler: task %s not found", taskID)
	}
	t.Status = core.TaskStatusPaused
	err = s.store.UpsertTask(ctx, *t)
	return *t, err
}

func (s *Scheduler) CancelTask(ctx context.Context, taskID string) (core.Task, int64, error) {
	if s.gov != nil {
		_ = s.gov.TryAdmit("", 0, governor.WorkControl)
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil || t == nil {
		return core.Task{}, 0, fmt.Errorf("scheduler: task %s not found", taskID)
	}
	t.Revision++
	t.Status = core.TaskStatusCancelled
	if err := s.store.UpsertTask(ctx, *t); err != nil {
		return core.Task{}, 0, err
	}
	inv, err := s.store.InvalidatePendingActions(ctx, t.ID, t.Revision)
	return *t, inv, err
}

// RunTask executes one complete, isolated, evidence-verified attempt for taskID.
func (s *Scheduler) RunTask(ctx context.Context, taskID string, opts RunOptions) (RunResult, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil || t == nil {
		return RunResult{}, fmt.Errorf("scheduler: task %s not found", taskID)
	}
	if t.Status == core.TaskStatusCancelled {
		return RunResult{}, errors.New("scheduler: task is cancelled")
	}

	selections, err := taskLocalSources(*t)
	if err != nil {
		return RunResult{}, err
	}
	sourceBacked := HasLocalSources(*t)
	externalRequested := opts.PreferredEngineID == runtime.ConfiguredExternalID
	if externalRequested && (sourceBacked || t.Kind != core.TaskKindGeneral || t.LocalOnly ||
		!opts.AllowUpload || !opts.AllowPaidCall || t.BudgetCapCents <= 0 || opts.BudgetCapCents <= 0) {
		return RunResult{}, errors.New("外部模型仅适用于明确授权上传及付费的普通任务，并需要正数费用上限")
	}
	if sourceBacked {
		t.LocalOnly = true
		opts.PreferredEngineID = ""
	}

	now := time.Now().UTC()
	runID := store.NewID("run")

	// Resolve effective policy across personal -> scope -> task (stricter always wins).
	polList, _ := s.store.ListPolicies(ctx, string(core.ScopePersonal), t.Scope, "task:"+t.ID)
	effPol := policy.ResolveEffectivePolicy(append(polList, core.Policy{
		Scope:          "task:" + t.ID,
		AllowUpload:    opts.AllowUpload && !t.LocalOnly,
		AllowPaidCall:  opts.AllowPaidCall,
		AllowDownload:  false,
		LocalOnly:      t.LocalOnly,
		BudgetCapCents: minCap(t.BudgetCapCents, opts.BudgetCapCents),
	}))

	// Recall strictly scoped FluxMem graph.
	recalled, err := s.mem.Recall(ctx, memory.RecallQuery{
		Scope:           t.Scope,
		Query:           t.Title + " " + t.Goal,
		IncludePersonal: true,
		Limit:           20,
		Now:             now,
	})
	if err != nil {
		return RunResult{}, err
	}
	// Always enforce confirmed semantic rules bound directly to this exact task scope
	// (e.g., "先写风险" applies even when the prompt only says "整理周报").
	scopedRules, err := s.mem.Recall(ctx, memory.RecallQuery{
		Scope:           t.Scope,
		Query:           "",
		IncludePersonal: false,
		Limit:           50,
		Now:             now,
	})
	if err == nil {
		seen := make(map[string]bool, len(recalled.AllNodes))
		for _, n := range recalled.AllNodes {
			seen[n.ID] = true
		}
		for _, n := range scopedRules.Semantic {
			if !seen[n.ID] {
				recalled.AllNodes = append(recalled.AllNodes, n)
				recalled.Semantic = append(recalled.Semantic, n)
				seen[n.ID] = true
			}
		}
	}

	// Stage-1/2/3 progressive skill selection.
	sel, err := s.skills.Select(ctx, skills.SelectRequest{
		Scope:             t.Scope,
		TaskKind:          string(t.Kind),
		Query:             t.Title + " " + t.Goal,
		AvailableGrants:   []string{"read_local", "draft_local"},
		UseAdaptiveRanker: opts.UseAdaptiveRanker,
		AllowNoSkill:      true,
	})
	if err != nil {
		return RunResult{}, err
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
		BillingEntity:     opts.BillingEntity,
		Deterministic:     sourceBacked || t.Kind == core.TaskKindExpenseAudit || t.Kind == core.TaskKindWeeklyReport,
	}
	if t.Kind == core.TaskKindGeneral && !sourceBacked {
		prompt := t.Goal
		if strings.TrimSpace(prompt) == "" {
			prompt = t.Title
		}
		capReq.Inputs = map[string]any{"prompt": prompt}
		if externalRequested {
			capReq.Inputs["external_settings_revision"] = opts.ExpectedModelSettingsRevision
		}
	}
	plan, adapter := s.router.Plan(ctx, capReq)
	if adapter == nil {
		t.Status = core.TaskStatusWaitingUser
		if externalRequested {
			t.ActiveRunID = ""
			_ = s.store.SetRunStatusAtRevision(ctx, *t)
		} else {
			_ = s.store.UpsertTask(ctx, *t)
		}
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
		authorGrant.AllowedActions = append(authorGrant.AllowedActions, runtime.ExternalInferenceAction)
	}
	if err := s.store.UpsertGrant(ctx, authorGrant); err != nil {
		return RunResult{}, err
	}

	var modelReceipt core.ExecutionReceipt
	var snapshots []localsource.Snapshot
	if sourceBacked {
		var since time.Time
		if t.Kind == core.TaskKindWeeklyReport {
			since = now.AddDate(0, 0, -7)
		}
		snapshots, err = localsource.Collect(ctx, selections, since)
		if err != nil {
			return RunResult{}, err
		}
	} else if externalRequested {
		if plan.EngineID != runtime.ConfiguredExternalID || plan.CostUpperCents <= 0 {
			return RunResult{}, errors.New("外部模型当前不可用")
		}
		modelReceipt, err = s.executeExternalModel(ctx, *t, capReq, plan, adapter, authorGrant)
		if err != nil {
			return RunResult{}, err
		}
	} else if runtime.IsConfiguredModel(plan.EngineID) {
		modelReceipt, err = adapter.Execute(ctx, capReq, authorGrant)
		if err != nil {
			return RunResult{}, err
		}
		if modelReceipt.ErrorMessage != "" {
			return RunResult{}, errors.New(modelReceipt.ErrorMessage)
		}
	} else {
		_, _ = adapter.Execute(ctx, capReq, authorGrant)
	}
	localRefs, localRaw, localBytes := localEvidence(snapshots)
	localSection := renderLocalSources(snapshots, effPol.ForbiddenTerms, t.Kind == core.TaskKindWeeklyReport)

	draftContent := ""
	artifactTitle := t.Title + " · 草稿"
	artifactKind := "markdown_draft"
	var sources []string
	var expectedTotal int64
	hasExpectedTotal := false
	hasTemplate := opts.HasTemplate
	var waitingItem *core.WaitingItem

	switch t.Kind {
	case core.TaskKindWeeklyReport:
		riskFirst := hasRiskFirstPreference(recalled.AllNodes)
		commits, srcs := DeduplicateCommits(opts.RawCommits)
		sources = srcs
		for _, n := range recalled.Semantic {
			if n.Source != "" {
				sources = append(sources, n.Source)
			}
		}
		draftContent = buildWeeklyReportDraft(
			*t, commits, opts.ReleaseReceipts, riskFirst, hasTemplate, opts.TimeRangeLabel,
			effPol.ForbiddenTerms, opts.ForceUnsupportedPhrase, localSection,
		)
	case core.TaskKindExpenseAudit:
		items := opts.ExpenseItems
		if len(items) == 0 {
			items = []ExpenseItem{
				{Category: "差旅", Label: "高铁往返", Cents: 68500, HasProof: true},
				{Category: "住宿", Label: "酒店两晚", Cents: 124000, HasProof: true},
				{Category: "餐饮", Label: "团队工作餐", Cents: 32850, HasProof: false},
			}
		}
		audit := computeExpenseAudit(items)
		draftContent = audit.FormattedTable
		expectedTotal = audit.TotalCents
		hasExpectedTotal = true
		artifactTitle = t.Title + " · 核算表"
		artifactKind = "expense_audit"
		sources = []string{"local-expense-table"}
	case core.TaskKindShortVideo:
		billing := opts.BillingEntity
		if billing == "" {
			billing = "personal"
		}
		secDec, _ := s.sect.EvaluateRoute(ctx, sect.RouteRequest{
			BillingEntity:    billing,
			AllowUpload:      effPol.AllowUpload && !sourceBacked,
			BudgetCapCents:   effPol.BudgetCapCents,
			RequireZeroSpend: effPol.BudgetCapCents == 0,
		}, now)
		plan.Decision = secDec
		draftContent = buildShortVideoStoryboard(*t, secDec)
		artifactTitle = t.Title + " · 分镜与权益核对"
		artifactKind = "storyboard"
		sources = []string{"local-product-brief", "sect-entitlement-ledger"}
		if secDec.Mode != "authorized_cloud" {
			w := core.WaitingItem{
				ID:        store.NewID("wait"),
				TaskID:    t.ID,
				Scope:     t.Scope,
				Kind:      "reauthorize_service",
				Title:     "短片生成等待确认入口与费用",
				Detail:    secDec.WhyChosen,
				CreatedAt: now,
			}
			_ = s.store.UpsertWaitingItem(ctx, w)
			waitingItem = &w
		}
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
	sources = append(sources, localRefs...)

	sum := sha256.Sum256([]byte(draftContent))
	existingArts, _ := s.store.ListArtifactsByTask(ctx, t.ID)
	art := core.Artifact{
		ID:            store.NewID("art"),
		TaskID:        t.ID,
		RunID:         runID,
		Version:       len(existingArts) + 1,
		Scope:         t.Scope,
		Kind:          artifactKind,
		Title:         artifactTitle,
		Content:       draftContent,
		ContentSHA256: hex.EncodeToString(sum[:]),
		Sources:       sources,
		CreatedAt:     now,
	}
	if err := s.store.UpsertArtifact(ctx, art); err != nil {
		return RunResult{}, err
	}

	// Independent blind review with restricted read-only grant (author claims NEVER passed in).
	reviewGrant := policy.BuildReviewerGrant(*t, runID, []string{art.ID}, now)
	_ = s.store.UpsertGrant(ctx, reviewGrant)

	ev, _, err := RunBlindVerification(BlindReviewInput{
		Task:             *t,
		Grant:            reviewGrant,
		Artifact:         art,
		RawCommits:       opts.RawCommits,
		LocalSourceInput: localRaw,
		ReleaseReceipts:  opts.ReleaseReceipts,
		ForbiddenTerms:   effPol.ForbiddenTerms,
		ExpectedTotalCts: expectedTotal,
		HasExpectedTotal: hasExpectedTotal,
		TimeRangeLabel:   opts.TimeRangeLabel,
		MissingTemplate:  t.Kind == core.TaskKindWeeklyReport && !hasTemplate,
	})
	if err != nil {
		return RunResult{}, err
	}
	if err := s.store.InsertEvidence(ctx, ev); err != nil {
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
			_ = s.store.UpsertWaitingItem(ctx, w)
			waitingItem = &w
		}
	}

	prevRuns, _ := s.store.ListRunsByTask(ctx, t.ID)
	cost := plan.CostUpperCents
	if runtime.IsConfiguredModel(plan.EngineID) && !sourceBacked {
		cost = modelReceipt.CostCents
	}
	run := core.Run{
		ID:           runID,
		TaskID:       t.ID,
		TaskRevision: t.Revision,
		EngineID:     plan.EngineID,
		ExecutorID:   adapter.ID(),
		Epoch:        int64(len(prevRuns) + 1),
		Status:       finalStatus,
		HandoffNote:  opts.HandoffNote,
		CostCents:    cost,
		ContextStats: ctxStats,
		StartedAt:    now,
		FinishedAt:   &fin,
	}
	if err := s.store.UpsertRun(ctx, run); err != nil {
		return RunResult{}, err
	}

	t.Status = finalStatus
	t.ActiveRunID = runID
	if externalRequested {
		err = s.store.SetRunStatusAtRevision(ctx, *t)
	} else {
		err = s.store.UpsertTask(ctx, *t)
	}
	if err != nil {
		return RunResult{}, err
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

// SubmitExternalAction enforces authorization, task revision validity, idempotency,
// and unknown-state handling (never auto-replaying timed-out external side effects).
func (s *Scheduler) SubmitExternalAction(
	ctx context.Context,
	taskID, runID, actionID, operation, paramDigest, accountRef string,
	grant core.ContextGrant,
	isUpload, isPaid, isDownload bool,
	costCents int64,
	execFn func(ctx context.Context, idempotencyKey string) (receipt string, timedOut bool, err error),
) (core.Action, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil || t == nil {
		return core.Action{}, fmt.Errorf("scheduler: task %s not found", taskID)
	}

	// If this exact actionID already exists, reuse receipt or refuse blind replay.
	existing, err := s.store.GetAction(ctx, actionID)
	if err != nil {
		return core.Action{}, err
	}
	if existing != nil {
		if existing.State == core.ActionCompleted || existing.State == core.ActionUnknown {
			return *existing, nil
		}
	}

	pols, _ := s.store.ListPolicies(ctx, string(core.ScopePersonal), t.Scope, "task:"+t.ID)
	eff := policy.ResolveEffectivePolicy(pols)
	if err := policy.AuthorizeAction(eff, grant, t.Revision, operation, isUpload, isPaid, isDownload, costCents, time.Now().UTC()); err != nil {
		return core.Action{}, err
	}

	act := core.Action{
		ID:           actionID,
		TaskID:       t.ID,
		RunID:        runID,
		TaskRevision: t.Revision,
		Operation:    operation,
		ParamDigest:  paramDigest,
		AccountRef:   accountRef,
		State:        core.ActionSubmitted,
		Replayable:   false,
		CostCents:    costCents,
	}
	if err := s.store.UpsertAction(ctx, act); err != nil {
		return core.Action{}, err
	}

	receipt, timedOut, callErr := execFn(ctx, actionID)
	if timedOut {
		act.State = core.ActionUnknown
		act.Replayable = false
		_ = s.store.UpsertAction(ctx, act)
		_ = s.store.UpsertWaitingItem(ctx, core.WaitingItem{
			ID:        store.NewID("wait"),
			TaskID:    t.ID,
			Scope:     t.Scope,
			Kind:      "reconcile_receipt",
			Title:     "外部请求超时，结果未知（已阻止重复提交）",
			Detail:    fmt.Sprintf("操作 %s（%s）超时，请先对账回执再决定下一步。", operation, actionID),
			CreatedAt: time.Now().UTC(),
		})
		return act, errors.New("scheduler: action timed out; state recorded as unknown")
	}
	if callErr != nil {
		act.State = core.ActionCancelled
		act.Replayable = false
		_ = s.store.UpsertAction(ctx, act)
		return act, callErr
	}

	act.State = core.ActionCompleted
	act.ExternalReceipt = receipt
	act.Replayable = false
	_ = s.store.UpsertAction(ctx, act)
	return act, nil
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
	return &TaskDetail{
		Task:      *t,
		Runs:      runs,
		Artifacts: arts,
		Evidences: evs,
		Actions:   acts,
		Grants:    grants,
		Waiting:   taskWait,
	}, nil
}

func hasRiskFirstPreference(nodes []core.MemoryNode) bool {
	for _, n := range nodes {
		if n.Confirmed && (strings.Contains(n.Text, "先写风险") || strings.Contains(n.Text, "先列风险") || strings.Contains(n.Text, "风险前置")) {
			return true
		}
	}
	return false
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
