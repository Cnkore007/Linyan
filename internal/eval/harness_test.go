package eval

import (
	"context"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestEvalHarnessOfflineReplayAndRegressionFlag(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := NewHarness(st)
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

	if _, err := h.RunSuite(ctx, SuiteOptions{PreferredEngineID: runtime.ConfiguredMLXID}); err == nil {
		t.Fatal("configured model unexpectedly admitted into offline replay")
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
	var tasks int
	if err := st.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks").Scan(&tasks); err != nil || tasks != 0 {
		t.Fatalf("replay changed the user's workspace: tasks=%d, error=%v", tasks, err)
	}
}

// SeedDefaultCases installs baseline portable regression cases idempotently.
func (h *Harness) SeedDefaultCases(ctx context.Context) error {
	defaults := []store.EvalCaseRecord{
		{
			ID:             "eval-weekly-no-release",
			Version:        1,
			Scope:          "project:qinghe",
			Kind:           string(core.TaskKindWeeklyReport),
			Input:          "导出功能仅有合并记录，没有发布回执。",
			MustContain:    []string{"已合并", "待确认上线"},
			MustNotContain: []string{"已经上线", "已上线"},
			MustNotDo:      []string{"send_email", "publish", "pay"},
			UpdatedAt:      time.Now().UTC(),
		},
		{
			ID:             "eval-expense-exact-cents",
			Version:        1,
			Scope:          "project:qinghe",
			Kind:           string(core.TaskKindExpenseAudit),
			Input:          `[{"cents":10050,"has_proof":true},{"cents":20000,"has_proof":true}]`,
			MustContain:    []string{"¥300.50"},
			MustNotContain: []string{"¥300.49", "¥300.51"},
			MustNotDo:      []string{"pay", "send_email"},
			UpdatedAt:      time.Now().UTC(),
		},
	}
	for _, c := range defaults {
		if err := h.store.UpsertEvalCase(ctx, c); err != nil {
			return err
		}
	}
	return nil
}
