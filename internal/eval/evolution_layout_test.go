package eval

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestEvolutionLayoutTrialChangesFutureDraftAndRollsBack(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	const project, customer = "project-a", "client-a"
	mem := memory.New(db)
	ranker := learning.New(db)
	skillSet := skills.NewRegistry(db, ranker)
	if err := skillSet.SeedBuiltins(ctx); err != nil {
		t.Fatal(err)
	}
	gov := governor.New(governor.DefaultConfig())
	router := routing.NewRouter(gov, ranker, runtime.NewLocalDeterministicAdapter("local-deterministic"))
	sc := scheduler.New(db, mem, skillSet, ranker, gov, router)
	h := NewHarness(db)
	cutoff := time.Now().UTC().AddDate(0, 0, -14)
	ids := []string{"dev-a", "dev-b", "hold-a", "hold-b"}
	var corrections []string
	for i, id := range ids {
		task, artifact := saveLayoutHistory(t, db, id, project, customer, cutoff.AddDate(0, 0, -14*i))
		episode, _, _, err := mem.RecordUserCorrection(ctx, id, task.Scope, "风险前置。原始文字不可发送", artifact.ID, "task:"+id, false, "")
		if err != nil {
			t.Fatal(err)
		}
		corrections = append(corrections, episode.ID)
	}
	makeTask := func(goal, client string) core.Task {
		t.Helper()
		task, err := sc.CreateTask(ctx, core.Task{Title: "周报", Goal: goal, Kind: core.TaskKindWeeklyReport, ProjectID: project,
			Scope: "project:" + project, Metadata: map[string]any{"customer_id": client}})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	run := func(task core.Task, want string) scheduler.RunResult {
		t.Helper()
		now := time.Now().UTC()
		result, err := sc.RunTask(ctx, task.ID, scheduler.RunOptions{RawCommits: []string{structuredChange(project, task.ID, now)}})
		if err != nil {
			t.Fatal(err)
		}
		if layout := scheduler.WeeklyReplayLayout(result.Artifact.Content); layout != want || (result.Evidence.Verdict != "pass" && result.Evidence.Verdict != "warn") || len(result.Evidence.Findings) != 0 ||
			result.Evidence.ArtifactContentSHA256 != result.Artifact.ContentSHA256 || !result.Evidence.IndependentReview {
			t.Fatalf("run %s layout %s, want %s, evidence %+v, artifact %q", task.ID, layout, want, result.Evidence, result.Artifact.Content)
		}
		return result
	}
	old := makeTask("整理本周周报", customer)
	request := ReplayRequest{ProjectID: project, DevelopmentTaskIDs: ids[:1], HoldoutTaskIDs: ids[2:], Confirmed: true,
		ExpectedRevisions: map[string]int{"dev-a": 1, "hold-a": 1, "hold-b": 1}}
	if _, _, err := h.PrepareWeeklyProposal(ctx, request); !errors.Is(err, ErrReplaySample) {
		t.Fatalf("single correction admitted: %v", err)
	}
	request.DevelopmentTaskIDs = ids[:2]
	request.ExpectedRevisions["dev-b"] = 1
	counts, _, err := h.PrepareWeeklyProposal(ctx, request)
	if err != nil || counts.CorrectionCases != 2 || counts.RiskFirstCorrectionCases != 2 || counts.VerificationCases != 0 || counts.ReworkCases != 0 {
		t.Fatalf("correction evidence = %+v, %v", counts, err)
	}
	request.ProposalToken = "fixture-permit"
	proposals, err := learning.ParseEvolutionProposals(`{"general":{"type":"no_change","operation":"keep_baseline"},"domain":{"type":"skill_revision","operation":"risk_first"}}`)
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(_, _ string) ([]learning.EvolutionProposal, error) { return proposals, nil }
	batch, err := h.readReplayInputs(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	batch.inputs[len(batch.inputs)-1].correctedLayout = scheduler.WeeklyChangesFirst
	vetoed, err := runWeeklyPairs(ctx, batch.inputs, proposals)
	if err != nil || vetoed.Decision != ReplayKeepBaseline {
		t.Fatalf("layout regression on one held-out week remained eligible: %+v, %v", vetoed, err)
	}
	replay, err := h.ReplayWeeklyWithProposals(ctx, request, resolve)
	if err != nil || replay.Decision != ReplayEligible || replay.Selected != learning.WeeklyDomain {
		t.Fatalf("layout replay got %+v, %v", replay, err)
	}
	if _, err := h.SetWeeklyTrial(ctx, project, replay.ID, true, true); err != nil {
		t.Fatal(err)
	}
	run(old, scheduler.WeeklyChangesFirst)
	run(makeTask("整理本周周报", "client-b"), scheduler.WeeklyChangesFirst)
	run(makeTask("整理本周周报，先列变更", customer), scheduler.WeeklyChangesFirst)
	eligible := makeTask("整理本周周报", customer)
	out := run(eligible, scheduler.WeeklyRisksFirst)
	journal, err := ranker.ExecutionEvents(ctx, project, eligible.ID)
	if err != nil {
		t.Fatal(err)
	}
	var changed bool
	for _, event := range journal {
		if event.StepID == "weekly-evolution-layout" && event.SkillID == replay.ID && event.OutputDigest == out.Artifact.ContentSHA256 && event.InputDigest != event.OutputDigest {
			changed = true
		}
	}
	if !changed {
		t.Fatalf("proposal use had no exact execution attribution: %+v", journal)
	}
	if _, err := h.SetWeeklyTrial(ctx, project, replay.ID, false, true); err != nil {
		t.Fatal(err)
	}
	run(makeTask("整理本周周报", customer), scheduler.WeeklyChangesFirst)
	replacement, err := h.ReplayWeeklyWithProposals(ctx, request, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetWeeklyTrial(ctx, project, replacement.ID, true, true); err != nil {
		t.Fatal(err)
	}
	if err := mem.Forget(ctx, corrections[0], "用户撤销"); err != nil {
		t.Fatal(err)
	}
	run(makeTask("整理本周周报", customer), scheduler.WeeklyChangesFirst)
	if _, _, err := h.PrepareWeeklyProposal(ctx, request); !errors.Is(err, ErrReplaySample) {
		t.Fatalf("forgotten correction still admitted: %v", err)
	}
	view, err := h.Evolution(ctx, project)
	if err != nil || len(view.Replays) != 0 {
		t.Fatalf("forgotten correction retained derivative replay: %+v, %v", view.Replays, err)
	}
}

func saveLayoutHistory(t *testing.T, db *store.Store, id, project, customer string, cutoff time.Time) (core.Task, core.Artifact) {
	t.Helper()
	ctx := t.Context()
	task := core.Task{ID: id, ProjectID: project, Scope: "project:" + project, Kind: core.TaskKindWeeklyReport,
		Title: "历史周报", Goal: "整理本周周报", Revision: 1, Status: core.TaskStatusCompleted,
		ActiveRunID: "run-" + id, CreatedAt: cutoff, Metadata: map[string]any{"customer_id": customer}}
	content := fmt.Sprintf("# 历史周报\n\n## 本周变更\n\n- change-%s · 合并提交检查：CI，结论 success（来源：[check-%s](https://example.invalid/check/%s)）\n\n## 风险与待确认\n\n- sensitive-prose（已合并，待确认上线｜来源：change-%s）\n", id, id, id, id)
	artifact := core.Artifact{ID: "artifact-" + id, TaskID: id, RunID: task.ActiveRunID, Scope: task.Scope, Version: 1,
		Kind: "markdown_draft", Title: "周报草稿", Content: content, Sources: []string{"change-" + id, "check-" + id}}
	artifact.ContentSHA256 = learning.ExecutionDigest([]byte(artifact.Content))
	commit := structuredChange(project, id, cutoff)
	intent := store.WeeklyIntentSnapshot{ProjectID: project, CustomerID: customer, OrderSource: "local_default"}
	grant := core.ContextGrant{RunID: task.ActiveRunID, Role: "reviewer", HideAuthorClaims: true}
	evidence, _, err := scheduler.RunBlindVerification(scheduler.BlindReviewInput{Task: task, Artifact: artifact, Grant: grant,
		RawCommits: []string{commit}, EvidenceAsOf: cutoff})
	if err != nil || actionableReplayFinding(evidence) {
		t.Fatalf("unexpected actionable finding: %+v, %v", evidence, err)
	}
	steps := []func() error{
		func() error { return db.UpsertTask(ctx, task) },
		func() error {
			return db.UpsertRun(ctx, core.Run{ID: task.ActiveRunID, TaskID: id, TaskRevision: 1, EngineID: "local-deterministic", Status: task.Status})
		},
		func() error { return db.UpsertArtifact(ctx, artifact) },
		func() error { return db.InsertEvidence(ctx, evidence) },
		func() error {
			return db.InsertWeeklyReviewInputs(ctx, artifact.ID, store.WeeklyReviewInputs{Scope: task.Scope, Goal: &task.Goal,
				TaskRevision: 1, AsOf: cutoff, RawCommits: []string{commit}, Intent: &intent})
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	return task, artifact
}
