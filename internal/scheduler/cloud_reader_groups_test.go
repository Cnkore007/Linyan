package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

func groupedReaderTestPlan() executionGraph {
	graph := defaultExecutionGraph("")
	first, second := graph.step(roleReader), graph.step(roleReader)
	first.ID, first.SourceIndexes = "read-first", []int{1}
	second.ID, second.SourceIndexes = "read-second", []int{2}
	writer, verifier := graph.step(roleWriter), graph.step(roleVerifier)
	writer.DependsOn = []string{first.ID, second.ID}
	verifier.DependsOn = []string{first.ID, second.ID, writer.ID}
	graph.Steps = []executionStep{first, second, writer, verifier}
	return graph
}

func TestWeeklyReaderGroupPlanBoundaries(t *testing.T) {
	cases := []struct {
		name string
		edit func(*executionGraph)
	}{
		{"overlapping roots", func(g *executionGraph) { g.Steps[1].SourceIndexes = []int{1, 2} }},
		{"missing roots", func(g *executionGraph) { g.Steps[1].SourceIndexes = nil }},
		{"unselected root", func(g *executionGraph) { g.Steps[1].SourceIndexes = []int{3} }},
		{"duplicate ID", func(g *executionGraph) { g.Steps[1].ID = g.Steps[0].ID }},
		{"reader cycle", func(g *executionGraph) { g.Steps[0].DependsOn = []string{"draft"} }},
		{"writer omits reader", func(g *executionGraph) { g.Steps[2].DependsOn = []string{"read-first"} }},
		{"verifier omits reader", func(g *executionGraph) { g.Steps[3].DependsOn = []string{"read-first", "draft"} }},
		{"reader adds tool", func(g *executionGraph) { g.Steps[0].Capabilities = []string{"read_local", "send_email"} }},
		{"writer claims root", func(g *executionGraph) { g.Steps[2].SourceIndexes = []int{1} }},
		{"reader has no acceptance", func(g *executionGraph) { g.Steps[0].Accept = "" }},
	}
	encode := func(t *testing.T, graph executionGraph) string {
		t.Helper()
		value, err := json.Marshal(graph)
		if err != nil {
			t.Fatal(err)
		}
		return string(value)
	}
	input := encode(t, groupedReaderTestPlan())
	if _, err := parseExecutionGraph(input, nil, 2); err != nil {
		t.Fatalf("legal parallel plan was rejected: %v", err)
	}
	if _, err := parseExecutionGraph(input, nil, 0); !errors.Is(err, errInvalidExecutionGraph) {
		t.Fatalf("plan without weekly selected sources got %v", err)
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			graph := groupedReaderTestPlan()
			test.edit(&graph)
			if _, err := parseExecutionGraph(encode(t, graph), nil, 2); !errors.Is(err, errInvalidExecutionGraph) {
				t.Fatalf("invalid plan got %v", err)
			}
		})
	}
}

