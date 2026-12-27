package routing

import (
	"context"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/runtime"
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
