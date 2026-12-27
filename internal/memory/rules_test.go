package memory

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestCorrectionActivationAndForgetting(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mem := New(st)
	episode, promoted, waiting, err := mem.RecordUserCorrection(ctx, "task-a", "project:a", "风险前置", "artifact-a", "task:a", false, "")
	if err != nil || promoted != nil || waiting == nil {
		t.Fatalf("incorrect unconfirmed correction result: %v, %+v, %+v", err, promoted, waiting)
	}
	if rules, err := mem.ScopedRules(ctx, episode.Scope, time.Time{}); err != nil || len(rules) != 0 {
		t.Fatalf("unconfirmed correction became an active rule: %+v, %v", rules, err)
	}
	for range 2 {
		if item, err := mem.ResolveWaiting(ctx, waiting.ID, "confirmed", true); err != nil || !item.Resolved {
			t.Fatalf("could not confirm waiting rule: %+v, %v", item, err)
		}
	}
	rules, err := mem.ScopedRules(ctx, episode.Scope, time.Time{})
	if err != nil || len(rules) != 1 || rules[0].ArtifactID != episode.ArtifactID || rules[0].Metadata["correction_episode_id"] != episode.ID {
		t.Fatalf("confirmation did not retain one rule with source lineage: %+v, %v", rules, err)
	}
	if err := mem.Forget(ctx, episode.ID, "user request"); err != nil {
		t.Fatal(err)
	}
	if rules, err := mem.ScopedRules(ctx, episode.Scope, time.Time{}); err != nil || len(rules) != 0 {
		t.Fatalf("forgotten source still supplies a rule: %+v, %v", rules, err)
	}
}

func TestScopedRulesExcludesInactiveAndUnconfirmedNodes(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mem := New(st)
	now := time.Now().UTC()
	future := now.Add(time.Hour)
	type testRule struct {
		id, scope, supersededBy string
		confirmed               bool
		expires, revoked        *time.Time
	}
	for _, rule := range []testRule{
		{id: "project", scope: "project:a", confirmed: true, expires: &future},
		{id: "personal", scope: "personal", confirmed: true},
		{id: "outside-scope", scope: "project:b", confirmed: true},
		{id: "unconfirmed", scope: "project:a"},
		{id: "expired", scope: "project:a", confirmed: true, expires: &now},
		{id: "revoked", scope: "project:a", confirmed: true, revoked: &now},
		{id: "superseded", scope: "project:a", confirmed: true, supersededBy: "project"},
		{id: "edge-superseded", scope: "project:a", confirmed: true},
		{id: "edge-revoked", scope: "project:a", confirmed: true},
		{id: "tombstoned", scope: "project:a", confirmed: true},
	} {
		if _, err := mem.AddNode(ctx, core.MemoryNode{
			ID: rule.id, Scope: rule.scope, Kind: core.MemorySemantic, Text: "风险前置",
			Title: "已确认规则", Confirmed: rule.confirmed, ExpiresAt: rule.expires,
			RevokedAt: rule.revoked, SupersededBy: rule.supersededBy,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for edge, target := range map[core.EdgeType]string{core.EdgeSupersedes: "edge-superseded", core.EdgeRevokes: "edge-revoked"} {
		if _, err := mem.AddEdge(ctx, core.MemoryEdge{FromID: "project", ToID: target, Type: edge}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.InsertTombstone(ctx, core.MemoryTombstone{NodeID: "tombstoned", Scope: "project:a"}); err != nil {
		t.Fatal(err)
	}
	rules, err := mem.ScopedRules(ctx, "project:a", now)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, rule := range rules {
		ids = append(ids, rule.ID)
	}
	if !slices.Equal(ids, []string{"project", "personal"}) {
		t.Fatalf("wrong active rules or priority: %v", ids)
	}
}
