package runtime

import (
	"context"

	"github.com/Cnkore007/Linyan/internal/core"
)

// IsolationCaps declares what isolation guarantees an executor adapter actually provides.
// Adapters must NEVER claim isolation they cannot enforce.
type IsolationCaps struct {
	CleanSession        bool `json:"clean_session"`
	ReadOnlyWorkspace   bool `json:"read_only_workspace"`
	ControlledNetwork   bool `json:"controlled_network"`
	ControlledTools     bool `json:"controlled_tools"`
	IsolatedCredentials bool `json:"isolated_credentials"`
}

// ExecutorAdapter is the replaceable contract for deterministic engines, local models, or authorized remote endpoints.
type ExecutorAdapter interface {
	ID() string
	Version() string
	Locality() string // "local", "home_host", "authorized_cloud"
	LocalityVerified() bool
	Deterministic() bool
	EstimatedMemMiB() int
	EstimatedCostCents(req core.CapabilityRequest) int64
	IsolationCaps() IsolationCaps
	SupportsOperation(op string) bool
	Execute(ctx context.Context, req core.CapabilityRequest, grant core.ContextGrant) (core.ExecutionReceipt, error)
}

// LocalDeterministicAdapter executes offline deterministic operations without any model, network, or Python runtime.
type LocalDeterministicAdapter struct {
	id string
}

func NewLocalDeterministicAdapter(id string) *LocalDeterministicAdapter {
	if id == "" {
		id = "local-deterministic"
	}
	return &LocalDeterministicAdapter{id: id}
}

func (a *LocalDeterministicAdapter) ID() string                                        { return a.id }
func (a *LocalDeterministicAdapter) Version() string                                   { return "1.0.0" }
func (a *LocalDeterministicAdapter) Locality() string                                  { return "local" }
func (a *LocalDeterministicAdapter) LocalityVerified() bool                            { return true }
func (a *LocalDeterministicAdapter) Deterministic() bool                               { return true }
func (a *LocalDeterministicAdapter) EstimatedMemMiB() int                              { return 32 }
func (a *LocalDeterministicAdapter) EstimatedCostCents(_ core.CapabilityRequest) int64 { return 0 }
func (a *LocalDeterministicAdapter) IsolationCaps() IsolationCaps {
	return IsolationCaps{
		CleanSession:        true,
		ReadOnlyWorkspace:   true,
		ControlledNetwork:   true,
		ControlledTools:     true,
		IsolatedCredentials: true,
	}
}
func (a *LocalDeterministicAdapter) SupportsOperation(_ string) bool { return true }
func (a *LocalDeterministicAdapter) Execute(_ context.Context, req core.CapabilityRequest, _ core.ContextGrant) (core.ExecutionReceipt, error) {
	return core.ExecutionReceipt{
		Status:   "completed",
		EngineID: a.id,
		Observations: []string{
			"使用本机确定性引擎执行（零网络、零额外费用）",
		},
		CostCents: 0,
		Data:      map[string]any{"operation": req.Operation},
	}, nil
}

// AltLocalAdapter simulates a second interchangeable local executor for executor-switch tests.
type AltLocalAdapter struct {
	*LocalDeterministicAdapter
}

func NewAltLocalAdapter() *AltLocalAdapter {
	return &AltLocalAdapter{LocalDeterministicAdapter: NewLocalDeterministicAdapter("local-template-v2")}
}

func (a *AltLocalAdapter) Version() string { return "2.0.0" }
