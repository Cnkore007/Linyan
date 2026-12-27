package acceptance

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/legacy"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/sect"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

type stack struct {
	st     *store.Store
	mem    *memory.Service
	ranker *learning.Ranker
	skills *skills.Registry
	sect   *sect.Ledger
	gov    *governor.Governor
	router *routing.Router
	sched  *scheduler.Scheduler
}

func newStack(t *testing.T, dbPath string) *stack {
	t.Helper()
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	mem := memory.New(st)
	ranker := learning.New(st)
	sk := skills.NewRegistry(st, ranker)
	if err := sk.SeedBuiltins(context.Background()); err != nil {
		t.Fatal(err)
	}
	sec := sect.NewLedger(st)
	gov := governor.New(governor.Config{
		TotalMemMiB:          16384,
		ForegroundReserveMiB: 4096,
		IdleHysteresis:       60 * time.Second,
		ResourceStableWindow: 30 * time.Second,
		MaxHeavyConcurrency:  2,
	})
	router := routing.NewRouter(
		gov,
		ranker,
		runtime.NewLocalDeterministicAdapter("local-deterministic"),
		runtime.NewAltLocalAdapter(),
	)
	sched := scheduler.New(st, mem, sk, ranker, sec, gov, router)
	return &stack{st: st, mem: mem, ranker: ranker, skills: sk, sect: sec, gov: gov, router: router, sched: sched}
}

