package store

import (
	"context"
	"errors"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
)

func TestDraftEditsPreviewAndUndo(t *testing.T) {
	ctx := context.Background()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	task := core.Task{ID: "task", Revision: 1, Scope: "personal", Status: core.TaskStatusPending}
	if err := st.UpsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := st.UpsertArtifact(ctx, core.Artifact{ID: id, TaskID: task.ID, Version: 1, Content: "原稿 " + id}); err != nil {
			t.Fatal(err)
		}
	}

	edits := []DraftEdit{{ArtifactID: "a", ExpectedVersion: 1, Content: "新稿 a"}, {ArtifactID: "b", ExpectedVersion: 1, Content: "新稿 b"}}
	preview, err := st.PreviewDraftEdits(ctx, task.ID, 1, edits)
	if err != nil || len(preview.Changes) != 2 || preview.Changes[0].Before != "原稿 a" || preview.Changes[0].After != "新稿 a" {
		t.Fatalf("preview did not show the exact changes: %+v, %v", preview, err)
	}
	if _, err := st.ApplyDraftEdits(ctx, task.ID, 1, edits, ""); !errors.Is(err, ErrDraftPreview) {
		t.Fatalf("unconfirmed batch was not denied: %v", err)
	}
	changed := append([]DraftEdit(nil), edits...)
	changed[1].Content = "different"
	if _, err := st.ApplyDraftEdits(ctx, task.ID, 1, changed, preview.PreviewToken); !errors.Is(err, ErrDraftPreview) {
		t.Fatalf("approval accepted a changed batch: %v", err)
	}
	before, err := st.GetDraftHistory(ctx, task.ID, "a")
	if err != nil || before.CanUndo || before.Versions[0].Content != "原稿 a" {
		t.Fatalf("preview mutated the current draft: %+v, %v", before, err)
	}
	applied, err := st.ApplyDraftEdits(ctx, task.ID, 1, edits, preview.PreviewToken)
	if err != nil || len(applied) != 2 || applied[0].Version != 2 || applied[1].Version != 2 {
		t.Fatalf("batch was not applied: %+v, %v", applied, err)
	}
	if _, err := st.ApplyDraftEdits(ctx, task.ID, 1, []DraftEdit{{ArtifactID: "a", ExpectedVersion: 2, Content: "第三稿"}}, ""); err != nil {
		t.Fatal(err)
	}
	for i, content := range []string{"新稿 a", "原稿 a"} {
		version := 3 + i
		undone, err := st.UndoDraftEdit(ctx, task.ID, "a", 1, version)
		if err != nil || undone.Version != version+1 || undone.Content != content {
			t.Fatalf("undo did not restore the preceding text: %+v, %v", undone, err)
		}
	}
	if _, err := st.UndoDraftEdit(ctx, task.ID, "a", 1, 5); !errors.Is(err, ErrDraftNoUndo) {
		t.Fatalf("undo stack should be exhausted: %v", err)
	}
	ids, err := st.UnverifiedEditedArtifacts(ctx, task.ID)
	if err != nil || len(ids) != 1 || ids[0] != "b" {
		t.Fatalf("original text did not regain its original review eligibility: %v, %v", ids, err)
	}
	task.Revision++
	if err := st.UpsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UndoDraftEdit(ctx, task.ID, "b", 1, 2); !errors.Is(err, ErrDraftConflict) {
		t.Fatalf("old task revision still allowed edits: %v", err)
	}
}
