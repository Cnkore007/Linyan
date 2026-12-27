package scheduler

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

type externalDispatchFixture struct {
	*runtime.LocalDeterministicAdapter
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
	fail    bool
}

func (a *externalDispatchFixture) ID() string             { return runtime.ConfiguredExternalID }
func (a *externalDispatchFixture) Locality() string       { return "authorized_cloud" }
func (a *externalDispatchFixture) LocalityVerified() bool { return false }
func (a *externalDispatchFixture) EstimatedCostCents(core.CapabilityRequest) int64 {
	return 12
}
func (a *externalDispatchFixture) MatchesExternalSettings(req core.CapabilityRequest) bool {
	return req.Inputs["external_settings_revision"] == "approved-fixture"
}
func (a *externalDispatchFixture) Execute(ctx context.Context, req core.CapabilityRequest, grant core.ContextGrant) (core.ExecutionReceipt, error) {
	if !a.MatchesExternalSettings(req) || grant.TaskID != req.TaskID || grant.TaskRevision != req.TaskRevision {
		return core.ExecutionReceipt{}, errors.New("approval or grant mismatch")
	}
	a.calls.Add(1)
	if a.entered != nil {
		a.entered <- struct{}{}
		select {
		case <-ctx.Done():
			return core.ExecutionReceipt{}, ctx.Err()
		case <-a.release:
		}
	}
	if a.fail {
		return core.ExecutionReceipt{}, errors.New("uncertain provider outcome")
	}
	return core.ExecutionReceipt{Status: "completed", ArtifactContent: "provider fixture result", CostCents: 12}, nil
}

func TestExternalModelDispatchReservesRevisionOnce(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	adapter := &externalDispatchFixture{
		LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture"),
		entered:                   make(chan struct{}, 2),
		release:                   release,
		fail:                      true,
	}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateTask(ctx, core.Task{
		Title: "external fixture", Goal: "approved task text", Kind: core.TaskKindGeneral, BudgetCapCents: 12,
	})
	if err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{
		PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 12,
	}
	stale := opts
	stale.ExpectedModelSettingsRevision = "stale-fixture"
	if _, err := sc.RunTask(ctx, task.ID, stale); err == nil || adapter.calls.Load() != 0 {
		t.Fatalf("stale settings reached external provider: %v", err)
	}
	first := make(chan error, 1)
	go func() {
		_, err := sc.RunTask(ctx, task.ID, opts)
		first <- err
	}()
	select {
	case err := <-first:
		t.Fatalf("authorized request failed before adapter: %v", err)
	case <-adapter.entered:
	case <-ctx.Done():
		t.Fatal("authorized request did not reach fixture")
	}
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 1 {
		t.Fatalf("concurrent request reached provider: %v", err)
	}
	release <- struct{}{}
	if err := <-first; err == nil {
		t.Fatal("uncertain provider result should surface an error")
	}
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 1 {
		t.Fatalf("unknown dispatch re-executed: %v", err)
	}
	actions, err := st.ListActionsByTask(ctx, task.ID)
	if err != nil || len(actions) != 1 || actions[0].State != core.ActionUnknown || actions[0].CostCents != 12 {
		t.Fatalf("unexpected action ledger: %#v, %v", actions, err)
	}
	waiting, err := st.ListWaitingItems(ctx, true)
	if err != nil || len(waiting) != 1 || waiting[0].TaskID != task.ID {
		t.Fatalf("unknown dispatch requires manual review: %#v, %v", waiting, err)
	}
}

func TestExternalModelReconcilesInterruptedReservation(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	task, err := sc.CreateTask(ctx, core.Task{Title: "interrupted fixture", Kind: core.TaskKindGeneral, BudgetCapCents: 12})
	if err != nil {
		t.Fatal(err)
	}
	action := core.Action{
		ID: "interrupted-action", TaskID: task.ID, RunID: "interrupted-run", TaskRevision: task.Revision,
		Operation: runtime.ExternalInferenceAction, State: core.ActionSubmitted, CostCents: 12,
	}
	if started, err := st.BeginExternalAction(ctx, action); err != nil || !started {
		t.Fatalf("could not set up interrupted reservation: %v", err)
	}
	if count, err := sc.ReconcileOnStartup(ctx); err != nil || count != 1 {
		t.Fatalf("unexpected reconciliation count %d, %v", count, err)
	}
	updated, err := st.GetAction(ctx, action.ID)
	if err != nil || updated == nil || updated.State != core.ActionUnknown {
		t.Fatalf("interrupted receipt should require reconciliation: %#v, %v", updated, err)
	}
	if started, err := st.BeginExternalAction(ctx, action); err != nil || started {
		t.Fatalf("interrupted revision could redispatch: %v", err)
	}
	if count, err := sc.ReconcileOnStartup(ctx); err != nil || count != 0 {
		t.Fatalf("reconciliation repeated: %d, %v", count, err)
	}
}
