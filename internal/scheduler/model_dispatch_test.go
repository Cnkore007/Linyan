package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
)

type externalDispatchFixture struct {
	*runtime.LocalDeterministicAdapter
	entered    chan struct{}
	release    chan struct{}
	calls      atomic.Int32
	fail       bool
	onResponse func()
	status     string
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
	if a.onResponse != nil {
		a.onResponse()
	}
	status := a.status
	if status == "" {
		status = "completed"
	}
	return core.ExecutionReceipt{Status: status, ArtifactContent: "provider fixture result", CostCents: 12,
		Data: map[string]any{"provider_receipt_id": "fixture-provider-id"}}, nil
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
	approval, err := sc.PreviewExternalApproval(ctx, task.ID, "approved-fixture", 12)
	if err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{
		ExternalApprovalToken: approval.ApprovalToken,
		PreferredEngineID:     runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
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

func TestExternalApprovalChangesAndCancellation(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture")}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateTask(ctx, core.Task{Title: "external", Goal: "original text", Kind: core.TaskKindGeneral, BudgetCapCents: 12})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := sc.PreviewExternalApproval(ctx, task.ID, "approved-fixture", 12)
	if err != nil || preview.Prompt != task.Goal {
		t.Fatalf("preview does not match exact task text: %+v, %v", preview, err)
	}
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: preview.ApprovalToken, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 12}
	withoutUpload := opts
	withoutUpload.AllowUpload = false
	if _, err := sc.RunTask(ctx, task.ID, withoutUpload); err == nil {
		t.Fatal("fee permission alone allowed disclosure")
	}
	withoutPayment := opts
	withoutPayment.AllowPaidCall = false
	if _, err := sc.RunTask(ctx, task.ID, withoutPayment); err == nil {
		t.Fatal("upload permission alone allowed a paid call")
	}
	if _, _, err := sc.ReviseTask(ctx, task.ID, "new text", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 0 {
		t.Fatalf("revised text reached the provider with stale consent: %v", err)
	}
	preview, err = sc.PreviewExternalApproval(ctx, task.ID, "approved-fixture", 12)
	if err != nil || preview.Prompt != "new text" {
		t.Fatalf("revised preview was not refreshed: %+v, %v", preview, err)
	}
	opts.ExternalApprovalToken = preview.ApprovalToken
	if err := sc.WithdrawExternalApproval(ctx, task.ID, preview.ApprovalToken); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 0 {
		t.Fatalf("withdrawn approval reached the provider: %v", err)
	}
	preview, err = sc.PreviewExternalApproval(ctx, task.ID, "approved-fixture", 12)
	if err != nil {
		t.Fatal(err)
	}
	opts.ExternalApprovalToken = preview.ApprovalToken
	if _, _, err := sc.CancelTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 0 {
		t.Fatalf("cancelled request reached the provider: %v", err)
	}
}

func TestCompletedExternalReceiptSurvivesInterruptedPublication(t *testing.T) {
	sc, inMemory, _ := newTestScheduler(t)
	defer inMemory.Close()
	path := filepath.Join(t.TempDir(), "workspace.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	sc.store = st
	ctx, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	adapter := &externalDispatchFixture{
		LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture"),
		onResponse:                disconnect, status: "incomplete",
	}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateTask(ctx, core.Task{Title: "recover fixture", Kind: core.TaskKindGeneral, BudgetCapCents: 12})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := sc.PreviewExternalApproval(ctx, task.ID, "approved-fixture", 12)
	if err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: preview.ApprovalToken, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 12}
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 1 {
		t.Fatalf("fixture did not interrupt the first publication: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx = context.Background()
	restarted := &Scheduler{store: st}
	if count, err := restarted.ReconcileOnStartup(ctx); err != nil || count != 1 {
		t.Fatalf("startup did not reuse the saved response without a provider: %d, %v", count, err)
	}
	if count, err := restarted.ReconcileOnStartup(ctx); err != nil || count != 0 {
		t.Fatalf("startup duplicated completed delivery: %d, %v", count, err)
	}
	actions, err := st.ListActionsByTask(ctx, task.ID)
	if err != nil || len(actions) != 1 || actions[0].ExternalReceipt != "fixture-provider-id" || actions[0].State != core.ActionCompleted {
		t.Fatalf("durable provider receipt missing: %+v, %v", actions, err)
	}
	artifacts, err := st.ListArtifactsByTask(ctx, task.ID)
	if err != nil || len(artifacts) != 1 || artifacts[0].Content != "provider fixture result" {
		t.Fatalf("original response was not delivered intact: %+v, %v", artifacts, err)
	}
	current, err := st.GetTask(ctx, task.ID)
	if err != nil || current.Status != core.TaskStatusWaitingUser {
		t.Fatalf("incomplete provider result was marked as a completed task: %+v, %v", current, err)
	}
}

func TestReconciledExternalActionDoesNotReplay(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture"), fail: true}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateTask(ctx, core.Task{Title: "reconciliation fixture", Kind: core.TaskKindGeneral, BudgetCapCents: 12})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := sc.PreviewExternalApproval(ctx, task.ID, "approved-fixture", 12)
	if err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: preview.ApprovalToken, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 12}
	if _, err := sc.RunTask(ctx, task.ID, opts); !errors.Is(err, errExternalUnknown) {
		t.Fatalf("fixture did not reach the unknown state: %v", err)
	}
	actionID := externalModelActionID(task)
	if _, err := sc.ReconcileExternalAction(ctx, "another-task", actionID, "completed", "receipt"); err == nil {
		t.Fatal("reconciliation unexpectedly crossed task boundaries")
	}
	action, err := sc.ReconcileExternalAction(ctx, task.ID, actionID, "completed", "verified-service-receipt")
	if err != nil || action.State != core.ActionCompleted || action.ExternalReceipt != "verified-service-receipt" {
		t.Fatalf("action was not reconciled: %+v, %v", action, err)
	}
	waiting, err := st.GetWaitingItem(ctx, "review:"+actionID)
	if err != nil || waiting == nil || !waiting.Resolved {
		t.Fatalf("waiting item was not resolved atomically: %+v, %v", waiting, err)
	}
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 1 {
		t.Fatalf("reconciled external call was dispatched again: %v", err)
	}
}

func TestExternalReceiptRemainsVisibleAfterTaskCancellation(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	adapter := &externalDispatchFixture{
		LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture"),
		entered:                   make(chan struct{}, 1), release: release,
	}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateTask(ctx, core.Task{Title: "cancel fixture", Kind: core.TaskKindGeneral, BudgetCapCents: 12})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := sc.PreviewExternalApproval(ctx, task.ID, "approved-fixture", 12)
	if err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: preview.ApprovalToken, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 12}
	done := make(chan error, 1)
	go func() {
		_, err := sc.RunTask(ctx, task.ID, opts)
		done <- err
	}()
	select {
	case <-adapter.entered:
	case err := <-done:
		t.Fatalf("call did not dispatch: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, _, err := sc.CancelTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	release <- struct{}{}
	if err := <-done; err == nil {
		t.Fatal("cancelled task accepted stale result publication")
	}
	if _, err := sc.ReconcileOnStartup(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := st.GetTask(ctx, task.ID)
	if err != nil || current.Status != core.TaskStatusCancelled || current.Revision != task.Revision+1 {
		t.Fatalf("provider response changed the cancelled task: %+v, %v", current, err)
	}
	actions, err := st.ListActionsByTask(ctx, task.ID)
	if err != nil || len(actions) != 1 || actions[0].ExternalReceipt != "fixture-provider-id" || actions[0].State != core.ActionCompleted {
		t.Fatalf("provider result was lost after cancellation: %+v, %v", actions, err)
	}
	artifacts, err := st.ListArtifactsByTask(ctx, task.ID)
	if err != nil || len(artifacts) != 0 || adapter.calls.Load() != 1 {
		t.Fatalf("cancelled task published or replayed the provider result: %+v, %v", artifacts, err)
	}
}
