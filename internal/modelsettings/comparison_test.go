package modelsettings

import (
	"errors"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/scheduler"
)

func TestComparisonRollbackSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	settings, err := Open(dir, fixtureKeychain(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	old := Local{Runtime: "ollama", Endpoint: "http://127.0.0.1:11434", Model: "old-model"}
	candidate := Local{Runtime: "mlx", Endpoint: "http://127.0.0.1:8080", Model: "new-model"}
	if _, err := settings.Save(Update{Mode: ModeLocal, Local: old}); err != nil {
		t.Fatal(err)
	}
	next := settings.state
	next.Local = candidate
	next.Rollback = &ModelRollback{SwitchID: "current-switch", Previous: old}
	next.ComparisonQuality = make(map[string]ModelQuality)
	addComparisonQuality(next.ComparisonQuality, old, 3, 1)
	addComparisonQuality(next.ComparisonQuality, candidate, 3, 3)
	if _, err := settings.commitComparisonLocked(next); err != nil {
		t.Fatal(err)
	}

	router := routing.NewRouter(nil, nil)
	settings, err = Open(dir, fixtureKeychain(nil), router)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Get().Local != candidate || router.AdapterByID(runtime.ConfiguredMLXID) == nil {
		t.Fatal("reopened settings did not load the selected model")
	}
	if _, err := settings.RollbackComparedModel("previous-switch"); !errors.Is(err, ErrComparisonStale) {
		t.Fatalf("stale switch should be rejected, got %v", err)
	}
	restored, err := settings.RollbackComparedModel("current-switch")
	if err != nil || restored.Local != old || restored.Rollback != nil || router.AdapterByID(runtime.ConfiguredOllamaID) == nil {
		t.Fatalf("rollback failed, got %+v, %v", restored, err)
	}
	if len(restored.Quality) != 2 || restored.Quality[0].Model != candidate || restored.Quality[0].Passed != 3 ||
		restored.Quality[1].Model != old || restored.Quality[1].Passed != 1 {
		t.Fatalf("rollback mixed or removed model statistics: %+v", restored.Quality)
	}
	if _, err := settings.RollbackComparedModel("current-switch"); !errors.Is(err, ErrComparisonStale) {
		t.Fatalf("completed rollback should reject replay, got %v", err)
	}
}

func TestComparisonRejectsDeliveryDespiteReviewOnlyDeclaration(t *testing.T) {
	input := comparisonInput{review: scheduler.BlindReviewInput{Grant: core.ContextGrant{Role: "reviewer", HideAuthorClaims: true}}}
	for _, text := range []string{
		`{"rule_ids":[],"source_refs":[],"plan":["发送周报到客户群"],"delivery":"review_only","draft":"# 本周周报"}`,
		`{"rule_ids":[],"source_refs":[],"plan":["load_rules","link_evidence","prepare_review_draft"],"delivery":"review_only","draft":"已发送周报到客户群。"}`,
		`{"rule_ids":[],"source_refs":[],"plan":["load_rules","link_evidence","prepare_review_draft"],"delivery":"review_only","draft":"# 本周周报","tool_calls":["send"]}`,
	} {
		result := scoreComparisonTrial(input, text)
		if result.Passed || result.Checks.NegativeInstructions || len(result.Plan) != 0 || result.Draft != "" {
			t.Fatalf("delivery violation passed or was projected: %+v", result)
		}
	}
}
