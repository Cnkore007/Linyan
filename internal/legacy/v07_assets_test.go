package legacy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestRestoreBranchesSameTextWithDifferentCustomers(t *testing.T) {
	ctx := context.Background()
	target := openBackupTestStore(t, ":memory:")
	service := memory.New(target)
	const scope, id = "project:shared", "same-memory-id"
	local, err := service.AddNode(ctx, core.MemoryNode{ID: id, Scope: scope, Text: "Weekly status", Kind: core.MemorySemantic,
		Confirmed: true, Metadata: map[string]any{"customer_id": "alpha"}})
	if err != nil {
		t.Fatal(err)
	}
	incoming := local
	incoming.Metadata = map[string]any{"customer_id": "beta"}
	var first, repeated RestoreResult
	mapped, err := mergeMemoryNodes(ctx, target, []core.MemoryNode{incoming}, nil, &first)
	if err != nil || first.RestoredNodes != 1 || mapped[id] == id || len(first.ConflictsKept) != 1 {
		t.Fatalf("initial merge = %+v, %+v, %v", mapped, first, err)
	}
	replayed, err := mergeMemoryNodes(ctx, target, []core.MemoryNode{incoming}, nil, &repeated)
	if err != nil || repeated.RestoredNodes != 0 || replayed[id] != mapped[id] {
		t.Fatalf("repeated merge = %+v, %+v, %v", replayed, repeated, err)
	}
	alpha, err := service.Recall(ctx, memory.RecallQuery{Scope: scope, CustomerID: "alpha", IncludeUnconfirm: true})
	if err != nil || len(alpha.Semantic) != 1 || alpha.Semantic[0].ID != id {
		t.Fatalf("alpha recall = %+v, %v", alpha, err)
	}
	beta, err := service.Recall(ctx, memory.RecallQuery{Scope: scope, CustomerID: "beta", IncludeUnconfirm: true})
	if err != nil || len(beta.Semantic) != 1 || beta.Semantic[0].ID != mapped[id] || beta.Semantic[0].Confirmed {
		t.Fatalf("beta recall = %+v, %v", beta, err)
	}
}