func TestCloudWeeklyGroupedReadersBindAndVerifySelectedEvidence(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture")}
	sc.router.SetConfiguredModel(adapter)
	roots := make([]localsource.Selection, 0, 2)
	path := func(index int) string { return filepath.Join(roots[index].Path, "pr.linyan-change.json") }
	bodies := make([][]byte, 0, 2)
	for i, id := range []string{"first", "second"} {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, localsource.Selection{Kind: "folder", Path: root})
		raw, err := json.Marshal(weeklyChange{SourceID: "pr-" + id, ProjectID: "example",
			Version: "merge-" + id, MergedAt: time.Now().UTC().Add(-time.Hour), Summary: "change " + id})
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, raw)
		if err := os.WriteFile(path(i), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	task, err := sc.CreateCloudWeeklyTask(ctx, core.Task{Title: "项目周报", Goal: "风险放最前面，先给我看，别发。",
		Scope: "project:example", Kind: core.TaskKindWeeklyReport, BudgetCapCents: 36}, roots)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 36, externalPlanning)
	if err != nil || !strings.Contains(plan.Prompt, "本机已选来源数：2") ||
		strings.Contains(plan.Prompt, "change first") || strings.Contains(plan.Prompt, roots[0].Path) {
		t.Fatalf("unexpected planning preview: %+v, %v", plan, err)
	}
	rawGraph, err := json.Marshal(groupedReaderTestPlan())
	if err != nil {
		t.Fatal(err)
	}
	adapter.resultText = string(rawGraph)
	opts := RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: plan.ApprovalToken, ExternalStep: externalPlanning, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 36}
	if _, err := sc.RunTask(ctx, task.ID, opts); err != nil {
		t.Fatal(err)
	}
	previewDraft := func() ExternalApprovalPreview {
		t.Helper()
		preview, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 36, externalDraft)
		if err != nil {
			t.Fatal(err)
		}
		return preview
	}
	draft := previewDraft()
	opts.ExternalStep, opts.ExternalApprovalToken = externalDraft, draft.ApprovalToken
	for i := range roots {
		if err := os.WriteFile(path(i), bodies[1-i], 0600); err != nil {
			t.Fatal(err)
		}
	}
	// The report rows are unchanged, but the two explicitly approved reader inputs moved.
	if _, err := sc.RunTask(ctx, task.ID, opts); !errors.Is(err, errExternalApproval) || adapter.calls.Load() != 1 {
		t.Fatalf("changed reader grouping reached the provider: %v", err)
	}
	fresh := previewDraft()
	if draft.Prompt != fresh.Prompt {
		t.Fatal("reader grouping changed canonical writer evidence")
	}
	for _, field := range fresh.Fields {
		if field.Name == "evidence_layout" {
			adapter.resultText = field.Value
		}
	}
	opts.ExternalApprovalToken = fresh.ApprovalToken
	result, err := sc.RunTask(ctx, task.ID, opts)
	if err != nil || !cloudWeeklyDraftVerified(result.Evidence) || !strings.Contains(result.Artifact.Content, "change first") ||
		!strings.Contains(result.Artifact.Content, "change second") || adapter.calls.Load() != 2 {
		t.Fatalf("writer did not use both reader groups: %+v, %v", result, err)
	}
	status, err := sc.ExecutionGraphStatus(ctx, task.ID)
	if err != nil || len(status.Steps) != 5 || !slices.Equal(status.Steps[1].SourceIndexes, []int{1}) ||
		!slices.Equal(status.Steps[2].SourceIndexes, []int{2}) || !slices.Equal(status.Steps[3].DependsOn, []string{"read-first", "read-second"}) {
		t.Fatalf("unexpected grouped graph status: %+v, %v", status, err)
	}
	for _, step := range status.Steps {
		if step.Status != "completed" {
			t.Fatalf("step %s never completed: %+v", step.ID, step)
		}
	}
	record, _, _, err := readExecutionGraph(ctx, st, task)
	if err != nil || record == nil {
		t.Fatalf("missing graph: %v", err)
	}
	checkpoints, err := st.ExecutionCheckpoints(ctx, *record, result.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	readerDigests := make(map[string]bool)
	for _, checkpoint := range checkpoints {
		if checkpoint.Role == roleReader {
			readerDigests[checkpoint.OutputDigest] = true
		}
	}
	if len(readerDigests) != 2 || readerDigests[""] {
		t.Fatalf("expected separate reader result checkpoints, got %v", readerDigests)
	}
}

func TestCloudWeeklyPlanKeepsMissingEvidence(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(defaultExecutionGraph(""))
	if err != nil {
		t.Fatal(err)
	}
	adapter := &externalDispatchFixture{LocalDeterministicAdapter: runtime.NewLocalDeterministicAdapter("fixture"), resultText: string(input)}
	sc.router.SetConfiguredModel(adapter)
	task, err := sc.CreateCloudWeeklyTask(ctx, core.Task{Title: "项目周报", Scope: "project:example", Kind: core.TaskKindWeeklyReport,
		BudgetCapCents: 36}, []localsource.Selection{{Kind: "folder", Path: root}})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 36, externalPlanning)
	if err != nil {
		t.Fatal(err)
	}
	result, err := sc.RunTask(ctx, task.ID, RunOptions{PreferredEngineID: runtime.ConfiguredExternalID, ExpectedModelSettingsRevision: "approved-fixture",
		ExternalApprovalToken: preview.ApprovalToken, ExternalStep: externalPlanning, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 36})
	if err != nil || result.Task.Status != core.TaskStatusWaitingUser {
		t.Fatalf("empty evidence did not produce a waiting item: %+v, %v", result, err)
	}
	status, err := sc.ExecutionGraphStatus(ctx, task.ID)
	if err != nil || status.Status != "missing_inputs" || !slices.Contains(status.MissingInputs, missingInputLabels["evidence"]) {
		t.Fatalf("missing input was not retained: %+v, %v", status, err)
	}
	if _, err := sc.PreviewExternalStep(ctx, task.ID, "approved-fixture", 36, externalDraft); err == nil || adapter.calls.Load() != 1 {
		t.Fatalf("missing evidence reached a writer: %v", err)
	}
}
