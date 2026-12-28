package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/skills"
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
	resultText string
	prompt     string
}

func (a *externalDispatchFixture) ExternalDestination() (string, string) {
	return "https://provider.example/v1/chat/completions", "fixture-model"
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
	a.prompt, _ = req.Inputs["prompt"].(string)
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
	result := a.resultText
	if result == "" {
		result = "provider fixture result"
	}
	return core.ExecutionReceipt{Status: status, ArtifactContent: result, CostCents: 12,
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

func TestCloudStepApprovalBindsPurposeAndTaskBudget(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture")}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateTask(ctx, core.Task{Title: "staged", Goal: "exact authorized text", BudgetCapCents: 24})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 24, externalPlanning)
	if err != nil || preview.Endpoint == "" || preview.Model == "" || !strings.Contains(preview.Prompt, task.Goal) {
		t.Fatalf("invalid planning preview: %+v, %v", preview, err)
	}
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: preview.ApprovalToken, ExternalStep: externalDraft, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 24}
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 0 {
		t.Fatalf("planning consent claimed a draft: %v", err)
	}
	opts.ExternalStep = externalPlanning
	encodedGraph, err := json.Marshal(defaultExecutionGraph(""))
	if err != nil {
		t.Fatal(err)
	}
	adapter.resultText = string(encodedGraph)
	plan, err := sc.RunTask(ctx, task.ID, opts)
	if err != nil || plan.ExternalStepResult == nil || plan.ExternalStepResult.OperationID != preview.OperationID ||
		plan.Artifact.ID != "" || adapter.prompt != preview.Prompt {
		t.Fatalf("invalid planning result: %+v, %v", plan, err)
	}
	adapter.resultText = ""
	preview, err = sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 24, externalDraft)
	if err != nil {
		t.Fatal(err)
	}
	opts.ExternalStep, opts.ExternalApprovalToken = externalDraft, preview.ApprovalToken
	draft, err := sc.RunTask(ctx, task.ID, opts)
	if err != nil || draft.Artifact.ID == "" || draft.Artifact.Content != "provider fixture result" {
		t.Fatalf("invalid draft result: %+v, %v", draft, err)
	}
	if _, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 24, externalReview); err == nil || adapter.calls.Load() != 2 {
		t.Fatalf("review exceeded the cumulative cap: %v", err)
	}
}

func TestCloudPlannerRejectsUnsupportedGraphAndKeepsLocalFallback(t *testing.T) {
	for _, variant := range []string{"unknown field", "duplicate step", "external capability", "invalid dependency", "unlisted skill"} {
		t.Run(variant, func(t *testing.T) {
			sc, st, _ := newTestScheduler(t)
			defer st.Close()
			ctx := context.Background()
			task, err := sc.CreateTask(ctx, core.Task{Title: "draft", Goal: "Summarize the task", BudgetCapCents: 24})
			if err != nil {
				t.Fatal(err)
			}
			graph := defaultExecutionGraph("")
			switch variant {
			case "duplicate step":
				graph.Steps[1].ID = graph.Steps[0].ID
			case "external capability":
				graph.Steps[1].Capabilities = []string{"publish"}
			case "invalid dependency":
				graph.Steps[1].DependsOn = []string{"verify"}
			case "unlisted skill":
				graph.SkillID = "unlisted"
			}
			encoded, err := json.Marshal(graph)
			if err != nil {
				t.Fatal(err)
			}
			if variant == "unknown field" {
				encoded = append([]byte(`{"tools":["send"],`), encoded[1:]...)
			}
			adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture"), resultText: string(encoded)}
			sc.router.SetConfiguredModel(adapter)
			preview, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 24, externalPlanning)
			if err != nil {
				t.Fatal(err)
			}
			opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
				ExternalApprovalToken: preview.ApprovalToken, ExternalStep: externalPlanning, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 24}
			if _, err := sc.RunTask(ctx, task.ID, opts); !errors.Is(err, errInvalidExecutionGraph) {
				t.Fatalf("invalid graph error = %v", err)
			}
			if saved, err := st.GetExternalResult(ctx, preview.OperationID); err != nil || saved != nil {
				t.Fatalf("invalid planner body reached durable results: %v, %v", saved != nil, err)
			}
			if graph, err := sc.ExecutionGraphStatus(ctx, task.ID); err != nil || graph.Status != "unplanned" {
				t.Fatalf("invalid plan changed graph status: %+v, %v", graph, err)
			}
			if result, err := sc.RunTask(ctx, task.ID, RunOptions{}); err != nil || result.Artifact.ID == "" || adapter.calls.Load() != 1 {
				t.Fatalf("local fallback failed: %+v, %v", result, err)
			}
		})
	}
}

