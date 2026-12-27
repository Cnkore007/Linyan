package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
)

func TestOpenCJKFTSAndForget(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	n1 := core.MemoryNode{
		ID:        "fact-qinghe-1",
		Version:   1,
		Kind:      core.MemorySemantic,
		Scope:     "project:qinghe",
		Title:     "青禾周报口径",
		Text:      "青禾客户周报先列风险，只有发布回执才能写已上线。",
		Confirmed: true,
	}
	n2 := core.MemoryNode{
		ID:        "fact-other-1",
		Version:   1,
		Kind:      core.MemorySemantic,
		Scope:     "project:beta",
		Title:     "客户 B 周报口径",
		Text:      "客户 B 周报先列里程碑，不要和青禾混淆。",
		Confirmed: true,
	}
	if err := st.UpsertMemoryNode(ctx, n1); err != nil {
		t.Fatalf("upsert n1: %v", err)
	}
	if err := st.UpsertMemoryNode(ctx, n2); err != nil {
		t.Fatalf("upsert n2: %v", err)
	}

	// Hard scope filter ensures beta is never returned for qinghe query.
	ids, err := st.SearchMemoryFTS(ctx, []string{"project:qinghe"}, "周报 风险", 10)
	if err != nil {
		t.Fatalf("search fts: %v", err)
	}
	if len(ids) != 1 || ids[0] != "fact-qinghe-1" {
		t.Fatalf("expected [fact-qinghe-1], got %v", ids)
	}

	if err := st.ForgetMemoryNode(ctx, "fact-qinghe-1", "user_requested"); err != nil {
		t.Fatalf("forget: %v", err)
	}
	ids, err = st.SearchMemoryFTS(ctx, []string{"project:qinghe"}, "周报", 10)
	if err != nil {
		t.Fatalf("search after forget: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("expected 0 results after forget, got %v", ids)
	}
	tomb, err := st.IsTombstoned(ctx, "fact-qinghe-1")
	if err != nil || !tomb {
		t.Fatalf("expected tombstone recorded, got %v %v", tomb, err)
	}
}

func TestConsistentSnapshotSQLite(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "main.sqlite")
	dst := filepath.Join(dir, "snap.sqlite")

	st, err := Open(src)
	if err != nil {
		t.Fatalf("open src: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	if err := st.UpsertTask(ctx, core.Task{
		ID:     "t-snap-1",
		Scope:  "project:qinghe",
		Title:  "快照验证",
		Goal:   "验证一致快照",
		Kind:   core.TaskKindGeneral,
		Status: core.TaskStatusPending,
	}); err != nil {
		t.Fatalf("upsert task: %v", err)
	}

	if err := st.ConsistentSnapshotSQLite(ctx, dst); err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	st2, err := Open(dst)
	if err != nil {
		t.Fatalf("open snapshot: %v", err)
	}
	defer st2.Close()

	got, err := st2.GetTask(ctx, "t-snap-1")
	if err != nil || got == nil || got.Title != "快照验证" {
		t.Fatalf("expected task in snapshot, got %+v err=%v", got, err)
	}
}

func TestDesktopLeavesRetiredAccountTablesUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.sqlite")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name IN ('entitlements','entitlement_reservations')").Scan(&count); err != nil || count != 0 {
		t.Fatalf("unexpected account tables in new workspace: count=%d err=%v", count, err)
	}
	if _, err := st.DB().Exec("CREATE TABLE entitlements (id TEXT PRIMARY KEY); INSERT INTO entitlements VALUES ('historical')"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var id string
	if err := reopened.DB().QueryRow("SELECT * FROM entitlements").Scan(&id); err != nil || id != "historical" {
		t.Fatalf("old table modified: id=%q err=%v", id, err)
	}
}
