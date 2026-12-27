package eval

import (
	"context"
	"testing"

	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/sect"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestEvalHarnessOfflineReplayAndRegressionFlag(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mem := memory.New(st)
	ranker := learning.New(st)
	sk := skills.NewRegistry(st, ranker)
	_ = sk.SeedBuiltins(ctx)
	sec := sect.NewLedger(st)
	gov := governor.New(governor.DefaultConfig())
	router := routing.NewRouter(gov, ranker, runtime.NewLocalDeterministicAdapter("local-deterministic"))
	sched := scheduler.New(st, mem, sk, ranker, sec, gov, router)

	h := NewHarness(st, sched)
	if err := h.SeedDefaultCases(ctx); err != nil {
		t.Fatal(err)
	}
	rep, err := h.RunSuite(ctx, SuiteOptions{BaselinePassRate: 1.0})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total < 2 || rep.Failed != 0 || rep.RollbackRecommended {
		t.Fatalf("expected all offline replay cases to pass, got %+v", rep)
	}

	// Inject an intentionally failing case to confirm regression triggers RollbackRecommended.
	_ = st.UpsertEvalCase(ctx, store.EvalCaseRecord{
		ID:          "eval-impossible",
		Version:     1,
		Scope:       "project:qinghe",
		Kind:        "weekly_report",
		Input:       "测试回归",
		MustContain: []string{"不可能存在的字符串XYZ"},
	})
	rep2, err := h.RunSuite(ctx, SuiteOptions{BaselinePassRate: 1.0})
	if err != nil {
		t.Fatal(err)
	}
	if !rep2.RollbackRecommended || rep2.Failed != 1 {
		t.Fatalf("expected rollback recommendation on regression, got %+v", rep2)
	}
}