func TestCloudApprovedWriterLoadsOnlySelectedSkill(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	const body = "Use a two-column comparison followed by a decision."
	registry := skills.NewRegistry(st, nil)
	for _, skill := range []skills.Skill{
		{ID: "comparison", Name: "comparison", Scope: "project:fixture", Description: "Compare choices", Body: body},
		{ID: "other-comparison", Name: "comparison", Scope: "project:other", Description: "Other scope metadata", Body: "Other scope body"},
	} {
		skill.Enabled, skill.ScriptsDisabled, skill.OfflineCapable = true, true, true
		if err := registry.Upsert(ctx, skill); err != nil {
			t.Fatal(err)
		}
	}
	encoded, err := json.Marshal(defaultExecutionGraph("comparison"))
	if err != nil {
		t.Fatal(err)
	}
	adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture"), resultText: string(encoded)}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateTask(ctx, core.Task{Title: "comparison", Goal: "Compare choices", Scope: "project:fixture", BudgetCapCents: 36})
	if err != nil {
		t.Fatal(err)
	}
	planPreview, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 36, externalPlanning)
	if err != nil || !strings.Contains(planPreview.Prompt, "Compare choices") || strings.Contains(planPreview.Prompt, body) || strings.Contains(planPreview.Prompt, "Other scope") {
		t.Fatalf("wrong planning projection: %+v, %v", planPreview, err)
	}
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture", ExternalApprovalToken: planPreview.ApprovalToken,
		ExternalStep: externalPlanning, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 36}
	if _, err := sc.RunTask(ctx, task.ID, opts); err != nil {
		t.Fatal(err)
	}
	draftPreview, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 36, externalDraft)
	if err != nil || !strings.Contains(draftPreview.Prompt, body) || strings.Contains(draftPreview.Prompt, "Other scope") {
		t.Fatalf("wrong writer projection: %+v, %v", draftPreview, err)
	}
	opts.ExternalStep, opts.ExternalApprovalToken = externalDraft, draftPreview.ApprovalToken
	adapter.resultText = "A comparison with a proposed decision."
	result, err := sc.RunTask(ctx, task.ID, opts)
	if err != nil || result.Artifact.ID == "" || adapter.prompt != draftPreview.Prompt {
		t.Fatalf("approved writer failed: %+v, %v", result, err)
	}
	if replay, err := sc.RunTask(ctx, task.ID, opts); err != nil || replay.Artifact.ID != result.Artifact.ID || adapter.calls.Load() != 2 {
		t.Fatalf("writer replay did not reuse durable result: %+v, %v", replay, err)
	}
	if _, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 36, externalPlanning); err == nil {
		t.Fatal("planning should not replace an executed graph")
	}
	status, err := sc.ExecutionGraphStatus(ctx, task.ID)
	if err != nil || len(status.Steps) != 4 || status.Steps[2].SkillID != "comparison" || status.Steps[2].Status != "completed" {
		t.Fatalf("wrong writer checkpoint: %+v, %v", status, err)
	}
	evidence := result.Evidence
	evidence.ArtifactVersion++
	if err := st.InsertEvidence(ctx, evidence); err != nil {
		t.Fatal(err)
	}
	if replay, err := sc.RunTask(ctx, task.ID, opts); !errors.Is(err, errGraphInputsChanged) || replay.Artifact.ID != "" || adapter.calls.Load() != 2 {
		t.Fatalf("writer replay accepted mismatched evidence: %+v, %v", replay, err)
	}
}

