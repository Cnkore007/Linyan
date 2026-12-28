package learning

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestExecutionJournalKeepsTaskFeedbackSeparateFromSkillCredit(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ranker := New(db)
	task := core.Task{ID: "weekly-task", ProjectID: "p", Scope: "project:p", ActiveRunID: "run-1", Revision: 1}
	if err := db.UpsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	draftDigest := ExecutionDigest([]byte("draft"))
	finalDigest := ExecutionDigest([]byte("edited draft"))
	path := "/this/private/path.must-not-appear"
	ev := ExecutionEvent{ProjectID: "p", TaskID: task.ID, RevisionID: 1, RunID: task.ActiveRunID, StepID: "draft",
		Role: "writer", ModelID: "configured-model", SkillID: "writing", SkillVersion: "1.0.0", SkillDigest: ExecutionDigest([]byte("body")),
		Kind: ExecutionExecuted, InputDigest: ExecutionDigest([]byte("request")), OutputDigest: draftDigest, Condition: "style", SourceIDs: []string{path, "source-a"}}
	for range 2 {
		if err := ranker.RecordExecution(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	selected := ev
	selected.Kind, selected.SkillID, selected.SkillDigest = ExecutionSelected, "selected-only", ""
	if err := ranker.RecordExecution(ctx, selected); err != nil {
		t.Fatal(err)
	}
	failure := ev
	failure.Kind, failure.Failure, failure.OutputDigest, failure.StepID = ExecutionFailed, FailureDenied, "", "tool"
	if err := ranker.RecordExecution(ctx, failure); err != nil {
		t.Fatal(err)
	}
	if err := ranker.RecordExecutionFeedback(ctx, "p", task.ID, 1, ExecutionAdopted, draftDigest); err != nil {
		t.Fatal(err)
	}
	firstEvents, err := ranker.ExecutionEvents(ctx, "p", "")
	if err != nil || SummarizeAdoption(firstEvents).AdoptedFirstDraft != 1 {
		t.Fatalf("executed writer's unchanged first draft was not credited: %+v %v", firstEvents, err)
	}
	if err := ranker.RecordExecutionFeedback(ctx, "p", task.ID, 1, ExecutionEdited, draftDigest); err != nil {
		t.Fatal(err)
	}
	edited := core.Artifact{ID: "art", TaskID: task.ID, RunID: task.ActiveRunID, Scope: task.Scope, ContentSHA256: finalDigest, Sources: []string{path}}
	if err := db.UpsertArtifact(ctx, edited); err != nil {
		t.Fatal(err)
	}
	if err := ranker.RecordExecutionFeedback(ctx, "p", task.ID, 1, ExecutionAdopted, finalDigest); err != nil {
		t.Fatal(err)
	}
	events, err := ranker.ExecutionEvents(ctx, "p", "")
	if err != nil {
		t.Fatal(err)
	}
	stats := SummarizeAdoption(events)
	if stats.Phases[ExecutionExecuted] != 1 || stats.AdoptedFirstDraft != 0 || stats.AdoptedAfterEdit != 1 ||
		stats.AdoptionRate == nil || *stats.AdoptionRate != 0 || stats.Failures[FailureDenied] != 1 {
		t.Fatalf("incorrect attribution: %+v", stats)
	}
	for _, event := range events {
		if event.Kind == ExecutionAdopted && event.OutputDigest == finalDigest && (event.Role != "user" || event.SkillID != "") {
			t.Fatalf("edited final gave false skill credit: %+v", event)
		}
	}
	history, err := ExportExecutionHistory(ctx, db, func(scope string) bool { return scope == "project:p" })
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(history)
	if err != nil || strings.Contains(string(content), path) {
		t.Fatalf("source path leaked in export: %v %s", err, content)
	}
	if err := ranker.ForgetExecutionSource(ctx, "p", path); err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(ctx, func(tx *store.Store) error { return ImportExecutionHistory(ctx, tx, history) }); err != nil {
		t.Fatal(err)
	}
	after, err := ranker.ExecutionEvents(ctx, "p", "")
	if err != nil || len(after) != 0 {
		t.Fatalf("old archive revived forgotten events: %+v %v", after, err)
	}
}
