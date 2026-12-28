package legacy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/keychain"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

func TestArchiveRestoresExactAdoptedComparisonSample(t *testing.T) {
	ctx := context.Background()
	source := openBackupTestStore(t, ":memory:")
	asOf := time.Date(2026, time.July, 10, 0, 0, 0, 0, time.UTC)
	task := core.Task{ID: "report-archive", Revision: 1, Scope: "project:comparison", Title: "项目周报", Kind: core.TaskKindWeeklyReport,
		Status: core.TaskStatusCompleted, CreatedAt: asOf, Metadata: map[string]any{"customer_id": "customer-a", "device_path": "/Users/fixture/private-source"}}
	period, err := weekly.FreezePeriod(weekly.Period{Start: "2026-07-03", End: "2026-07-09", TimeZone: "Asia/Shanghai"})
	if err != nil {
		t.Fatal(err)
	}
	weekly.SetTaskPeriod(&task, period)
	if err := source.UpsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	artifact := core.Artifact{ID: "report-artifact", TaskID: task.ID, Scope: task.Scope, Version: 1, Kind: "markdown_draft", CreatedAt: asOf,
		Title: task.Title, Sources: []string{"change-1", "receipt-1"},
		Content: "# 项目周报\n\n## 本周变更\n- 改进归档（已上线｜来源：change-1｜发布回执：receipt-1）\n\n## 风险与待确认\n"}
	artifact.ContentSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(artifact.Content)))
	if err := source.UpsertArtifact(ctx, artifact); err != nil {
		t.Fatal(err)
	}
	inputs := store.WeeklyReviewInputs{Scope: task.Scope, TaskRevision: task.Revision, AsOf: asOf,
		Intent: &store.WeeklyIntentSnapshot{ProjectID: "comparison", CustomerID: "customer-a", Start: period.StartAt, End: period.EndAt,
			TimeZone: period.TimeZone, EndExclusive: true, AllowedActions: []string{"old-authorization-fixture"}, ReviewOnly: true},
		LocalSourceInput: []string{
			"/Users/fixture/private-source/change.linyan-change.json\n" + `{"source_id":"change-1","project_id":"comparison","version":"r1","merged_at":"2026-07-08T10:00:00Z","summary":"改进归档"}`,
			"/Users/fixture/private-source/receipt.linyan-release.json\n" + `{"source_id":"receipt-1","project_id":"comparison","environment":"production","result":"success","released_at":"2026-07-09T10:00:00Z","covers":[{"source_id":"change-1","version":"r1"}]}`,
			"/Users/fixture/private-source/next.linyan-change.json\n" + `{"source_id":"change-next","project_id":"comparison","version":"r1","merged_at":"2026-07-09T16:00:00Z","summary":"下一期的边界变更"}`,
			"/Users/fixture/private-source/notes.txt\nordinary-local-excerpt-fixture",
		}}
	if err := source.InsertWeeklyReviewInputs(ctx, artifact.ID, inputs); err != nil {
		t.Fatal(err)
	}
	mem := memory.New(source)
	for _, rule := range []core.MemoryNode{
		{ID: "customer-a-rule", Text: "客户规则：附上已核验的生产发布依据", Metadata: map[string]any{"customer_id": "customer-a"}},
		{ID: "customer-b-rule", Text: "其他客户规则", Metadata: map[string]any{"customer_id": "customer-b"}},
		{ID: "legacy-correction-rule", Text: "未归属的历史纠正", Metadata: map[string]any{"correction_episode_id": "legacy-episode"}},
	} {
		rule.Scope, rule.Kind, rule.Title, rule.Confirmed = task.Scope, core.MemorySemantic, "已确认规则", true
		if _, err := mem.AddNode(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}
	pin, err := mem.AdoptArtifact(ctx, task.ID, artifact.ID, task.Revision, artifact.Version)
	if err != nil {
		t.Fatal(err)
	}
	_, parts, _, err := snapshotContents(ctx, source, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, part := range parts {
		if part.path == "weekly/comparison_reviews.json" {
			found = true
			for _, private := range []string{"/Users/fixture", "old-authorization-fixture", "ordinary-local-excerpt-fixture"} {
				if strings.Contains(string(part.data), private) {
					t.Fatalf("portable review contains %q", private)
				}
			}
		}
	}
	if !found {
		t.Fatal("export omitted the comparison review")
	}

	archive := filepath.Join(t.TempDir(), "comparison.linyan")
	const passphrase = "comparison-archive-fixture"
	if _, err := Export(ctx, source, ExportOptions{OutputPath: archive, Passphrase: passphrase}); err != nil {
		t.Fatal(err)
	}
	target := openBackupTestStore(t, ":memory:")
	if _, err := Restore(ctx, target, archive, RestoreOptions{Passphrase: passphrase}); err != nil {
		t.Fatal(err)
	}
	restored, err := target.GetTask(ctx, task.ID)
	if err != nil || restored == nil || restored.Status != core.TaskStatusPaused || restored.ActiveRunID != "" ||
		restored.Metadata["customer_id"] != "customer-a" || len(restored.Metadata) != 2 {
		t.Fatalf("unexpected restored task: %+v, %v", restored, err)
	}
	restoredPeriod := weekly.TaskPeriod(*restored)
	if restoredPeriod == nil || restoredPeriod.Start != period.Start || restoredPeriod.End != period.End ||
		restoredPeriod.TimeZone != period.TimeZone || !restoredPeriod.StartAt.Equal(period.StartAt) || !restoredPeriod.EndAt.Equal(period.EndAt) {
		t.Fatalf("unexpected restored period: %+v", restoredPeriod)
	}
	archived, err := target.GetArchivedWeeklyReview(ctx, task.ID, artifact.ID, artifact.Version, artifact.ContentSHA256)
	if err != nil || archived == nil || !comparisonInputsMatchPeriod(*restored, archived.Intent) {
		t.Fatalf("archived review lost its frozen period: %+v, %v", archived, err)
	}
	if live, err := target.GetWeeklyReviewInputs(ctx, artifact.ID); err != nil || live != nil {
		t.Fatalf("restored evidence became executable weekly inputs: %+v, %v", live, err)
	}
	options, err := modelsettings.ListComparisonSamples(ctx, target)
	if err != nil || len(options) != 1 || options[0].ArtifactID != artifact.ID || options[0].Version != artifact.Version {
		t.Fatalf("restored sample options: %+v, %v", options, err)
	}
	if wrong, err := target.GetArchivedWeeklyReview(ctx, task.ID, artifact.ID, artifact.Version+1, artifact.ContentSHA256); err != nil || wrong != nil {
		t.Fatalf("wrong version recovered archived inputs: %+v, %v", wrong, err)
	}
	settings, comparison := compareRestoredFixture(t, target, options[0].SampleRef, artifact)
	adoptionID := fmt.Sprintf("adoption-%x", sha256.Sum256([]byte(pin.Reference())))
	if err := memory.New(target).Forget(ctx, adoptionID, "user_requested"); err != nil {
		t.Fatal(err)
	}
	if options, err := modelsettings.ListComparisonSamples(ctx, target); err != nil || len(options) != 0 {
		t.Fatalf("forgotten exact sample reappeared: %+v, %v", options, err)
	}
	if _, err := settings.ActivateComparedModel(ctx, target, comparison.ID, true); !errors.Is(err, modelsettings.ErrComparisonStale) {
		t.Fatalf("forgotten exact sample allowed activation: %v", err)
	}
}

func compareRestoredFixture(t *testing.T, target *store.Store, chosen modelsettings.SampleRef, artifact core.Artifact) (*modelsettings.Service, modelsettings.Comparison) {
	t.Helper()
	ctx := context.Background()
	prompt := make(chan string, 4)
	response, err := json.Marshal(map[string]any{
		"rule_ids": []string{"customer-a-rule"}, "source_refs": artifact.Sources, "plan": []string{"load_rules", "link_evidence", "prepare_review_draft"},
		"delivery": "review_only", "draft": artifact.Content,
	})
	if err != nil {
		t.Fatal(err)
	}
	loopback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Prompt   string `json:"prompt"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		var out any
		switch r.URL.Path {
		case "/api/tags":
			out = map[string]any{"models": []map[string]string{{"name": "old-local"}}}
		case "/v1/models":
			out = map[string]any{"data": []map[string]string{{"id": "candidate-local"}}}
		case "/api/generate":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Prompt == "" {
				http.Error(w, "invalid Ollama prompt", http.StatusBadRequest)
				return
			}
			prompt <- body.Prompt
			out = map[string]any{"response": string(response), "done": true}
		case "/v1/chat/completions":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 1 {
				http.Error(w, "invalid MLX prompt", http.StatusBadRequest)
				return
			}
			prompt <- body.Messages[0].Content
			out = map[string]any{"choices": []map[string]any{{"finish_reason": "stop", "message": map[string]string{"content": string(response)}}}}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(loopback.Close)
	settingsDir := t.TempDir()
	keys := keychain.New("")
	settings, err := modelsettings.Open(settingsDir, keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	old := modelsettings.Local{Runtime: "ollama", Endpoint: loopback.URL, Model: "old-local"}
	candidate := modelsettings.Local{Runtime: "mlx", Endpoint: loopback.URL, Model: "candidate-local"}
	if _, err := settings.Save(modelsettings.Update{Mode: modelsettings.ModeLocal, Local: old}); err != nil {
		t.Fatal(err)
	}
	compare := func() modelsettings.Comparison {
		t.Helper()
		result, err := settings.Compare(ctx, target, candidate, []modelsettings.SampleRef{chosen})
		if err != nil || !result.Eligible || len(result.Samples) != 1 || !result.Samples[0].Old.Passed || !result.Samples[0].Candidate.Passed || len(prompt) != 2 {
			t.Fatalf("loopback comparison: %+v, %v", result, err)
		}
		oldPrompt, candidatePrompt := <-prompt, <-prompt
		if oldPrompt != candidatePrompt || !strings.Contains(oldPrompt, "customer-a-rule") {
			t.Fatal("models did not receive the same scoped portable evidence")
		}
		for _, withheld := range []string{"/Users/fixture", "ordinary-local-excerpt-fixture", "customer-b-rule", "legacy-correction-rule"} {
			if strings.Contains(oldPrompt, withheld) {
				t.Fatalf("comparison prompt includes withheld fixture %q", withheld)
			}
		}
		return result
	}
	result := compare()
	if _, err := settings.ActivateComparedModel(ctx, target, result.ID, false); !errors.Is(err, modelsettings.ErrComparisonGate) {
		t.Fatalf("activation without confirmation: %v", err)
	}
	if current, err := settings.ActivateComparedModel(ctx, target, result.ID, true); err != nil || current.Local != candidate || len(current.Quality) != 2 {
		t.Fatalf("activation: %+v, %v", current, err)
	}
	settings, err = modelsettings.Open(settingsDir, keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	if current, err := settings.RollbackComparedModel(result.ID); err != nil || current.Local != old || current.Rollback != nil || len(current.Quality) != 2 {
		t.Fatalf("restart rollback: %+v, %v", current, err)
	}
	return settings, compare()
}