func TestCloudPauseRevokesPreviewAndDropsLateReceiptBodyAfterResume(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture"),
		entered: make(chan struct{}, 1), release: make(chan struct{})}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateTask(ctx, core.Task{Title: "pause cloud", BudgetCapCents: 36})
	if err != nil {
		t.Fatal(err)
	}
	newPreview := func() ExternalApprovalPreview {
		t.Helper()
		preview, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 36, externalDraft)
		if err != nil {
			t.Fatal(err)
		}
		return preview
	}
	preview := newPreview()
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: preview.ApprovalToken, ExternalStep: externalDraft, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 36}
	pauseAndResume := func() {
		t.Helper()
		if _, err := sc.PauseTask(ctx, task.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := sc.ResumeTask(ctx, task.ID, task.Revision); err != nil {
			t.Fatal(err)
		}
	}
	pauseAndResume()
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 0 {
		t.Fatalf("frozen preview survived resume: %v", err)
	}
	preview = newPreview()
	opts.ExternalApprovalToken = preview.ApprovalToken
	done := make(chan error, 1)
	go func() {
		_, err := sc.RunTask(ctx, task.ID, opts)
		done <- err
	}()
	select {
	case <-adapter.entered:
	case err := <-done:
		t.Fatalf("approved draft failed before dispatch: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	pauseAndResume()
	close(adapter.release)
	if err := <-done; err == nil {
		t.Fatal("late output returned after resume")
	}
	action, err := st.GetAction(ctx, preview.OperationID)
	if err != nil || action == nil || action.State != core.ActionCompleted || action.ExternalReceipt != "fixture-provider-id" {
		t.Fatalf("provider receipt metadata was lost: %+v, %v", action, err)
	}
	receipt, err := st.GetExternalResult(ctx, preview.OperationID)
	if err != nil || receipt != nil {
		t.Fatalf("stale response body persisted: %+v, %v", receipt, err)
	}
}

func TestCloudWeeklyBindsSelectedEvidenceAndPublishesVerifiedDraft(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture")}
	sc.router.SetConfiguredModel(adapter)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	selected := []localsource.Selection{{Kind: "folder", Path: root}}
	writeChange := func(summary string) {
		t.Helper()
		change, err := json.Marshal(weeklyChange{SourceID: "pr-17", SourceURL: "https://github.com/example/project/pull/17",
			ProjectID: "example", Version: "merge-17", MergedAt: time.Now().UTC().Add(-time.Hour), Summary: summary})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "pr-17.linyan-change.json"), change, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeChange("增加周报功能")
	if err := os.WriteFile(filepath.Join(root, "unrelated.txt"), []byte("must stay local"), 0600); err != nil {
		t.Fatal(err)
	}
	task, err := sc.CreateCloudWeeklyTask(ctx, core.Task{Title: "项目周报", Goal: "风险放最前面，先给我看，别发。",
		Scope: "project:example", Kind: core.TaskKindWeeklyReport, BudgetCapCents: 36,
		Metadata: map[string]any{"customer_id": "customer-b"}}, selected)
	if err != nil {
		t.Fatal(err)
	}
	newPreview := func() ExternalApprovalPreview {
		t.Helper()
		preview, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 36, externalDraft)
		if err != nil {
			t.Fatal(err)
		}
		return preview
	}
	preview := newPreview()
	if strings.Contains(preview.Prompt, "must stay local") || strings.Contains(preview.Prompt, root) || !strings.Contains(preview.Prompt, "增加周报功能") {
		t.Fatal("preview did not isolate structured evidence")
	}
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: preview.ApprovalToken, ExternalStep: externalDraft, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 36}
	tokenDigest := digestString(preview.ApprovalToken)
	preview.ApprovalToken = ""
	binding := preview.binding()
	if pending, err := st.HasExternalApproval(ctx, tokenDigest, task.ID, task.Revision, binding); err != nil || !pending {
		t.Fatalf("customer B preview did not save a pending approval: %v", err)
	}
	customerA := "customer-a"
	revised, _, err := sc.ReviseTaskRevision(ctx, task.ID, "", false, nil, task.Revision, &customerA)
	if err != nil || revised.Revision != task.Revision+1 || revised.Metadata["customer_id"] != customerA {
		t.Fatalf("customer A revision failed: %+v, %v", revised, err)
	}
	if pending, err := st.HasExternalApproval(ctx, tokenDigest, task.ID, task.Revision, binding); err != nil || pending {
		t.Fatalf("customer B approval survived the revision: %v", err)
	}
	if _, err := sc.RunTask(ctx, task.ID, opts); !errors.Is(err, errExternalApproval) || adapter.calls.Load() != 0 {
		t.Fatalf("customer B approval was reusable after revision: %v", err)
	}
	task = revised
	preview = newPreview()
	if preview.TaskRevision != task.Revision {
		t.Fatalf("new preview bound revision %d, want %d", preview.TaskRevision, task.Revision)
	}
	opts.ExternalApprovalToken = preview.ApprovalToken
	writeChange("更新周报功能")
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 0 {
		t.Fatalf("changed evidence reached the provider: %v", err)
	}
	preview = newPreview()
	for _, field := range preview.Fields {
		if field.Name == "evidence_layout" {
			adapter.resultText = field.Value
		}
	}
	opts.ExternalApprovalToken = preview.ApprovalToken
	result, err := sc.RunTask(ctx, task.ID, opts)
	if err != nil || result.Artifact.ID == "" || !cloudWeeklyDraftVerified(result.Evidence) || !strings.Contains(result.Artifact.Content, "更新周报功能") {
		t.Fatalf("verified weekly draft missing: %+v, %v", result, err)
	}
	const missingTemplateWarning = "未找到该客户上期已采纳终稿，当前使用通用结构，版式待确认"
	if result.Evidence.Verdict != "warn" || !strings.Contains(strings.Join(result.Evidence.UnverifiedItems, "\n"), missingTemplateWarning) {
		t.Fatalf("missing template warning was not verified: %+v", result.Evidence)
	}
	inputs, err := st.GetWeeklyReviewInputs(ctx, result.Artifact.ID)
	if err != nil || inputs == nil || !inputs.MissingTemplate {
		t.Fatalf("missing template was not saved for review replay: %+v, %v", inputs, err)
	}
	review, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 36, externalReview)
	if err != nil || !strings.Contains(review.Prompt, result.Artifact.Content) {
		t.Fatalf("review did not bind current verified draft: %+v, %v", review, err)
	}
	opts.ExternalStep, opts.ExternalApprovalToken = externalReview, review.ApprovalToken
	adapter.resultText = "保留待确认项。"
	reviewResult, err := sc.RunTask(ctx, task.ID, opts)
	if err != nil || reviewResult.ExternalStepResult == nil || reviewResult.ExternalStepResult.Content != adapter.resultText ||
		reviewResult.Artifact.ID != "" || reviewResult.Task.ActiveRunID != result.Run.ID || adapter.prompt != review.Prompt {
		t.Fatalf("review changed or disconnected from the verified draft: %+v, %v", reviewResult, err)
	}
}

