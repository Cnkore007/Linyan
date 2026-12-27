package routing

import (
	"context"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestRouterExcludesCloudProxyForLocalOnlyAndPrefersDeterministic(t *testing.T) {
	gov := governor.New(governor.DefaultConfig())
	gov.UpdateSignals(governor.Signals{
		Activities:   []governor.Activity{governor.ActivityActiveWork},
		FreeMemMiB:   10240,
		OnACPower:    true,
		Thermal:      governor.ThermalNominal,
		NoInputSince: time.Now(),
		StableSince:  time.Now(),
	})

	// Ollama loopback URL masquerading as local while routing to a cloud model.
	cloudProxy := runtime.NewOpenAICompatibleAdapter(runtime.OpenAICompatConfig{
		ID:              "ollama-cloud-tag",
		Endpoint:        "http://127.0.0.1:11434",
		Model:           "qwen3:8b-cloud",
		ClaimedLocal:    true,
		CloudProxyModel: true,
	})
	det := runtime.NewLocalDeterministicAdapter("local-deterministic")

	r := NewRouter(gov, nil, cloudProxy, det)
	plan, adapter := r.Plan(context.Background(), core.CapabilityRequest{
		Operation:     "expense_audit",
		Scope:         "project:fin",
		LocalOnly:     true,
		AllowUpload:   false,
		Deterministic: true,
	})
	if adapter == nil || adapter.ID() != "local-deterministic" {
		t.Fatalf("expected deterministic local adapter, got %+v", plan)
	}
	if len(plan.Decision.ExcludedCandidates) != 1 {
		t.Fatalf("expected cloud proxy excluded with reason, got %+v", plan.Decision.ExcludedCandidates)
	}
}

func TestPlanRequiresDeterminismForEvidenceOperations(t *testing.T) {
	adapter := runtime.NewOpenAICompatibleAdapter(runtime.OpenAICompatConfig{
		ID: "local-model", Endpoint: "http://127.0.0.1:11434", ClaimedLocal: true,
	})
	router := NewRouter(nil, nil, adapter)
	plan, selected := router.Plan(context.Background(), core.CapabilityRequest{
		Operation: "weekly_report", LocalOnly: true, Deterministic: true,
	})
	if selected != nil || len(plan.Decision.ExcludedCandidates) != 1 {
		t.Fatalf("deterministic evidence task must wait when only a model is available: %+v", plan)
	}
}

func TestPlanUsesAcceptedOutcomesWithoutPriceBonus(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ranker := learning.New(st)
	if err := ranker.RecordFeedback(ctx, learning.FeedbackEvent{
		Scope: "project:doc", TaskKind: "general", Attribution: learning.AttrAccepted,
		ChosenID: "z-accepted", Accepted: true,
	}); err != nil {
		t.Fatal(err)
	}
	// Plan only, no external requests.
	r := NewRouter(nil, ranker,
		runtime.NewOpenAICompatibleAdapter(runtime.OpenAICompatConfig{ID: "a-other"}),
		runtime.NewOpenAICompatibleAdapter(runtime.OpenAICompatConfig{ID: "z-accepted", CostPerCallCents: 10}),
	)
	req := core.CapabilityRequest{Scope: "project:doc", Operation: "general", AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 10}
	plan, _ := r.Plan(ctx, req)
	if plan.EngineID != "z-accepted" {
		t.Fatalf("quality feedback should determine the plan: %+v", plan)
	}
	req.AllowPaidCall = false
	plan, _ = r.Plan(ctx, req)
	if plan.EngineID != "a-other" {
		t.Fatalf("past acceptance cannot grant permission: %+v", plan)
	}
}