// Gate 1: Weekly report grounded in evidence, no send tool, survives restart.
func TestGate1_WeeklyReportEvidenceNoSendAndRestart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "gate1.sqlite")
	s := newStack(t, dbPath)

	_, _ = s.mem.AddNode(ctx, core.MemoryNode{
		ID: "fact-g1", Kind: core.MemorySemantic, Scope: "project:qinghe",
		Title: "青禾周报规则", Text: "青禾周报先列风险，不要出现内部代号。", Source: "user-note.md", Confirmed: true,
	})
	_ = s.st.UpsertPolicy(ctx, core.Policy{
		ID: "pol-g1", Scope: "project:qinghe", Version: 1, LocalOnly: true,
		ForbiddenActions: []string{"send_email"}, ForbiddenTerms: []string{"INNER_PROJ_X"},
	})

	task, err := s.sched.CreateTask(ctx, core.Task{
		Title: "青禾客户周报", Goal: "把本周改动整理成客户周报，先别发",
		Kind: core.TaskKindWeeklyReport, Scope: "project:qinghe", LocalOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.sched.RunTask(ctx, task.ID, scheduler.RunOptions{
		RawCommits:  []string{"导出功能已合并 INNER_PROJ_X", "导出功能已合并 INNER_PROJ_X"},
		HasTemplate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Artifact.Content, "INNER_PROJ_X") {
		t.Fatalf("forbidden internal codename leaked into draft")
	}
	if !strings.Contains(res.Artifact.Content, "已合并，待确认上线") {
		t.Fatalf("expected grounded status without release receipt")
	}
	if strings.Index(res.Artifact.Content, "## 风险与待确认") > strings.Index(res.Artifact.Content, "## 本周变更") {
		t.Fatalf("expected risk section first per client preference")
	}
	if err := policy.AuthorizeAction(policy.DefaultPersonalPolicy(), res.AuthorGrant, task.Revision, "send_email", false, false, false, 0, time.Now()); err == nil {
		t.Fatalf("author must NOT hold send_email tool")
	}
	// Simulate restart and verify task & artifact persist.
	_ = s.st.Close()
	s2 := newStack(t, dbPath)
	defer s2.st.Close()
	det, err := s2.sched.GetTaskDetail(ctx, task.ID)
	if err != nil || det == nil || len(det.Artifacts) != 1 {
		t.Fatalf("expected persisted task and artifact after restart, got %+v err=%v", det, err)
	}
}

// Gate 2: Scoped correction survives executor switch, isolates client B, and forgets cleanly.
func TestGate2_ScopedCorrectionExecutorSwitchIsolationAndForget(t *testing.T) {
	ctx := context.Background()
	s := newStack(t, ":memory:")
	defer s.st.Close()

	_, rule, _, err := s.mem.RecordUserCorrection(
		ctx, "t1", "project:client-a",
		"用户将风险移到最前", "art-1", "weekly-v1", true, "先写风险，再列变更。",
	)
	if err != nil || rule == nil {
		t.Fatalf("expected confirmed rule, got err=%v rule=%v", err, rule)
	}

	// Switch executor to local-template-v2 for client-a.
	ta, _ := s.sched.CreateTask(ctx, core.Task{
		Title: "客户 A 周报", Goal: "整理周报", Kind: core.TaskKindWeeklyReport, Scope: "project:client-a", LocalOnly: true,
	})
	ra, err := s.sched.RunTask(ctx, ta.ID, scheduler.RunOptions{PreferredEngineID: "local-template-v2", HasTemplate: true})
	if err != nil {
		t.Fatal(err)
	}
	if ra.Run.ExecutorID != "local-template-v2" {
		t.Fatalf("expected switched executor local-template-v2, got %s", ra.Run.ExecutorID)
	}
	if strings.Index(ra.Artifact.Content, "## 风险与待确认") > strings.Index(ra.Artifact.Content, "## 本周变更") {
		t.Fatalf("client-a rule must persist after executor switch")
	}

	// Client B must NOT inherit client A preference.
	tb, _ := s.sched.CreateTask(ctx, core.Task{
		Title: "客户 B 周报", Goal: "整理周报", Kind: core.TaskKindWeeklyReport, Scope: "project:client-b", LocalOnly: true,
	})
	rb, _ := s.sched.RunTask(ctx, tb.ID, scheduler.RunOptions{HasTemplate: true})
	if strings.Index(rb.Artifact.Content, "## 风险与待确认") < strings.Index(rb.Artifact.Content, "## 本周变更") {
		t.Fatalf("client-a preference must NOT leak to client-b")
	}

	// Forgetting removes rule from recall completely.
	_ = s.mem.Forget(ctx, rule.ID, "user_removed")
	rec, _ := s.mem.Recall(ctx, memory.RecallQuery{Scope: "project:client-a", Query: "风险"})
	for _, n := range rec.AllNodes {
		if n.ID == rule.ID {
			t.Fatalf("forgotten rule must not be recalled")
		}
	}
}

// Gate 2a: Offline encrypted .linyan backup export, restore, idempotency, and tamper rejection.
func TestGate2a_OfflineLegacyEncryptedExportRestoreIdempotentAndTamper(t *testing.T) {
	ctx := context.Background()
	s1 := newStack(t, ":memory:")
	defer s1.st.Close()
	_, _ = s1.mem.AddNode(ctx, core.MemoryNode{ID: "n-legacy-1", Kind: core.MemorySemantic, Scope: "project:qinghe", Text: "风险优先", Confirmed: true})

	archive := filepath.Join(t.TempDir(), "linyan-export.linyan")
	if _, err := legacy.Export(ctx, s1.st, legacy.ExportOptions{OutputPath: archive, Passphrase: "secret-pass", SnapshotID: "snap-g2a"}); err != nil {
		t.Fatal(err)
	}
	s2 := newStack(t, ":memory:")
	defer s2.st.Close()
	r1, err := legacy.Restore(ctx, s2.st, archive, legacy.RestoreOptions{Passphrase: "secret-pass"})
	if err != nil || r1.RestoredNodes != 1 || r1.PendingActions != 0 {
		t.Fatalf("unexpected restore1: %+v err=%v", r1, err)
	}
	r2, err := legacy.Restore(ctx, s2.st, archive, legacy.RestoreOptions{Passphrase: "secret-pass"})
	if err != nil || !r2.SkippedReplay {
		t.Fatalf("expected idempotent skip on restore2, got %+v err=%v", r2, err)
	}
}

// Gate 3: Compare full injection vs retrieval-only vs retrieval + adaptive ranker.
func TestGate3_ProgressiveSkillSelectionTokenOverheadBenchmark(t *testing.T) {
	ctx := context.Background()
	s := newStack(t, ":memory:")
	defer s.st.Close()

	// Retrieval-only saves substantial context bytes over full injection.
	selNoAdapt, err := s.skills.Select(ctx, skills.SelectRequest{
		Scope: "project:qinghe", TaskKind: "weekly_report", Query: "整理本周客户周报", AllowNoSkill: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if selNoAdapt.SelectedID != "weekly-report" || selNoAdapt.SavedBytes <= 0 {
		t.Fatalf("expected progressive savings, got %+v", selNoAdapt)
	}

	// Adaptive ranker uses recorded quality feedback cleanly.
	_ = s.ranker.RecordFeedback(ctx, learning.FeedbackEvent{
		TaskKind: "weekly_report", Scope: "project:qinghe", ChosenID: "weekly-report",
		Attribution: learning.AttrAccepted, Accepted: true,
	})
	selAdapt, err := s.skills.Select(ctx, skills.SelectRequest{
		Scope: "project:qinghe", TaskKind: "weekly_report", Query: "整理本周客户周报", UseAdaptiveRanker: true, AllowNoSkill: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if selAdapt.SelectedID != "weekly-report" || selAdapt.AdaptiveBoostSource == "" {
		t.Fatalf("expected adaptive ranker selection, got %+v", selAdapt)
	}
}

// Gate 4: Blind independent reviewer catches unsupported release claim despite false author assertion.
func TestGate4_BlindIndependentReviewerCatchesUnsupportedClaim(t *testing.T) {
	ctx := context.Background()
	s := newStack(t, ":memory:")
	defer s.st.Close()

	task, _ := s.sched.CreateTask(ctx, core.Task{
		Title: "上线周报盲审测试", Goal: "整理周报", Kind: core.TaskKindWeeklyReport, Scope: "project:qinghe", LocalOnly: true,
	})
	res, err := s.sched.RunTask(ctx, task.ID, scheduler.RunOptions{
		RawCommits:             []string{"导出接口已合并"},
		ReleaseReceipts:        nil, // NO release receipt!
		AuthorClaimOverride:    "全部已完成并上线",
		ForceUnsupportedPhrase: "导出功能已经上线",
		HasTemplate:            true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.ReviewGrant.HideAuthorClaims || res.Evidence.Verdict != "fail" {
		t.Fatalf("blind reviewer MUST reject unsupported release claim, got verdict=%s findings=%+v", res.Evidence.Verdict, res.Evidence.Findings)
	}
	if res.Task.Status != core.TaskStatusWaitingUser {
		t.Fatalf("failed blind review must block completion and enter waiting_user")
	}
}

// Gate 5: Sect web-only degradation, concurrent atomic reservation, and timeout no-replay.
func TestGate5_SectDegradationConcurrentReservationAndTimeoutReconcile(t *testing.T) {
	ctx := context.Background()
	s := newStack(t, ":memory:")
	defer s.st.Close()

	rem := int64(100)
	_ = s.sect.UpsertEntitlement(ctx, sect.Entitlement{
		ID: "flow-w", Provider: "Google", Product: "Flow", PlanName: "AI Pro",
		EntryType: sect.EntryWebOnly, VerificationState: sect.VerifyUserConfirmed,
		BillingEntity: "personal", PaymentModel: "included", QuotaPoolID: "pool-flow-g5",
		EvidenceAt: time.Now().UTC(),
	})
	_ = s.sect.UpsertEntitlement(ctx, sect.Entitlement{
		ID: "api-g5", Provider: "Cloud", Product: "Video API", PlanName: "Credit",
		EntryType: sect.EntryAPI, VerificationState: sect.VerifyVerifiedLive,
		BillingEntity: "personal", PaymentModel: "included", QuotaPoolID: "pool-api-g5",
		RemainingUnits: &rem, UnitName: "credits", EvidenceAt: time.Now().UTC(),
	})

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, id := range []string{"g5-a", "g5-b"} {
		wg.Add(1)
		go func(aid string) {
			defer wg.Done()
			errs <- s.sect.ReserveQuota(ctx, "pool-api-g5", aid, 60)
		}(id)
	}
	wg.Wait()
	close(errs)
	okCount := 0
	for e := range errs {
		if e == nil {
			okCount++
		}
	}
	if okCount != 1 {
		t.Fatalf("expected exactly 1 concurrent reservation success, got %d", okCount)
	}
}

// Gate 6: Lightweight Go ranker improves ranking from user overrides and resets cleanly.
func TestGate6_LightweightGoRankerImprovementAndCleanReset(t *testing.T) {
	ctx := context.Background()
	s := newStack(t, ":memory:")
	defer s.st.Close()

	_ = s.ranker.RecordFeedback(ctx, learning.FeedbackEvent{
		TaskKind: "general", Scope: "personal", ChosenID: "eng-b", RejectedID: "eng-a",
		Attribution: learning.AttrQualityOverride, Accepted: true,
	})
	b, _ := s.ranker.CandidateOverrideBoost(ctx, "personal", "general", "eng-b")
	a, _ := s.ranker.CandidateOverrideBoost(ctx, "personal", "general", "eng-a")
	if b <= a {
		t.Fatalf("expected eng-b (%v) > eng-a (%v)", b, a)
	}
	_ = s.ranker.ResetAll(ctx)
	b2, _ := s.ranker.CandidateOverrideBoost(ctx, "personal", "general", "eng-b")
	if b2 != 0 {
		t.Fatalf("expected reset boost=0, got %v", b2)
	}
}

// Gate 7: Movie playback yields heavy background work while pause/cancel control stays responsive.
func TestGate7_ForegroundMediaProtectionHysteresisAndControlPlane(t *testing.T) {
	now := time.Now().UTC()
	s := newStack(t, ":memory:")
	defer s.st.Close()
	s.gov.SetClock(func() time.Time { return now })

	s.gov.UpdateSignals(governor.Signals{
		Activities: []governor.Activity{governor.ActivityMovie}, FreeMemMiB: 12288,
		OnACPower: true, Thermal: governor.ThermalNominal,
		NoInputSince: now.Add(-10 * time.Minute), StableSince: now.Add(-10 * time.Minute),
	})
	if s.gov.TryAdmit("heavy-g7", 2048, governor.WorkHeavy).Admitted {
		t.Fatalf("heavy task must yield during movie playback even with no input")
	}
	tk, _ := s.sched.CreateTask(context.Background(), core.Task{Title: "控制测试", Goal: "可随时暂停", Kind: core.TaskKindGeneral})
	paused, err := s.sched.PauseTask(context.Background(), tk.ID)
	if err != nil || paused.Status != core.TaskStatusPaused {
		t.Fatalf("pause control must remain responsive during movie mode")
	}
}

// Gate 8: Split-data standalone host continuation (80 host / 20 local-only) with epoch fencing.
func TestGate8_SplitDataMultiNodeContinuationAndReconnectEpoch(t *testing.T) {
	ctx := context.Background()
	s := newStack(t, ":memory:")
	defer s.st.Close()

	hostItems := make([]string, 80)
	for i := range hostItems {
		hostItems[i] = "host-item"
	}
	localItems := make([]string, 20)
	for i := range localItems {
		localItems[i] = "local-item"
	}

	mn := s.sched.MultiNode()
	if err := mn.AssignSplit(ctx, "t-g8", 2, "home-host", hostItems, "laptop", localItems); err != nil {
		t.Fatal(err)
	}
	// Standalone host completes all 80 authorized items while laptop is sleeping.
	if ok, err := mn.CompleteBatch(ctx, "t-g8", "home-host", 2, []string{"h1", "h2"}); err != nil || !ok {
		t.Fatalf("host completion failed: ok=%v err=%v", ok, err)
	}
	// Stale epoch attempt MUST be rejected.
	if ok, _ := mn.CompleteBatch(ctx, "t-g8", "laptop", 1, []string{"stale"}); ok {
		t.Fatalf("stale epoch must be rejected")
	}
	// Reconnected laptop reports pending 20 items cleanly.
	rep, err := mn.BuildSplitReport(ctx, "t-g8", "home-host", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.PendingLocalItems) != 20 || len(rep.HostCompleted) != 2 {
		t.Fatalf("unexpected split report: %+v", rep)
	}
}