func TestCloudFreezeDiscardsUndeliveredRecoveryResponse(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	requestCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture"), onResponse: disconnect}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateTask(ctx, core.Task{Title: "undelivered", BudgetCapCents: 24})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := sc.PreviewExternalApproval(ctx, task.ID, "approved-fixture", 24)
	if err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: preview.ApprovalToken, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 24}
	if _, err := sc.RunTask(requestCtx, task.ID, opts); err == nil {
		t.Fatal("disconnect should leave a durable response before local publication")
	}
	if receipt, err := st.GetExternalResult(ctx, preview.OperationID); err != nil || receipt == nil {
		t.Fatalf("receipt not staged: %v", err)
	}
	if _, err := sc.PauseTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ResumeTask(ctx, task.ID, task.Revision); err != nil {
		t.Fatal(err)
	}
	if count, err := sc.ReconcileOnStartup(ctx); err != nil || count != 0 {
		t.Fatalf("startup delivered a frozen response: %d, %v", count, err)
	}
	fresh, err := sc.PreviewExternalApproval(ctx, task.ID, "approved-fixture", 24)
	if err != nil {
		t.Fatal(err)
	}
	opts.ExternalApprovalToken = fresh.ApprovalToken
	if _, err := sc.RunTask(ctx, task.ID, opts); err == nil || adapter.calls.Load() != 1 {
		t.Fatalf("new preview revived or replayed a frozen response: %v", err)
	}
	artifacts, err := st.ListArtifactsByTask(ctx, task.ID)
	if err != nil || len(artifacts) != 0 {
		t.Fatalf("frozen response published: %+v, %v", artifacts, err)
	}
}

func TestCloudUnknownOutcomeLeavesTaskPaused(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture"),
		entered: make(chan struct{}, 1), release: make(chan struct{}), fail: true}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateTask(ctx, core.Task{Title: "unknown after pause", BudgetCapCents: 24})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := sc.PreviewExternalApproval(ctx, task.ID, "approved-fixture", 24)
	if err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: preview.ApprovalToken, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 24}
	done := make(chan error, 1)
	go func() {
		_, err := sc.RunTask(ctx, task.ID, opts)
		done <- err
	}()
	select {
	case <-adapter.entered:
	case err := <-done:
		t.Fatalf("approved draft failed before dispatch: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := sc.PauseTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	close(adapter.release)
	if err := <-done; !errors.Is(err, errExternalUnknown) {
		t.Fatalf("wanted unknown outcome, got %v", err)
	}
	current, err := st.GetTask(ctx, task.ID)
	if err != nil || current.Status != core.TaskStatusPaused {
		t.Fatalf("provider failure replaced paused status: %+v, %v", current, err)
	}
}
