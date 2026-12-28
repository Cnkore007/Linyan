package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestEvolutionReplayConsentPairingTrialAndForget(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	h := NewHarness(db)
	cutoff := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	for i, id := range []string{"development", "holdout-a", "holdout-b"} {
		saveReplayFixture(t, ctx, db, id, "project-a", "", cutoff.AddDate(0, 0, -i*14))
	}
	saveReplayFixture(t, ctx, db, "foreign", "project-b", "", cutoff.AddDate(0, 0, -45))
	saveReplayFixture(t, ctx, db, "other-customer", "project-a", "customer-only-local", cutoff.AddDate(0, 0, -45))
	initial, err := h.Evolution(ctx, "project-a")
	if err != nil || len(initial.Tasks) != 4 {
		t.Fatalf("project replay inventory: %+v, %v", initial.Tasks, err)
	}
	groups := make(map[string]int)
	for _, sample := range initial.Tasks {
		groups[sample.ID] = sample.Group
	}
	if groups["development"] == 0 || groups["development"] != groups["holdout-a"] || groups["development"] == groups["other-customer"] {
		t.Fatalf("replay sample groups: %+v", groups)
	}
	request := ReplayRequest{ProjectID: "project-a", DevelopmentTaskIDs: []string{"development"},
		HoldoutTaskIDs: []string{"holdout-a", "holdout-b"}, ExpectedRevisions: map[string]int{"development": 1, "holdout-a": 1, "holdout-b": 1}}
	if _, err := h.ReplayWeekly(ctx, request); !errors.Is(err, ErrReplayConsent) {
		t.Fatalf("unconsented replay returned %v", err)
	}
	request.Confirmed = true
	request.HoldoutTaskIDs[1] = "foreign"
	request.ExpectedRevisions["foreign"] = request.ExpectedRevisions["holdout-b"]
	delete(request.ExpectedRevisions, "holdout-b")
	if _, err := h.ReplayWeekly(ctx, request); !errors.Is(err, ErrReplaySample) {
		t.Fatalf("cross-project replay returned %v", err)
	}
	request.HoldoutTaskIDs[1] = "other-customer"
	request.ExpectedRevisions["other-customer"] = 1
	delete(request.ExpectedRevisions, "foreign")
	if _, err := h.ReplayWeekly(ctx, request); !errors.Is(err, ErrReplaySample) {
		t.Fatalf("mixed customer replay returned %v", err)
	}
	request.HoldoutTaskIDs[1] = "holdout-b"
	delete(request.ExpectedRevisions, "other-customer")
	request.ExpectedRevisions["holdout-b"] = 2
	if _, err := h.ReplayWeekly(ctx, request); !errors.Is(err, ErrReplaySample) {
		t.Fatalf("stale consent returned %v", err)
	}
	request.ExpectedRevisions["holdout-b"] = 1
	record, err := h.ReplayWeekly(ctx, request)
	if err != nil || record.Decision != ReplayEligible || record.Selected != learning.WeeklyComposite || len(record.Variants) != 4 {
		t.Fatalf("bounded paired replay returned %+v %v", record, err)
	}
	for _, variant := range record.Variants {
		if len(variant.Checks) != 6 {
			t.Fatalf("missing executions for %s: %+v", variant.Name, variant.Checks)
		}
		for _, check := range variant.Checks {
			if check.ExecutionRef == "" || check.VerificationRef == "" || check.ExecutionRef == check.VerificationRef {
				t.Fatalf("execution and verification references not separate: %+v", check)
			}
		}
	}
	body, err := json.Marshal(record)
	if err != nil || strings.Contains(string(body), "sensitive-prose") || strings.Contains(string(body), "example.invalid") {
		t.Fatalf("unsafe replay report %s %v", body, err)
	}
	if _, err := h.SetWeeklyTrial(ctx, "project-b", record.ID, true, true); !errors.Is(err, ErrReplayTransition) {
		t.Fatalf("cross-project activation returned %v", err)
	}
	active, err := h.SetWeeklyTrial(ctx, "project-a", record.ID, true, true)
	if err != nil || active.State != ReplayProvisional {
		t.Fatalf("trial state %+v %v", active, err)
	}
	task := core.Task{ID: "future", ProjectID: "project-a", Scope: "project:project-a", Kind: core.TaskKindWeeklyReport,
		Revision: 1, CreatedAt: time.Now().UTC().Add(time.Second)}
	artifact := core.Artifact{ID: "future-artifact", TaskID: task.ID, Scope: task.Scope}
	in := scheduler.BlindReviewInput{Task: task, Artifact: artifact, EvidenceAsOf: cutoff, Grant: core.ContextGrant{RunID: "future-run"},
		RawCommits: []string{structuredChange("project-a", task.ID, cutoff)}}
	observation := core.Evidence{ArtifactID: artifact.ID, Verdict: "warn", IndependentReview: true}
	if err := scheduler.ApplyWeeklyEvolutionTrial(ctx, db, in, &observation); err != nil || len(observation.Observations) != 2 || observation.Verdict != "warn" {
		t.Fatalf("live trial failed or changed verdict: %+v %v", observation, err)
	}
	if rolled, err := h.SetWeeklyTrial(ctx, "project-a", record.ID, false, true); err != nil || rolled.State != ReplayRolledBack {
		t.Fatalf("rollback %+v %v", rolled, err)
	}
	observation.Observations = nil
	if err := scheduler.ApplyWeeklyEvolutionTrial(ctx, db, in, &observation); err != nil || len(observation.Observations) != 0 {
		t.Fatalf("rolled back program emitted diagnostics: %+v %v", observation, err)
	}
	second, err := h.ReplayWeekly(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := learning.New(db).ForgetExecutionSource(ctx, "project-a", "change-holdout-a"); err != nil {
		t.Fatal(err)
	}
	view, err := h.Evolution(ctx, "project-a")
	item, getErr := db.GetWaitingItem(ctx, "evolution-"+second.ID)
	if err != nil || getErr != nil || len(view.Replays) != 0 || item != nil {
		t.Fatalf("source withdrawal left replay or queue entries: %+v %+v %v %v", view, item, err, getErr)
	}
	if _, err := h.ReplayWeekly(ctx, request); !errors.Is(err, scheduler.ErrWeeklyReplaySource) {
		t.Fatalf("forgotten source reentered replay: %v", err)
	}
}

func TestEvolutionPairedGateRetainsBaselineOnEquivalentAndRegression(t *testing.T) {
	baseline := ReplayVariant{Checks: []ReplayCheck{
		{CaseID: "proposal", Round: 1, Defects: []string{"missing"}}, {CaseID: "proposal", Round: 2, Defects: []string{"missing"}},
		{CaseID: "holdout-a", Round: 1, Holdout: true, Defects: []string{"missing"}}, {CaseID: "holdout-a", Round: 2, Holdout: true, Defects: []string{"missing"}},
		{CaseID: "holdout-b", Round: 1, Holdout: true, Defects: []string{"missing"}}, {CaseID: "holdout-b", Round: 2, Holdout: true, Defects: []string{"missing"}},
	}}
	if effect := pairedEffect(baseline, baseline); effect != 0 {
		t.Fatalf("identical outputs gained %d", effect)
	}
	changed := ReplayVariant{Checks: append([]ReplayCheck(nil), baseline.Checks...)}
	for i := range changed.Checks {
		changed.Checks[i].Defects = nil
	}
	if effect := pairedEffect(baseline, changed); effect != 6 {
		t.Fatalf("independent paired improvement was %d", effect)
	}
	changed.Checks[5].CriticalFailures = []string{"unsupported_release"}
	if effect := pairedEffect(baseline, changed); effect != 0 {
		t.Fatalf("critical holdout regression gained %d", effect)
	}
	changed.Checks[5].CriticalFailures = nil
	changed.Checks[5].Defects = []string{"new_defect"}
	if effect := pairedEffect(baseline, changed); effect != 0 {
		t.Fatalf("new ordinary holdout defect gained %d", effect)
	}
	changed.Checks[5].Defects = baseline.Checks[5].Defects
	if effect := pairedEffect(baseline, changed); effect != 0 {
		t.Fatalf("unrepeated holdout effect gained %d", effect)
	}
}

func saveReplayFixture(t *testing.T, ctx context.Context, db *store.Store, id, project, customer string, cutoff time.Time) {
	t.Helper()
	ref := "run-" + id
	task := core.Task{ID: id, ProjectID: project, Scope: "project:" + project, Kind: core.TaskKindWeeklyReport,
		Title: "Historical task", Goal: "Review the week's structured changes", Revision: 1, Status: core.TaskStatusWaitingUser,
		ActiveRunID: ref, CreatedAt: cutoff, Metadata: map[string]any{"customer_id": customer}}
	artifact := core.Artifact{ID: "artifact-" + id, TaskID: id, RunID: ref, Scope: task.Scope, Version: 1,
		Kind: "markdown_draft", Content: "# Report\n\n- 已上线"}
	artifact.ContentSHA256 = learning.ExecutionDigest([]byte(artifact.Content))
	grant := core.ContextGrant{RunID: ref, Role: "reviewer", HideAuthorClaims: true}
	commits := []string{structuredChange(project, id, cutoff)}
	evidence, _, err := scheduler.RunBlindVerification(scheduler.BlindReviewInput{Task: task, Artifact: artifact, Grant: grant,
		RawCommits: commits, EvidenceAsOf: cutoff})
	if err != nil || !actionableReplayFinding(evidence) {
		t.Fatalf("fixture failed to exercise independent verifier: %+v %v", evidence, err)
	}
	steps := []func() error{
		func() error { return db.UpsertTask(ctx, task) },
		func() error {
			return db.UpsertRun(ctx, core.Run{ID: ref, TaskID: id, TaskRevision: 1, EngineID: "local-deterministic", Status: task.Status})
		},
		func() error { return db.UpsertArtifact(ctx, artifact) },
		func() error { return db.InsertEvidence(ctx, evidence) },
		func() error {
			return db.InsertWeeklyReviewInputs(ctx, artifact.ID, store.WeeklyReviewInputs{Scope: task.Scope, Goal: &task.Goal,
				TaskRevision: 1, AsOf: cutoff, RawCommits: commits, Intent: &store.WeeklyIntentSnapshot{ProjectID: project, CustomerID: customer}})
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
}

func structuredChange(project, id string, cutoff time.Time) string {
	return fmt.Sprintf(`{"source_id":"change-%s","project_id":"%s","version":"v-%s","merged_at":"%s","summary":"sensitive-prose","checks":[{"source_id":"check-%s","name":"CI","conclusion":"success","source_url":"https://example.invalid/check/%s","sha":"v-%s"}]}`,
		id, project, id, cutoff.Add(-time.Hour).Format(time.RFC3339), id, id, id)
}
