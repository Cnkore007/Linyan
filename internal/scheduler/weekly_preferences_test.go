package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestConfirmedWeeklyRuleWithNoisyRecallRestartAndExecutorSwitch(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "rules.sqlite")
	open := func() (*Scheduler, *store.Store, *memory.Service) {
		t.Helper()
		st, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		mem := memory.New(st)
		ranker := learning.New(st)
		skillSet := skills.NewRegistry(st, ranker)
		if err := skillSet.SeedBuiltins(ctx); err != nil {
			t.Fatal(err)
		}
		gov := governor.New(governor.DefaultConfig())
		router := routing.NewRouter(gov, ranker, runtime.NewLocalDeterministicAdapter("local-deterministic"), runtime.NewAltLocalAdapter())
		return New(st, mem, skillSet, ranker, gov, router), st, mem
	}

	sc, st, mem := open()
	a := createWeeklyRuleTestTask(t, sc, "project:client-a", "整理本周周报")
	b := createWeeklyRuleTestTask(t, sc, "project:client-b", "整理本周周报")
	initial := runWeeklyRuleTestTask(t, sc, a.ID, RunOptions{PreferredEngineID: "local-deterministic"})
	_, rule, _, err := mem.RecordUserCorrection(ctx, a.ID, a.Scope, "把风险移到前面", initial.Artifact.ID, "task:"+a.ID, true, "整理本周周报，风险前置")
	if err != nil || rule == nil {
		t.Fatalf("record explicit rule: %v, %+v", err, rule)
	}
	for index := range 100 {
		if _, err := mem.AddNode(ctx, core.MemoryNode{
			Kind: core.MemoryEpisodic, Scope: a.Scope, Title: "客户周报", Confirmed: true,
			Text: fmt.Sprintf("整理本周周报，历史记录 %d", index),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := mem.AddNode(ctx, core.MemoryNode{
		Kind: core.MemorySemantic, Scope: b.Scope, Title: "客户周报资料", Confirmed: true,
		Text: "整理本周周报，历史记录提及风险前置",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	sc, st, mem = open()
	defer st.Close()
	for index := range 20 {
		result := runWeeklyRuleTestTask(t, sc, a.ID, RunOptions{PreferredEngineID: "local-template-v2"})
		if result.Run.ExecutorID != "local-template-v2" || !weeklyRiskIsFirst(t, result.Artifact.Content) ||
			len(result.Recalled.Rules) != 1 || result.Recalled.Rules[0].ID != rule.ID ||
			len(result.Recalled.Episodic) != 20 || len(result.Recalled.Semantic) != 0 ||
			!slices.Contains(result.Artifact.Sources, "memory:"+rule.ID) {
			t.Fatalf("attempt %d lost scoped rule, provenance or executor selection: %+v", index+1, result)
		}
	}
	resultB := runWeeklyRuleTestTask(t, sc, b.ID, RunOptions{})
	if weeklyRiskIsFirst(t, resultB.Artifact.Content) || len(resultB.Recalled.Rules) != 0 {
		t.Fatalf("client B applied a rule from ordinary recall or client A: %+v", resultB)
	}
	if err := mem.Forget(ctx, rule.ID, "用户撤销"); err != nil {
		t.Fatal(err)
	}
	resultA := runWeeklyRuleTestTask(t, sc, a.ID, RunOptions{})
	if weeklyRiskIsFirst(t, resultA.Artifact.Content) || len(resultA.Recalled.Rules) != 0 || slices.Contains(resultA.Artifact.Sources, "memory:"+rule.ID) {
		t.Fatalf("withdrawn rule affected later report: %+v", resultA)
	}
}

func TestWeeklyTemplateUsesExactAdoptedVersion(t *testing.T) {
	sc, st, mem := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()

	previous := createWeeklyRuleTestTask(t, sc, "project:client-a", "整理本周周报，先列风险")
	draft := runWeeklyRuleTestTask(t, sc, previous.ID, RunOptions{HasTemplate: true})
	if !weeklyRiskIsFirst(t, draft.Artifact.Content) || !strings.Contains(draft.Artifact.Content, "未找到该客户上期已采纳终稿") {
		t.Fatalf("expected task order and generic template before adoption: %s", draft.Artifact.Content)
	}
	if _, err := mem.AdoptArtifact(ctx, previous.ID, draft.Artifact.ID, previous.Revision, draft.Artifact.Version+1); !errors.Is(err, memory.ErrAdoptionConflict) {
		t.Fatalf("stale artifact version was accepted: %v", err)
	}
	if _, err := mem.AdoptArtifact(ctx, previous.ID, draft.Artifact.ID, previous.Revision+1, draft.Artifact.Version); !errors.Is(err, memory.ErrAdoptionConflict) {
		t.Fatalf("stale task revision was accepted: %v", err)
	}
	for range 2 {
		pin, err := mem.AdoptArtifact(ctx, previous.ID, draft.Artifact.ID, previous.Revision, draft.Artifact.Version)
		if err != nil || !memory.VerifyPin(pin, draft.Artifact) {
			t.Fatalf("adoption did not bind selected content: %+v, %v", pin, err)
		}
	}
	edited, err := st.ApplyDraftEdits(ctx, previous.ID, previous.Revision, []store.DraftEdit{{
		ArtifactID: draft.Artifact.ID, ExpectedVersion: draft.Artifact.Version,
		Content: "# 修改后的草稿\n\n## 本周变更\n\n## 风险与待确认\n",
	}}, "")
	if err != nil || len(edited) != 1 {
		t.Fatalf("could not edit the original draft after adoption: %+v, %v", edited, err)
	}
	mutated := edited[0]
	history, err := st.GetDraftHistory(ctx, previous.ID, draft.Artifact.ID)
	if err != nil || len(history.Versions) != 2 || history.Versions[1].Content != draft.Artifact.Content {
		t.Fatalf("the adopted version is missing from draft history: %+v, %v", history, err)
	}

	detail, err := sc.GetTaskDetail(ctx, previous.ID)
	if err != nil || len(detail.Adoptions) != 1 || !memory.VerifyPin(detail.Adoptions[0], draft.Artifact) || memory.VerifyPin(detail.Adoptions[0], mutated) {
		t.Fatalf("later edits changed the adopted snapshot: %+v, %v", detail, err)
	}

	next := createWeeklyRuleTestTask(t, sc, previous.Scope, "整理下一周周报")
	result := runWeeklyRuleTestTask(t, sc, next.ID, RunOptions{})
	if !weeklyRiskIsFirst(t, result.Artifact.Content) || !slices.Contains(result.Artifact.Sources, detail.Adoptions[0].Reference()) {
		t.Fatalf("next report did not reuse the adopted version: %+v", result.Artifact)
	}
	other := createWeeklyRuleTestTask(t, sc, "project:client-b", "整理下一周周报")
	if result := runWeeklyRuleTestTask(t, sc, other.ID, RunOptions{HasTemplate: true}); weeklyRiskIsFirst(t, result.Artifact.Content) || slices.Contains(result.Artifact.Sources, detail.Adoptions[0].Reference()) {
		t.Fatalf("adoption crossed projects: %+v", result.Artifact)
	}
}

func createWeeklyRuleTestTask(t *testing.T, sc *Scheduler, scope, goal string) core.Task {
	t.Helper()
	task, err := sc.CreateTask(context.Background(), core.Task{
		Title: "客户周报", Goal: goal, Kind: core.TaskKindWeeklyReport, Scope: scope, LocalOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func runWeeklyRuleTestTask(t *testing.T, sc *Scheduler, taskID string, options RunOptions) RunResult {
	t.Helper()
	result, err := sc.RunTask(context.Background(), taskID, options)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func weeklyRiskIsFirst(t *testing.T, content string) bool {
	t.Helper()
	risk := strings.Index(content, "## 风险与待确认")
	changes := strings.Index(content, "## 本周变更")
	if risk < 0 || changes < 0 {
		t.Fatalf("weekly report sections missing: %s", content)
	}
	return risk < changes
}

func TestWeeklyRuleScopePriorityAndConflicts(t *testing.T) {
	sc, st, mem := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	task := createWeeklyRuleTestTask(t, sc, "project:client-a", "整理本周周报")
	for _, rule := range []struct{ scope, text string }{
		{"personal", "风险前置"},
		{task.Scope, "不要先列风险，先列变更"},
	} {
		if _, _, _, err := mem.RecordUserCorrection(ctx, task.ID, rule.scope, rule.text, "", "test", true, rule.text); err != nil {
			t.Fatal(err)
		}
	}
	if result := runWeeklyRuleTestTask(t, sc, task.ID, RunOptions{}); weeklyRiskIsFirst(t, result.Artifact.Content) || result.Waiting != nil {
		t.Fatalf("personal rule overrode the project preference: %+v", result)
	}
	if _, _, _, err := mem.RecordUserCorrection(ctx, task.ID, task.Scope, "风险前置", "", "test", true, "风险前置"); err != nil {
		t.Fatal(err)
	}
	if result := runWeeklyRuleTestTask(t, sc, task.ID, RunOptions{}); result.Waiting == nil || result.Waiting.Kind != "conflicting_preference" {
		t.Fatalf("contradictory project rules did not ask for a decision: %+v", result)
	}
	explicit := createWeeklyRuleTestTask(t, sc, task.Scope, "整理周报，先写风险，再列变更")
	if result := runWeeklyRuleTestTask(t, sc, explicit.ID, RunOptions{}); !weeklyRiskIsFirst(t, result.Artifact.Content) || result.Waiting != nil {
		t.Fatalf("current explicit request was superseded by a remembered preference: %+v", result)
	}
}

func TestVerifiedInitialAdoptionRewardsExecutorOnce(t *testing.T) {
	sc, st, mem := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	const engine = "local-template-v2"
	create := func(scope string) core.Task {
		t.Helper()
		task, err := sc.CreateTask(ctx, core.Task{Title: "费用明细", Scope: scope, Kind: core.TaskKindExpenseAudit, LocalOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	options := RunOptions{PreferredEngineID: engine, ExpenseItems: []ExpenseItem{{Category: "差旅", Label: "高铁", Cents: 10050, HasProof: true}}}
	initial := create("personal")
	verified := runWeeklyRuleTestTask(t, sc, initial.ID, options)
	if verified.Evidence.Verdict != "pass" || verified.Run.ExecutorID != engine {
		t.Fatalf("test requires verified engine output: %+v", verified)
	}
	for range 2 {
		if _, err := mem.AdoptArtifact(ctx, initial.ID, verified.Artifact.ID, initial.Revision, verified.Artifact.Version); err != nil {
			t.Fatal(err)
		}
	}
	ranker := learning.New(st)
	checkBoost := func(scope string, kind core.TaskKind, want float64) {
		t.Helper()
		if boost, err := ranker.CandidateOverrideBoost(ctx, scope, string(kind), engine); err != nil || boost != want {
			t.Fatalf("feedback for %s/%s = %v, want %v, err %v", scope, kind, boost, want, err)
		}
	}
	checkBoost(initial.Scope, initial.Kind, 1)
	checkBoost("project:b", initial.Kind, 0)
	checkBoost(initial.Scope, core.TaskKindWeeklyReport, 0)
	preferred := create(initial.Scope)
	if result := runWeeklyRuleTestTask(t, sc, preferred.ID, RunOptions{ExpenseItems: options.ExpenseItems}); result.Run.ExecutorID != engine {
		t.Fatalf("routing did not favor the adopted executor: %+v", result.Plan)
	}

	edited := create("project:b")
	verified = runWeeklyRuleTestTask(t, sc, edited.ID, options)
	artifacts, err := st.ApplyDraftEdits(ctx, edited.ID, edited.Revision, []store.DraftEdit{{
		ArtifactID: verified.Artifact.ID, ExpectedVersion: verified.Artifact.Version, Content: "修改后的核算表",
	}}, "")
	if err != nil || len(artifacts) != 1 {
		t.Fatalf("could not edit verified draft: %+v, %v", artifacts, err)
	}
	if _, err := mem.AdoptArtifact(ctx, edited.ID, artifacts[0].ID, edited.Revision, artifacts[0].Version); err != nil {
		t.Fatal(err)
	}
	checkBoost(edited.Scope, edited.Kind, 0)

	warned := createWeeklyRuleTestTask(t, sc, "project:c", "整理周报")
	draft := runWeeklyRuleTestTask(t, sc, warned.ID, RunOptions{PreferredEngineID: engine})
	if draft.Evidence.Verdict == "pass" {
		t.Fatalf("expected an unverified generic-template draft: %+v", draft.Evidence)
	}
	if _, err := mem.AdoptArtifact(ctx, warned.ID, draft.Artifact.ID, warned.Revision, draft.Artifact.Version); err != nil {
		t.Fatal(err)
	}
	checkBoost(warned.Scope, warned.Kind, 0)

	later := runWeeklyRuleTestTask(t, sc, edited.ID, options)
	if _, err := mem.AdoptArtifact(ctx, edited.ID, later.Artifact.ID, edited.Revision, later.Artifact.Version); err != nil {
		t.Fatal(err)
	}
	checkBoost(edited.Scope, edited.Kind, 0)

	nodes, err := st.ListMemoryNodes(ctx, initial.Scope)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("expected a single adoption memory: %+v, %v", nodes, err)
	}
	if err := mem.Forget(ctx, nodes[0].ID, "user request"); err != nil {
		t.Fatal(err)
	}
	checkBoost(initial.Scope, initial.Kind, 0)
}
