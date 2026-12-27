package demo

import (
	"context"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/sect"
	"github.com/Cnkore007/Linyan/internal/store"
)

// Seed idempotently populates synthetic demo data showcasing all Linyan Phase 1
// workflows (weekly report with isolation & blind review, expense audit, short video sect routing).
// Contains strictly fictional data — zero real user credentials or records.
func Seed(
	ctx context.Context,
	st *store.Store,
	mem *memory.Service,
	sec *sect.Ledger,
	sched *scheduler.Scheduler,
) error {
	now := time.Now().UTC()

	// Persona
	if err := st.UpsertPersona(ctx, core.Persona{
		ID:            "persona-default",
		Version:       1,
		Name:          "小禾",
		Style:         "简洁、克制，有证据才下结论，保留未确认项。",
		Tone:          "直接",
		Proactivity:   "适中",
		InterruptRule: "仅在需要本人授权、确认偏好或对账时打断。",
		ObjectionRule: "证据不足或超出权限时主动指出问题。",
		UpdatedAt:     now,
	}); err != nil {
		return err
	}

	// Projects (strictly isolated scopes)
	_ = st.UpsertProject(ctx, core.Project{
		ID:               "proj-qinghe",
		Version:          1,
		Title:            "青禾 · 客户周报",
		Scope:            "project:qinghe",
		ResourceAlias:    "weekly-reports",
		ResolveOnRestore: true,
		CreatedAt:        now,
	})
	_ = st.UpsertProject(ctx, core.Project{
		ID:               "proj-beta",
		Version:          1,
		Title:            "星岚 · 客户隔离示例",
		Scope:            "project:xinglan",
		ResourceAlias:    "xinglan-docs",
		ResolveOnRestore: true,
		CreatedAt:        now,
	})

	// Policies (also seed immutable policy_history baseline idempotently)
	_ = policy.EnsureHistorySchema(ctx, st.DB())
	seedPols := []core.Policy{
		{
			ID:               "policy-personal",
			Scope:            string(core.ScopePersonal),
			Version:          1,
			AllowUpload:      false,
			AllowPaidCall:    false,
			AllowDownload:    false,
			LocalOnly:        true,
			BudgetCapCents:   0,
			ForbiddenActions: []string{"send_email", "publish", "pay"},
			ForbiddenTerms:   []string{},
			UpdatedAt:        now,
		},
		{
			ID:               "policy-qinghe",
			Scope:            "project:qinghe",
			Version:          1,
			AllowUpload:      false,
			AllowPaidCall:    false,
			AllowDownload:    false,
			LocalOnly:        true,
			BudgetCapCents:   0,
			ForbiddenActions: []string{"send_email", "publish"},
			ForbiddenTerms:   []string{"INTERNAL_CODENAME_01"},
			UpdatedAt:        now,
		},
	}
	for _, pol := range seedPols {
		_ = st.UpsertPolicy(ctx, pol)
		if existing, err := policy.ListPolicyHistory(ctx, st.DB(), pol.Scope); err == nil && len(existing) == 0 {
			_, _ = policy.RecordPolicyVersion(ctx, st.DB(), pol, "demo-seed", "初始化演示策略基线")
		}
	}

	// FluxMem nodes & edges for 青禾 (semantic -> GroundEdge -> episodic -> DistillEdge -> procedural)
	_, _ = mem.AddNode(ctx, core.MemoryNode{
		ID:         "mem-qinghe-fact-1",
		Version:    1,
		Kind:       core.MemorySemantic,
		Scope:      "project:qinghe",
		Title:      "青禾周报口径",
		Text:       "此客户的周报先写风险，再列变更。只有发布回执才能证明已上线，禁止出现内部代号。",
		Source:     "evidence/user-note.md",
		Confirmed:  true,
		Confidence: 1.0,
		CreatedAt:  now,
	})
	_, _ = mem.AddNode(ctx, core.MemoryNode{
		ID:         "mem-qinghe-ep-1",
		Version:    1,
		Kind:       core.MemoryEpisodic,
		Scope:      "project:qinghe",
		Title:      "上次周报修正",
		Text:       "上次导出功能只有合并记录，用户将「已上线」修改为「已合并，待确认上线」，并将风险移到最前。",
		Source:     "evidence/user-note.md",
		Confirmed:  true,
		Result:     "accepted",
		Confidence: 1.0,
		CreatedAt:  now,
	})
	_, _ = mem.AddNode(ctx, core.MemoryNode{
		ID:         "mem-qinghe-proc-1",
		Version:    1,
		Kind:       core.MemoryProcedural,
		Scope:      "project:qinghe",
		Title:      "发布证据检查步骤",
		Text:       "交付周报前逐条核对合并记录与发布回执；无回执时保留待确认状态，并屏蔽内部代号。",
		Source:     "skill:weekly-report",
		Confirmed:  true,
		Confidence: 1.0,
		CreatedAt:  now,
	})
	_, _ = mem.AddEdge(ctx, core.MemoryEdge{ID: "edge-qh-1", FromID: "mem-qinghe-fact-1", ToID: "mem-qinghe-ep-1", Type: core.EdgeGround, CreatedAt: now})
	_, _ = mem.AddEdge(ctx, core.MemoryEdge{ID: "edge-qh-2", FromID: "mem-qinghe-ep-1", ToID: "mem-qinghe-proc-1", Type: core.EdgeDistill, CreatedAt: now})

	// Isolated memory for another client
	_, _ = mem.AddNode(ctx, core.MemoryNode{
		ID:         "mem-xinglan-fact-1",
		Version:    1,
		Kind:       core.MemorySemantic,
		Scope:      "project:xinglan",
		Title:      "星岚周报口径（隔离示例）",
		Text:       "星岚项目先展示里程碑进度，再列风险；与青禾项目严格隔离。",
		Source:     "evidence/xinglan-note.md",
		Confirmed:  true,
		Confidence: 1.0,
		CreatedAt:  now,
	})

	// Sect entitlements (honest unknown balances + web-only Flow + pending developer credit)
	exp := now.Add(90 * 24 * time.Hour)
	_ = sec.UpsertEntitlement(ctx, sect.Entitlement{
		ID:                "ent-flow-web",
		Provider:          "Google",
		Product:           "Flow 网页创作",
		PlanName:          "Google AI Pro",
		EntryType:         sect.EntryWebOnly,
		VerificationState: sect.VerifyUserConfirmed,
		BillingEntity:     "personal",
		PaymentModel:      "included",
		QuotaPoolID:       "pool-flow-web",
		RemainingUnits:    nil,
		UnitName:          "points",
		ExpiresAt:         &exp,
		EvidenceAt:        now,
		Notes:             "仅确认有网页入口；规则为每日基础额度 + 周期额度，实时余额需在网页核对。",
	})
	_ = sec.UpsertEntitlement(ctx, sect.Entitlement{
		ID:                "ent-dev-credit",
		Provider:          "Google",
		Product:           "Developer Cloud 抵扣",
		PlanName:          "Pro 月度抵扣（待核实）",
		EntryType:         sect.EntryAPI,
		VerificationState: sect.VerifyPlanInferred,
		BillingEntity:     "personal",
		PaymentModel:      "prepaid",
		PrepaidActive:     false,
		QuotaPoolID:       "pool-dev-credit",
		RemainingUnits:    nil,
		UnitName:          "cents",
		ExpiresAt:         &exp,
		EvidenceAt:        now,
		Notes:             "需先领取并绑定到符合条件的结算账号；未核实时不得声称零现金支出。",
	})

	// Seed representative tasks if store currently has none.
	existing, _ := st.ListTasks(ctx)
	if len(existing) == 0 {
		t1, _ := sched.CreateTask(ctx, core.Task{
			ID:             "task-demo-weekly",
			ProjectID:      "proj-qinghe",
			Scope:          "project:qinghe",
			Title:          "青禾客户周报 · 第 52 周",
			Goal:           "把本周改动整理成客户周报，跟上周一样，不要出现内部代号，先别发。",
			Kind:           core.TaskKindWeeklyReport,
			LocalOnly:      true,
			BudgetCapCents: 0,
		})
		_, _ = sched.RunTask(ctx, t1.ID, scheduler.RunOptions{
			RawCommits: []string{
				"导出 CSV 支持中文引号与换行（已合并） INTERNAL_CODENAME_01",
				"导出 CSV 支持中文引号与换行（已合并）",
				"修复筛选栏移动端溢出问题（已合并）",
			},
			HasTemplate:    true,
			TimeRangeLabel: "2026-12-21 至 2026-12-27",
		})

		t2, _ := sched.CreateTask(ctx, core.Task{
			ID:             "task-demo-video",
			ProjectID:      "proj-qinghe",
			Scope:          "project:qinghe",
			Title:          "15 秒产品演示短片准备",
			Goal:           "在已有订阅内准备一条 15 秒短片，不额外花钱，也不要发布。",
			Kind:           core.TaskKindShortVideo,
			LocalOnly:      true,
			BudgetCapCents: 0,
		})
		_, _ = sched.RunTask(ctx, t2.ID, scheduler.RunOptions{
			BillingEntity:  "personal",
			AllowUpload:    false,
			BudgetCapCents: 0,
		})

		t3, _ := sched.CreateTask(ctx, core.Task{
			ID:             "task-demo-expense",
			ProjectID:      "proj-qinghe",
			Scope:          "project:qinghe",
			Title:          "本月差旅报销核对",
			Goal:           "在本地按分精确核算报销总额并标记异常。",
			Kind:           core.TaskKindExpenseAudit,
			LocalOnly:      true,
			BudgetCapCents: 0,
		})
		_, _ = sched.RunTask(ctx, t3.ID, scheduler.RunOptions{
			ExpenseItems: []scheduler.ExpenseItem{
				{Category: "交通", Label: "高铁往返", Cents: 68500, HasProof: true},
				{Category: "住宿", Label: "客户拜访酒店", Cents: 124000, HasProof: true},
				{Category: "交通", Label: "高铁往返", Cents: 68500, HasProof: true},
				{Category: "餐饮", Label: "项目沟通餐费", Cents: 26850, HasProof: false},
			},
		})
	}

	// Ensure one unknown-receipt item example is in the ledger for reconciliation awareness.
	if act, _ := st.GetAction(ctx, "act-demo-sync-unknown"); act == nil {
		_ = st.UpsertAction(ctx, core.Action{
			ID:           "act-demo-sync-unknown",
			TaskID:       "task-demo-weekly",
			RunID:        "demo-run",
			TaskRevision: 1,
			Operation:    "sync_draft",
			ParamDigest:  "demo-sha256",
			AccountRef:   "demo-board",
			State:        core.ActionUnknown,
			Replayable:   false,
			CreatedAt:    now,
			UpdatedAt:    now,
		})
		_ = st.UpsertWaitingItem(ctx, core.WaitingItem{
			ID:        "wait-demo-reconcile",
			TaskID:    "task-demo-weekly",
			Scope:     "project:qinghe",
			Kind:      "reconcile_receipt",
			Title:     "历史同步请求状态未知（已阻止自动重放）",
			Detail:    "操作 sync_draft（act-demo-sync-unknown）上次超时，请确认外部看板是否已收到后再决定下一步。",
			CreatedAt: now,
		})
	}

	return nil
}
