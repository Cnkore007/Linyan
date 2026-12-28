package device

import (
	"context"
	"errors"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

// LocalModelAdapter invokes an existing loopback model selected by the user.
type LocalModelAdapter struct {
	cfg LocalRuntimeConfig
}

func NewLocalModelAdapter(cfg LocalRuntimeConfig) *LocalModelAdapter {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Minute
	}
	return &LocalModelAdapter{cfg: cfg}
}

func (a *LocalModelAdapter) ID() string {
	if a.cfg.Runtime == RuntimeMLX {
		return runtime.ConfiguredMLXID
	}
	return runtime.ConfiguredOllamaID
}

func (a *LocalModelAdapter) ConfiguredModelIdentity() string { return a.cfg.Model }

func (a *LocalModelAdapter) ConfiguredRequestIdentity() string {
	return a.cfg.Runtime + "\n" + a.cfg.Endpoint
}

func (*LocalModelAdapter) Version() string  { return "1.0.0" }
func (*LocalModelAdapter) Locality() string { return "local" }
func (a *LocalModelAdapter) LocalityVerified() bool {
	_, err := ValidateLocalRuntime(a.cfg)
	return err == nil
}
func (*LocalModelAdapter) Deterministic() bool                             { return false }
func (*LocalModelAdapter) EstimatedMemMiB() int                            { return 2048 }
func (*LocalModelAdapter) EstimatedCostCents(core.CapabilityRequest) int64 { return 0 }
func (*LocalModelAdapter) IsolationCaps() runtime.IsolationCaps {
	return runtime.IsolationCaps{CleanSession: true}
}
func (*LocalModelAdapter) SupportsOperation(op string) bool {
	return op == string(core.TaskKindGeneral)
}

func (a *LocalModelAdapter) Execute(ctx context.Context, req core.CapabilityRequest, _ core.ContextGrant) (core.ExecutionReceipt, error) {
	if !a.SupportsOperation(req.Operation) || req.Deterministic {
		return core.ExecutionReceipt{}, errors.New("local model does not support this operation")
	}
	prompt, err := runtime.ConfiguredPrompt(req)
	if err != nil {
		return core.ExecutionReceipt{}, err
	}
	start := time.Now()
	text, unfinished, err := generateLocal(ctx, a.cfg, prompt)
	if err != nil {
		return core.ExecutionReceipt{}, err
	}
	receipt := core.ExecutionReceipt{
		Status: "completed", EngineID: a.ID(), ArtifactContent: text,
		DurationMs: time.Since(start).Milliseconds(),
	}
	if unfinished != "" {
		receipt.Status = "incomplete"
		receipt.Observations = []string{unfinished}
	}
	return receipt, nil
}
