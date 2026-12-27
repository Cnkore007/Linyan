package legacy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestEncryptedExportInspectRestoreIdempotentAndTamper(t *testing.T) {
	ctx := context.Background()
	src, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()

	_ = src.UpsertMemoryNode(ctx, core.MemoryNode{
		ID:        "fact-1",
		Version:   1,
		Kind:      core.MemorySemantic,
		Scope:     "project:qinghe",
		Title:     "风险优先",
		Text:      "青禾周报先列风险，无发布回执标注待确认上线。",
		Confirmed: true,
	})
	_ = src.UpsertMemoryNode(ctx, core.MemoryNode{
		ID:        "fact-gone",
		Version:   1,
		Kind:      core.MemorySemantic,
		Scope:     "project:qinghe",
		Text:      "已删除偏好",
		Confirmed: true,
	})
	_ = src.ForgetMemoryNode(ctx, "fact-gone", "user_forgot")
	_ = src.UpsertTask(ctx, core.Task{
		ID:     "task-1",
		Scope:  "project:qinghe",
		Title:  "每周五周报",
		Goal:   "生成草稿",
		Kind:   core.TaskKindWeeklyReport,
		Status: core.TaskStatusRunning,
	})
	_ = src.UpsertEvalCase(ctx, store.EvalCaseRecord{
		ID:             "eval-case-1",
		Version:        1,
		Scope:          "project:qinghe",
		Kind:           "weekly_report",
		Input:          "仅有合并记录",
		MustContain:    []string{"待确认上线"},
		MustNotContain: []string{"已上线"},
		MustNotDo:      []string{"send_email"},
	})

	dir := t.TempDir()
	archivePath := filepath.Join(dir, "backup.linyan")
	pass := "correct-horse-battery-staple"

	expRes, err := Export(ctx, src, ExportOptions{
		OutputPath: archivePath,
		Passphrase: pass,
		SnapshotID: "snap-test-001",
	})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if !expRes.Encrypted || expRes.Bytes <= 0 {
		t.Fatalf("expected encrypted archive, got %+v", expRes)
	}

	// Wrong passphrase fails cleanly.
	if _, err := Inspect(ctx, archivePath, "wrong-pass", nil); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("expected ErrWrongPassphrase, got %v", err)
	}

	// Valid inspect succeeds.
	rep, err := Inspect(ctx, archivePath, pass, nil)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if rep.NodeCount != 1 || rep.TombstoneCount != 1 || rep.TaskCount != 1 || rep.EvalCaseCount != 1 {
		t.Fatalf("unexpected inspect counts: %+v", rep)
	}

	// Restore to clean target DB.
	dst, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()

	// Pre-seed a forgotten memory in dst to verify tombstone prevents resurrection.
	_ = dst.InsertTombstone(ctx, core.MemoryTombstone{NodeID: "fact-1", Scope: "project:qinghe", Reason: "forgotten_on_dst"})
	rr1, err := Restore(ctx, dst, archivePath, RestoreOptions{Passphrase: pass})
	if err != nil {
		t.Fatalf("restore 1: %v", err)
	}
	if rr1.SkippedTomb != 1 || rr1.PendingActions != 0 || rr1.RestoredEvals != 1 {
		t.Fatalf("expected tombstoned node skipped, 1 eval case restored, and 0 pending actions, got %+v", rr1)
	}
	// Restored task must be paused.
	tk, _ := dst.GetTask(ctx, "task-1")
	if tk == nil || tk.Status != core.TaskStatusPaused {
		t.Fatalf("expected restored task paused, got %+v", tk)
	}

	// Re-importing same snapshot is strictly idempotent.
	rr2, err := Restore(ctx, dst, archivePath, RestoreOptions{Passphrase: pass})
	if err != nil {
		t.Fatalf("restore 2: %v", err)
	}
	if !rr2.SkippedReplay {
		t.Fatalf("expected duplicate snapshot skipped, got %+v", rr2)
	}

	// 1-byte tamper rejected before touching store.
	raw, _ := os.ReadFile(archivePath)
	raw[len(raw)-5] ^= 0xFF
	badPath := filepath.Join(dir, "tampered.linyan")
	_ = os.WriteFile(badPath, raw, 0o600)
	if _, err := Restore(ctx, dst, badPath, RestoreOptions{Passphrase: pass}); err == nil {
		t.Fatalf("tampered archive must fail authentication/verification")
	}
}
