package skills

import (
	"context"
	"testing"

	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestProgressiveSelectionSavesContextAndRespectsDisabled(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ranker := learning.New(st)
	reg := NewRegistry(st, ranker)
	ctx := context.Background()
	if err := reg.SeedBuiltins(ctx); err != nil {
		t.Fatal(err)
	}

	sel, err := reg.Select(ctx, SelectRequest{
		Scope:        "project:qinghe",
		TaskKind:     "weekly_report",
		Query:        "把本周的改动整理成客户周报",
		AllowNoSkill: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sel.SelectedID != "weekly-report" {
		t.Fatalf("expected weekly-report, got %s", sel.SelectedID)
	}
	if sel.SavedBytes <= 0 {
		t.Fatalf("expected progressive loading to save bytes, got %+v", sel)
	}

	// Disabled skill must NOT be selected even when explicitly @mentioned.
	if err := reg.SetEnabled(ctx, "weekly-report", false); err != nil {
		t.Fatal(err)
	}
	sel2, err := reg.Select(ctx, SelectRequest{
		Scope:          "project:qinghe",
		Query:          "整理客户周报",
		MentionedSkill: "weekly-report",
		AllowNoSkill:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sel2.SelectedID == "weekly-report" {
		t.Fatalf("disabled skill must never be selected even when @mentioned")
	}

	// Allow "none" when query does not match any skill.
	sel3, err := reg.Select(ctx, SelectRequest{
		Scope:        "project:qinghe",
		Query:        "今天天气如何",
		AllowNoSkill: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sel3.SelectedID != "none" {
		t.Fatalf("expected none, got %s", sel3.SelectedID)
	}
}