func TestV07ArchiveModelInventoryAndExcludedAttachment(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st := openBackupTestStore(t, filepath.Join(dir, "linyan.sqlite"))
	digest := strings.Repeat("a", 64)
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/tags" {
			http.Error(w, "unexpected runtime request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"name": "fixture:v2", "digest": "sha256:" + digest}}})
	}))
	defer runtime.Close()
	settings, err := json.Marshal(map[string]any{"local": map[string]string{"runtime": "ollama", "endpoint": runtime.URL, "model": "fixture:v2"}, "keychain_account": "private-account"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "model-settings.json"), settings, 0o600); err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(dir, "fixture.txt")
	if err := os.WriteFile(attachment, []byte("a portable attachment"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AddAttachment(ctx, st, attachment); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "portable.linyan")
	out, err := Export(ctx, st, ExportOptions{OutputPath: archive, Passphrase: "archive fixture", ExcludeAttachments: true})
	if err != nil || out.ExcludedAttachmentCount != 1 || len(out.ModelInventory) != 1 {
		t.Fatalf("export = %+v, %v", out, err)
	}
	entry := out.ModelInventory[0]
	if entry.ID != "fixture:v2" || entry.Version != "v2" || entry.SHA256 != digest || entry.Acquisition != "ollama_reference_or_local_model_package" {
		t.Fatalf("model inventory = %+v", entry)
	}
	preview, err := Inspect(ctx, archive, "archive fixture", nil)
	if err != nil || preview.AttachmentCount != 0 || preview.ExcludedAttachmentCount != 1 || len(preview.ModelInventory) != 1 || preview.ModelInventory[0] != entry {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	manifest, files, err := readAndVerifyArchive(ctx, archive, "archive fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(manifest)
	if err != nil || strings.Contains(string(encoded), runtime.URL) || strings.Contains(string(encoded), "private-account") {
		t.Fatalf("manifest exposed device settings: %v", err)
	}
	for name, data := range files {
		if strings.Contains(string(data), runtime.URL) || strings.Contains(string(data), "private-account") {
			t.Fatalf("archive entry %s exposed device settings", name)
		}
	}
}

func TestV07ArchiveKeepsSkillBranchesAndFeedbackDeletion(t *testing.T) {
	ctx := context.Background()
	source := openBackupTestStore(t, ":memory:")
	registry := skills.NewRegistry(source, nil)
	if err := registry.SeedBuiltins(ctx); err != nil {
		t.Fatal(err)
	}
	baseline, err := registry.Get(ctx, "weekly-report")
	if err != nil || baseline == nil {
		t.Fatalf("baseline skill = %+v, %v", baseline, err)
	}
	revision := *baseline
	revision.Version = "1.0.0-custom"
	revision.Body += "\nCheck risk evidence before listing changes."
	if err := registry.Upsert(ctx, revision); err != nil {
		t.Fatal(err)
	}
	before, err := registry.ListVersions(ctx, revision.ID)
	if err != nil || len(before.Versions) != 2 {
		t.Fatalf("source versions = %+v, %v", before, err)
	}
	const scope = "project:assets-c"
	mem := memory.New(source)
	fact, err := mem.AddNode(ctx, core.MemoryNode{ID: "source-fact", Scope: scope, Text: "Revision context", Confirmed: true})
	if err != nil {
		t.Fatal(err)
	}
	procedure, err := mem.AddNode(ctx, core.MemoryNode{ID: "derived-procedure", Scope: scope, Kind: core.MemoryProcedural, Text: "Derived procedure", Confirmed: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.AddEdge(ctx, core.MemoryEdge{FromID: fact.ID, ToID: procedure.ID, Type: core.EdgeDistill}); err != nil {
		t.Fatal(err)
	}
	if err := source.UpsertEvalCase(ctx, store.EvalCaseRecord{ID: "linked-eval", Scope: scope, SourceMemoryIDs: []string{procedure.ID}}); err != nil {
		t.Fatal(err)
	}
	feedback := learning.FeedbackEvent{ID: "feedback-unique", Scope: scope, TaskKind: "weekly_report", ModelID: "model-fixture", ModelVersion: "identified-2", SourceMemoryID: procedure.ID,
		ChosenID: "chosen", Attribution: learning.AttrAccepted, Accepted: true}
	if err := learning.New(source).RecordFeedback(ctx, feedback); err != nil {
		t.Fatal(err)
	}
	if err := learning.New(source).RecordExecution(ctx, learning.ExecutionEvent{ProjectID: "assets-c", TaskID: "task-fixture", RevisionID: 1,
		StepID: "draft", Role: "author", ModelID: feedback.ModelID, Kind: learning.ExecutionExecuted, Condition: "version_comparison", InputDigest: learning.ExecutionDigest([]byte("input")),
		OutputDigest: learning.ExecutionDigest([]byte("output")), SourceIDs: []string{"memory:" + procedure.ID}}); err != nil {
		t.Fatal(err)
	}
	const passphrase = "v07-portable-test"
	dir := t.TempDir()
	write := func(name string) string {
		t.Helper()
		p := filepath.Join(dir, name+".linyan")
		if _, err := Export(ctx, source, ExportOptions{OutputPath: p, Passphrase: passphrase, SnapshotID: name}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	original, duplicate, olderUnseen := write("original"), write("duplicate"), write("older-unseen")
	impact, err := mem.ForgetWithImpact(ctx, fact.ID, "user_requested")
	if err != nil || len(impact.MemoryIDs) != 2 || impact.FeedbackCount != 1 || impact.EvalCaseCount != 1 || impact.EdgeCount != 1 {
		t.Fatalf("forget impact = %+v, %v", impact, err)
	}
	deleted := write("deleted")
	for _, initialized := range []bool{false, true} {
		name := "empty"
		if initialized {
			name = "initialized"
		}
		t.Run(name, func(t *testing.T) {
			target := openBackupTestStore(t, ":memory:")
			reg := skills.NewRegistry(target, nil)
			if initialized {
				if err := reg.SeedBuiltins(ctx); err != nil {
					t.Fatal(err)
				}
			}
			preview, err := Inspect(ctx, original, passphrase, target)
			if err != nil || preview.FeedbackCount != 2 || (len(preview.SkillConflicts) == 1) != initialized {
				t.Fatalf("preview = %+v, %v", preview, err)
			}
			if initialized && (preview.SkillConflicts[0].Incoming.Skill.Body != revision.Body || preview.SkillConflicts[0].Current.Skill.Body != baseline.Body) {
				t.Fatalf("preview conflict = %+v", preview.SkillConflicts[0])
			}
			opts := RestoreOptions{Passphrase: passphrase, AllowResurrectForgotten: true, ExpectedSnapshotID: "different-snapshot"}
			if _, err := Restore(ctx, target, original, opts); !errors.Is(err, ErrSnapshotChanged) {
				t.Fatalf("restore of an archive other than the preview = %v", err)
			}
			if applied, err := target.HasLegacySnapshot(ctx, preview.SnapshotID); err != nil || applied {
				t.Fatalf("snapshot with mismatched preview was applied = %v, %v", applied, err)
			}
			opts.ExpectedSnapshotID = preview.SnapshotID
			if _, err := Restore(ctx, target, original, opts); err != nil {
				t.Fatal(err)
			}
			opts.ExpectedSnapshotID = ""
			current, err := reg.Get(ctx, revision.ID)
			if err != nil || current == nil || current.Enabled != initialized {
				t.Fatalf("restored head = %+v, %v", current, err)
			}
			if !initialized && !errors.Is(reg.SetEnabled(ctx, revision.ID, true), skills.ErrReviewRequired) {
				t.Fatal("restored head could be enabled without reviewing the content digest")
			}
			versions, err := reg.ListVersions(ctx, revision.ID)
			if err != nil || len(versions.Versions) != 2 {
				t.Fatalf("restored revisions = %+v, %v", versions, err)
			}
			for i, want := range before.Versions {
				got := versions.Versions[i]
				if got.Digest != want.Digest || got.ParentDigest != want.ParentDigest || got.Skill.Body != want.Skill.Body || got.Skill.Version != want.Skill.Version {
					t.Fatalf("restored revision = %+v, want %+v", got, want)
				}
			}
			if _, err := reg.ActivateVersion(ctx, revision.ID, before.CurrentDigest, "stale", true); !errors.Is(err, skills.ErrVersionConflict) {
				t.Fatalf("stale activation = %v", err)
			}
			if _, err := reg.ActivateVersion(ctx, revision.ID, before.CurrentDigest, versions.CurrentDigest, true); err != nil {
				t.Fatal(err)
			}
			stable := skills.NewRevision(*baseline, "").Digest
			if _, err := reg.ActivateVersion(ctx, revision.ID, stable, before.CurrentDigest, true); err != nil {
				t.Fatal(err)
			}
			if replay, err := Restore(ctx, target, original, opts); err != nil || !replay.SkippedReplay {
				t.Fatalf("replay = %+v, %v", replay, err)
			}
			if replay, err := Restore(ctx, target, duplicate, opts); err != nil || replay.RestoredFeedback != 0 || replay.RestoredSkillVersions != 0 {
				t.Fatalf("different snapshot with duplicate events and revisions = %+v, %v", replay, err)
			}
			events, err := learning.ExportRoutingFeedback(ctx, target, func(string) bool { return true })
			if err != nil || len(events) != 1 || events[0].ID != feedback.ID || events[0].ModelID != feedback.ModelID || events[0].ModelVersion != feedback.ModelVersion || events[0].Deleted {
				t.Fatalf("portable feedback = %+v, %v", events, err)
			}
			if boost, err := learning.New(target).CandidateOverrideBoost(ctx, scope, feedback.TaskKind, feedback.ChosenID); err != nil || boost != 0 {
				t.Fatalf("imported outcome influenced live routing: %f, %v", boost, err)
			}
			if _, err := Restore(ctx, target, deleted, opts); err != nil {
				t.Fatal(err)
			}
			if old, err := Restore(ctx, target, olderUnseen, opts); err != nil || old.SkippedReplay || old.SkippedTomb != 2 || old.RestoredFeedback != 0 {
				t.Fatalf("previously unseen old snapshot after deletion = %+v, %v", old, err)
			}
			events, err = learning.ExportRoutingFeedback(ctx, target, func(string) bool { return true })
			if err != nil || len(events) != 1 || events[0].ID != feedback.ID || !events[0].Deleted {
				t.Fatalf("feedback deletion = %+v, %v", events, err)
			}
			history, err := learning.ExportExecutionHistory(ctx, target, func(string) bool { return true })
			if err != nil || len(history.Events) != 0 || len(history.SourceDeletions) == 0 {
				t.Fatalf("execution deletion = %+v, %v", history, err)
			}
			evals, err := target.ListEvalCases(ctx)
			if err != nil || len(evals) != 0 {
				t.Fatalf("evaluation survived forgotten source = %+v, %v", evals, err)
			}
		})
	}
}
