package learning

import (
	"context"
	"testing"

	"github.com/Cnkore007/Linyan/internal/store"
)

func TestRankerAttributionNoRecordAndReset(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r := New(st)
	ctx := context.Background()

	// "这次不记" must not persist.
	if err := r.RecordFeedback(ctx, FeedbackEvent{
		TaskKind:    "weekly_report",
		Scope:       "project:a",
		ChosenID:    "skill-b",
		Attribution: AttrQualityOverride,
		Accepted:    true,
		NoRecord:    true,
	}); err != nil {
		t.Fatal(err)
	}
	stats, _ := r.GetStats(ctx)
	if stats.TotalSamples != 0 {
		t.Fatalf("expected 0 samples when NoRecord=true, got %d", stats.TotalSamples)
	}

	// Infra failures must NOT reduce preference boost.
	_ = r.RecordFeedback(ctx, FeedbackEvent{
		TaskKind:    "weekly_report",
		Scope:       "project:a",
		ChosenID:    "skill-b",
		RejectedID:  "skill-a",
		Attribution: AttrNetworkError,
		Accepted:    false,
	})
	_ = r.RecordFeedback(ctx, FeedbackEvent{
		TaskKind:    "weekly_report",
		Scope:       "project:a",
		ChosenID:    "skill-b",
		RejectedID:  "skill-a",
		Attribution: AttrQuotaExhausted,
		Accepted:    false,
	})
	boostA, _ := r.CandidateOverrideBoost(ctx, "project:a", "weekly_report", "skill-a")
	if boostA != 0 {
		t.Fatalf("infra errors must not penalize candidate, got boost=%v", boostA)
	}

	// Explicit quality override with acceptance boosts B and lowers A.
	_ = r.RecordFeedback(ctx, FeedbackEvent{
		TaskKind:    "weekly_report",
		Scope:       "project:a",
		ChosenID:    "skill-b",
		RejectedID:  "skill-a",
		Attribution: AttrQualityOverride,
		Accepted:    true,
		Features:    Features{KeywordMatch: 0.8, ScopeMatch: 1.0, AcceptanceRate: 1.0, OverrideBoost: 1.0},
	})
	boostB, _ := r.CandidateOverrideBoost(ctx, "project:a", "weekly_report", "skill-b")
	boostA, _ = r.CandidateOverrideBoost(ctx, "project:a", "weekly_report", "skill-a")
	if boostB <= boostA {
		t.Fatalf("expected B (%v) > A (%v) after accepted override", boostB, boostA)
	}

	holdout := []HoldoutCase{
		{
			Name:       "prefer-b",
			ExpectedID: "skill-b",
			Candidates: map[string]Features{
				"skill-a": {KeywordMatch: 0.5, ScopeMatch: 1.0, AcceptanceRate: 0.2, OverrideBoost: 0.0},
				"skill-b": {KeywordMatch: 0.5, ScopeMatch: 1.0, AcceptanceRate: 0.9, OverrideBoost: 1.0},
			},
		},
	}
	shadow, promoted, err := r.FitAndPromote(ctx, holdout)
	if err != nil || promoted || shadow.Active || shadow.SampleCount == 0 {
		t.Fatalf("expected evaluated shadow weights without activation, got %+v promoted=%v err=%v", shadow, promoted, err)
	}
	if _, version, err := r.ActiveWeights(ctx); err != nil || version != "baseline-v1" {
		t.Fatalf("technical holdout changed the stable default: %q %v", version, err)
	}

	if err := r.ResetAll(ctx); err != nil {
		t.Fatal(err)
	}
	stats, _ = r.GetStats(ctx)
	if stats.TotalSamples != 0 || stats.ActiveVersion != "baseline-v1" {
		t.Fatalf("expected clean baseline after reset, got %+v", stats)
	}
}
