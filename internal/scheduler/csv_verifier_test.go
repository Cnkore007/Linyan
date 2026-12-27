package scheduler

import (
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

func TestVerifyCSVRoundTripAndSwarmIsolationPlan(t *testing.T) {
	grant := core.ContextGrant{Role: "reviewer", HideAuthorClaims: true, RunID: "rev-csv"}
	expected := [][]string{
		{"名称", "备注", "金额"},
		{"青禾", "含\"引号\"与\n换行", ""},
	}

	goodCSV := "名称,备注,金额\n青禾,\"含\"\"引号\"\"与\n换行\",\n"
	ev, err := VerifyCSVRoundTrip(grant, "t-csv", expected, goodCSV)
	if err != nil || ev.Verdict != "pass" {
		t.Fatalf("expected pass for valid CSV roundtrip, got verdict=%s findings=%+v err=%v", ev.Verdict, ev.Findings, err)
	}

	badCSV := "名称,备注,金额\n青禾,\"含\"\"引号\"\"与 换行\",\n"
	evBad, err := VerifyCSVRoundTrip(grant, "t-csv", expected, badCSV)
	if err != nil || evBad.Verdict != "fail" || len(evBad.Findings) == 0 {
		t.Fatalf("expected fail with minimal counterexample, got %+v err=%v", evBad, err)
	}

	// Non-blind grant must be refused.
	if _, err := VerifyCSVRoundTrip(core.ContextGrant{Role: "author"}, "t-csv", expected, goodCSV); err == nil {
		t.Fatalf("expected error for non-blind grant")
	}

	// Worktree alone does NOT count as isolated blind review.
	plan := PlanSwarmExecution(SwarmPlanRequest{
		InterfaceFrozen:      true,
		HasIsolatedWorkspace: true,
		ReviewerIsolationCaps: runtime.IsolationCaps{
			CleanSession:      true,
			ReadOnlyWorkspace: true,
			ControlledNetwork: false, // missing!
		},
	})
	if plan.ExecutionMode != "parallel_isolated_worktree" {
		t.Fatalf("expected parallel execution, got %+v", plan)
	}
	if plan.ReviewStatus != "unisolated_self_check" {
		t.Fatalf("missing network isolation must NOT claim isolated_blind_review, got %+v", plan)
	}
}
