package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

func TestWeeklyIntentFreezesWindowAndAuditsActualDelivery(t *testing.T) {
	sc, db, _ := newTestScheduler(t)
	defer db.Close()
	ctx := context.Background()
	task, err := sc.CreateTask(ctx, core.Task{
		Title: "客户周报", Goal: "整理本期", Kind: core.TaskKindWeeklyReport, Scope: "project:weekly",
		AcceptanceCriteria: []string{"把风险移到前面", "先给我过目，不准发"}, LocalOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	record := func(id string, mergedAt time.Time) string {
		t.Helper()
		data, err := json.Marshal(weeklyChange{SourceID: id, ProjectID: "weekly", Version: id, Summary: id, MergedAt: mergedAt})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	result := runWeeklyRuleTestTask(t, sc, task.ID, RunOptions{RawCommits: []string{
		record("in-window", task.CreatedAt.Add(-time.Hour)),
		record("after-cutoff", task.CreatedAt.Add(time.Nanosecond)),
		record("before-window", task.CreatedAt.AddDate(0, 0, -8)),
	}})
	if !weeklyRiskIsFirst(t, result.Artifact.Content) || !strings.Contains(result.Artifact.Content, "in-window") ||
		strings.Contains(result.Artifact.Content, "after-cutoff") || strings.Contains(result.Artifact.Content, "before-window") {
		t.Fatalf("wrong order or window: %s", result.Artifact.Content)
	}
	input, err := db.GetWeeklyReviewInputs(ctx, result.Artifact.ID)
	if err != nil || input == nil || input.Intent == nil {
		t.Fatalf("missing frozen inputs: %+v %v", input, err)
	}
	intent := input.Intent
	if !intent.End.Equal(task.CreatedAt) || !intent.Start.Equal(task.CreatedAt.AddDate(0, 0, -7)) ||
		!slices.Equal(intent.AcceptanceCriteria, task.AcceptanceCriteria) || intent.SourceDigest == "" ||
		!slices.Contains(intent.MissingInputs, "production_receipts") {
		t.Fatalf("wrong frozen intent: %+v", intent)
	}

	// Independent review reads persisted actions, even when the text says it is a draft.
	if err := db.UpsertAction(ctx, core.Action{ID: "test-delivery", TaskID: task.ID, RunID: result.Run.ID,
		TaskRevision: task.Revision, Operation: "publish", State: core.ActionCompleted}); err != nil {
		t.Fatal(err)
	}
	edits, err := db.ApplyDraftEdits(ctx, task.ID, task.Revision, []store.DraftEdit{{
		ArtifactID: result.Artifact.ID, ExpectedVersion: result.Artifact.Version, Content: result.Artifact.Content + "\n",
	}}, "", ReviewEditedWeeklyDraft)
	if err != nil || len(edits) != 1 {
		t.Fatalf("could not re-review edited draft: %+v %v", edits, err)
	}
	detail, err := sc.GetTaskDetail(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(detail.Evidences, func(evidence core.Evidence) bool {
		return evidence.ArtifactVersion == edits[0].Version && evidence.Verdict == "fail" &&
			slices.ContainsFunc(evidence.Findings, func(finding core.EvidenceFinding) bool { return finding.Code == "WEEKLY_REVIEW_ONLY" })
	}) {
		t.Fatalf("independent review ignored actual delivery: %+v", detail.Evidences)
	}
}

func TestCloudWeeklyCollectionUsesSelectedPeriod(t *testing.T) {
	sc, db, _ := newTestScheduler(t)
	defer db.Close()
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	selected, err := weekly.FreezePeriod(weekly.Period{Start: "2024-11-03", End: "2024-11-03", TimeZone: "America/Los_Angeles"})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		id string
		at time.Time
	}{
		{"period-start", selected.StartAt},
		{"last-period-record", selected.EndAt.Add(-time.Nanosecond)},
		{"outside-period", selected.EndAt},
	} {
		data, err := json.Marshal(weeklyChange{SourceID: item.id, Version: item.id, ProjectID: "dates", Summary: item.id, MergedAt: item.at})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, item.id+weeklyChangeSuffix), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	task := core.Task{Title: "指定日期周报", Kind: core.TaskKindWeeklyReport, Scope: "project:dates", BudgetCapCents: 1}
	weekly.SetTaskPeriod(&task, selected)
	task, err = sc.CreateCloudWeeklyTask(ctx, task, []localsource.Selection{{Kind: "folder", Path: root}})
	if err != nil {
		t.Fatal(err)
	}
	input, err := collectCloudWeeklyInput(ctx, task, externalDraft, executionGraph{})
	if err != nil {
		t.Fatal(err)
	}
	if input == nil || len(input.Changes) != 2 {
		t.Fatalf("unexpected cloud evidence: %+v", input)
	}
	var preview ExternalApprovalPreview
	input.addDraftFields(&preview, task, nil)
	if !strings.Contains(preview.Prompt, "2024-11-03 至 2024-11-03（America/Los_Angeles）") ||
		!strings.Contains(preview.Prompt, "period-start") || !strings.Contains(preview.Prompt, "last-period-record") ||
		strings.Contains(preview.Prompt, "outside-period") || selected.EndAt.Sub(selected.StartAt) != 25*time.Hour {
		t.Fatalf("wrong frozen cloud input or DST span: %s", preview.Prompt)
	}
}
