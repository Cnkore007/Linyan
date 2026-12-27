package memory

import (
	"context"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestFluxMemGraphTraversalIsolationAndForget(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mem := New(st)
	ctx := context.Background()

	fact, _ := mem.AddNode(ctx, core.MemoryNode{
		ID:        "fact-1",
		Kind:      core.MemorySemantic,
		Scope:     "project:qinghe",
		Title:     "青禾周报格式",
		Text:      "先写风险，再列变更。无发布回执不得写已上线。",
		Confirmed: true,
	})
	ep, _ := mem.AddNode(ctx, core.MemoryNode{
		ID:        "ep-1",
		Kind:      core.MemoryEpisodic,
		Scope:     "project:qinghe",
		Title:     "上次修改",
		Text:      "用户把已上线改为已合并待确认上线。",
		Confirmed: true,
	})
	proc, _ := mem.AddNode(ctx, core.MemoryNode{
		ID:        "proc-1",
		Kind:      core.MemoryProcedural,
		Scope:     "project:qinghe",
		Title:     "周报核对流程",
		Text:      "逐条比对发布回执与合并记录。",
		Confirmed: true,
	})
	_, _ = mem.AddEdge(ctx, core.MemoryEdge{FromID: fact.ID, ToID: ep.ID, Type: core.EdgeGround})
	_, _ = mem.AddEdge(ctx, core.MemoryEdge{FromID: ep.ID, ToID: proc.ID, Type: core.EdgeDistill})

	// Another client scope must never leak.
	_, _ = mem.AddNode(ctx, core.MemoryNode{
		ID:        "fact-b",
		Kind:      core.MemorySemantic,
		Scope:     "project:other",
		Title:     "其他客户周报",
		Text:      "风险放最后。",
		Confirmed: true,
	})

	// Unconfirmed inference should be excluded by default.
	_, _ = mem.AddNode(ctx, core.MemoryNode{
		ID:        "inferred-1",
		Kind:      core.MemorySemantic,
		Scope:     "project:qinghe",
		Text:      "推测风险偏好",
		Confirmed: false,
	})

	res, err := mem.Recall(ctx, RecallQuery{Scope: "project:qinghe", Query: "风险 周报", IncludePersonal: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Semantic) != 1 || res.Semantic[0].ID != "fact-1" {
		t.Fatalf("expected only fact-1 semantic node, got %+v", res.Semantic)
	}
	if len(res.Episodic) != 1 || res.Episodic[0].ID != "ep-1" {
		t.Fatalf("expected ep-1 via GroundEdge, got %+v", res.Episodic)
	}
	if len(res.Procedural) != 1 || res.Procedural[0].ID != "proc-1" {
		t.Fatalf("expected proc-1 via DistillEdge, got %+v", res.Procedural)
	}

	// Revoking/superseding hides old node.
	old, _ := mem.AddNode(ctx, core.MemoryNode{
		ID:        "fact-old",
		Kind:      core.MemorySemantic,
		Scope:     "project:qinghe",
		Text:      "旧风险说明",
		Confirmed: true,
	})
	_, _ = mem.AddEdge(ctx, core.MemoryEdge{FromID: fact.ID, ToID: old.ID, Type: core.EdgeSupersedes})

	res2, err := mem.Recall(ctx, RecallQuery{Scope: "project:qinghe", Query: "旧风险说明"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range res2.AllNodes {
		if n.ID == "fact-old" {
			t.Fatalf("expected superseded node fact-old excluded, got %+v", res2.AllNodes)
		}
	}

	// Forgetting removes node from recall and index.
	if err := mem.Forget(ctx, "fact-1", "client_preference_removed"); err != nil {
		t.Fatal(err)
	}
	res3, _ := mem.Recall(ctx, RecallQuery{Scope: "project:qinghe", Query: "青禾周报格式"})
	for _, n := range res3.AllNodes {
		if n.ID == "fact-1" {
			t.Fatalf("forgotten node must not be recalled")
		}
	}
}
