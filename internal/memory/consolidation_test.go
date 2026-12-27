package memory

import (
	"context"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestPinnedRefAndOfflineConsolidation(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mem := New(st)
	ctx := context.Background()

	art := core.Artifact{ID: "art-1", Version: 2, ContentSHA256: "abc123"}
	pin := PinArtifact(art)
	if !VerifyPin(pin, art) {
		t.Fatalf("expected matching pin")
	}
	artModified := art
	artModified.ContentSHA256 = "def456"
	if VerifyPin(pin, artModified) {
		t.Fatalf("modified artifact must fail locked pin verification")
	}

	// Duplicate semantic nodes in same scope + one identical node in another scope.
	_, _ = mem.AddNode(ctx, core.MemoryNode{ID: "dup-1", Kind: core.MemorySemantic, Scope: "project:a", Text: "周报先写风险", Confirmed: true})
	_, _ = mem.AddNode(ctx, core.MemoryNode{ID: "dup-2", Kind: core.MemorySemantic, Scope: "project:a", Text: "周报 先写风险 ", Confirmed: true})
	_, _ = mem.AddNode(ctx, core.MemoryNode{ID: "other-scope", Kind: core.MemorySemantic, Scope: "project:b", Text: "周报先写风险", Confirmed: true})

	// Episodic records: 2 accepted + 1 counterexample.
	_, _ = mem.AddNode(ctx, core.MemoryNode{ID: "ep-a1", Kind: core.MemoryEpisodic, Scope: "project:a", Text: "成功1", Result: "accepted", Confirmed: true})
	_, _ = mem.AddNode(ctx, core.MemoryNode{ID: "ep-a2", Kind: core.MemoryEpisodic, Scope: "project:a", Text: "成功2", Result: "accepted", Confirmed: true})
	_, _ = mem.AddNode(ctx, core.MemoryNode{ID: "ep-a3", Kind: core.MemoryEpisodic, Scope: "project:a", Text: "漏发布回执", Result: "failed", Confirmed: true})

	rep, err := mem.Consolidate(ctx, "project:a", ConsolidateOptions{ProposeProcedural: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.DeduplicatedCount != 1 {
		t.Fatalf("expected 1 deduplicated node in project:a, got %+v", rep)
	}
	if rep.CounterexampleCount != 1 || rep.AcceptedCount != 2 {
		t.Fatalf("unexpected episode counts: %+v", rep)
	}
	if len(rep.ProposedWaitingIDs) != 1 {
		t.Fatalf("expected candidate rule queued for explicit confirmation, got %+v", rep)
	}
	// Verify project:b node was untouched and still recalled.
	recB, _ := mem.Recall(ctx, RecallQuery{Scope: "project:b", Query: "风险"})
	if len(recB.Semantic) != 1 || recB.Semantic[0].ID != "other-scope" {
		t.Fatalf("consolidation must never touch other scopes, got %+v", recB.Semantic)
	}
}
