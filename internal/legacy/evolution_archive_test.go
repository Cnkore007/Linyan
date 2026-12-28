package legacy

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/eval"
	"github.com/Cnkore007/Linyan/internal/learning"
)

func TestV07ArchiveRestoresEvolutionOnlyAsDeletableHistory(t *testing.T) {
	ctx := context.Background()
	source := openBackupTestStore(t, ":memory:")
	const project = "project-replay-test"
	const scope = "project:" + project
	const sensitive = "/private/weekly/customer"
	const passphrase = "evolution archive fixture"
	const replayID = "rsi-replay-fixture"
	digest := learning.ExecutionDigest([]byte("verified output"))
	replay := eval.ReplayRecord{ID: replayID, State: eval.ReplayProvisional, Decision: eval.ReplayEligible,
		Program: learning.WeeklyProgramVersion, Selected: learning.WeeklyGeneral, CreatedAt: time.Now().UTC(), Diff: sensitive}
	var err error
	replay.Proposals, err = learning.ParseEvolutionProposals(`{"general":{"type":"workflow_template","operation":"review_risks"},"domain":{"type":"scoped_memory","operation":"reuse_adopted_layout"}}`)
	if err != nil {
		t.Fatal(err)
	}
	replay.Variants = []eval.ReplayVariant{
		{Name: learning.WeeklyBaseline, Category: "no_change"},
		{Name: learning.WeeklyGeneral, Category: learning.WorkflowCandidate, Operations: []string{learning.ProposalReviewRisks}},
		{Name: learning.WeeklyDomain, Category: "scoped_memory", Operations: []string{learning.ProposalReuseAdoptedLayout}},
		{Name: learning.WeeklyComposite, Category: learning.WorkflowCandidate, Operations: []string{learning.ProposalReviewRisks, learning.ProposalReuseAdoptedLayout}},
	}
	for index, id := range []string{"task-dev", "task-holdout-a", "task-holdout-b"} {
		if err := source.UpsertTask(ctx, core.Task{ID: id, Scope: scope, Kind: core.TaskKindWeeklyReport, Status: core.TaskStatusCompleted}); err != nil {
			t.Fatal(err)
		}
		for i := range replay.Variants {
			for round := 1; round <= 2; round++ {
				check := eval.ReplayCheck{CaseID: id, Holdout: index > 0, Round: round, Passed: true, ExecutionRef: digest, VerificationRef: digest}
				if i == 0 {
					check.Passed = false
					check.Defects = []string{"confirmed_weekly_layout"}
				}
				replay.Variants[i].Checks = append(replay.Variants[i].Checks, check)
			}
		}
	}
	body, err := json.Marshal(struct {
		eval.ReplayRecord
		Manifest []string `json:"manifest"`
		Customer string   `json:"customer"`
		Permit   string   `json:"permit"`
	}{replay, []string{sensitive}, sensitive, sensitive})
	if err != nil {
		t.Fatal(err)
	}
	sourceID := "memory:replay-source"
	sources, err := json.Marshal([]string{learning.EvolutionSourceDigest(sourceID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Queries().ExecContext(ctx, `INSERT INTO evolution_replays
		(id, project_id, state, source_digests_json, replay_json, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		replayID, project, replay.State, string(sources), string(body), replay.CreatedAt.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(snapshot string, scopes ...string) string {
		t.Helper()
		path := filepath.Join(dir, snapshot+".linyan")
		if _, err := Export(ctx, source, ExportOptions{OutputPath: path, SnapshotID: snapshot, Passphrase: passphrase, Scopes: scopes}); err != nil {
			t.Fatal(err)
		}
		return path
	}
	archive := write("replay", scope)
	_, files, err := readAndVerifyArchive(ctx, archive, passphrase, nil)
	if err != nil {
		t.Fatal(err)
	}
	content := string(files["learning/evolution_replays.json"])
	if content == "" || strings.Contains(content, sensitive) || strings.Contains(content, `"manifest"`) || strings.Contains(content, `"customer"`) || strings.Contains(content, `"permit"`) {
		t.Fatal("missing replay projection or local replay data leaked into the archive")
	}
	preview, err := Inspect(ctx, write("personal", "personal"), passphrase, nil)
	if err != nil || preview.EvolutionReplayCount != 0 {
		t.Fatalf("personal archive replay count = %d, %v", preview.EvolutionReplayCount, err)
	}

	target := openBackupTestStore(t, ":memory:")
	preview, err = Inspect(ctx, archive, passphrase, target)
	if err != nil || preview.EvolutionReplayCount != 1 {
		t.Fatalf("archive replay count = %d, %v", preview.EvolutionReplayCount, err)
	}
	options := RestoreOptions{Passphrase: passphrase}
	result, err := Restore(ctx, target, archive, options)
	if err != nil || result.RestoredEvolutionReplays != 1 {
		t.Fatalf("restored replay count = %d, %v", result.RestoredEvolutionReplays, err)
	}
	harness := eval.NewHarness(target)
	view, err := harness.Evolution(ctx, project)
	if err != nil || len(view.Replays) != 1 {
		t.Fatalf("restored history = %+v, %v", view.Replays, err)
	}
	got := view.Replays[0]
	if got.ID != replay.ID || got.State != archivedEvolutionState || got.HistoricalState != eval.ReplayProvisional ||
		got.Decision != replay.Decision || got.Selected != replay.Selected || len(got.Variants[0].Checks) != 6 ||
		!slices.Equal(got.Proposals, replay.Proposals) || got.Diff != "标注缺少回执或来源冲突。" {
		t.Fatalf("restored replay = %+v", got)
	}
	if _, err := harness.SetWeeklyTrial(ctx, project, replay.ID, true, true); !errors.Is(err, eval.ErrReplayTransition) {
		t.Fatalf("enable archived replay = %v", err)
	}
	var pending int
	if err := target.Queries().QueryRowContext(ctx, `SELECT count(*) FROM waiting_items WHERE kind = 'evolution_trial'`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending trial count = %d, %v", pending, err)
	}
	if _, err := Restore(ctx, target, archive, options); err != nil {
		t.Fatal(err)
	}
	duplicate := write("duplicate", scope)
	if result, err := Restore(ctx, target, duplicate, options); err != nil || result.RestoredEvolutionReplays != 0 {
		t.Fatalf("duplicate replay count = %d, %v", result.RestoredEvolutionReplays, err)
	}
	if _, err := source.Queries().ExecContext(ctx, `UPDATE evolution_replays SET state = ? WHERE id = ?`, eval.ReplayRolledBack, replay.ID); err != nil {
		t.Fatal(err)
	}
	conflicting := write("conflicting", scope)
	preview, err = Inspect(ctx, conflicting, passphrase, target)
	if err != nil || !slices.Contains(preview.Conflicts, "周报复盘冲突："+replay.ID) {
		t.Fatalf("conflict preview = %+v, %v", preview.Conflicts, err)
	}
	if result, err := Restore(ctx, target, conflicting, options); err != nil || result.RestoredEvolutionReplays != 1 || len(result.ConflictsKept) != 1 {
		t.Fatalf("conflicting replay = %+v, %v", result, err)
	}
	view, err = harness.Evolution(ctx, project)
	if err != nil || len(view.Replays) != 2 || !hasArchivedReplayState(view.Replays, eval.ReplayRolledBack) ||
		!hasArchivedReplayState(view.Replays, eval.ReplayProvisional) {
		t.Fatalf("replay branch missing = %+v, %v", view.Replays, err)
	}
	if result, err := Restore(ctx, target, write("conflict-duplicate", scope), options); err != nil || result.RestoredEvolutionReplays != 0 {
		t.Fatalf("duplicate replay branch = %+v, %v", result, err)
	}
	if err := learning.New(source).ForgetExecutionSource(ctx, project, sourceID); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, target, write("deleted", scope), options); err != nil {
		t.Fatal(err)
	}
	// An older unseen copy must also respect the already imported deletion.
	beforeDeletion := openBackupTestStore(t, ":memory:")
	if _, err := Restore(ctx, beforeDeletion, archive, options); err != nil {
		t.Fatal(err)
	}
	older := filepath.Join(dir, "older.linyan")
	if _, err := Export(ctx, beforeDeletion, ExportOptions{OutputPath: older, SnapshotID: "older", Passphrase: passphrase}); err != nil {
		t.Fatal(err)
	}
	preview, err = Inspect(ctx, older, passphrase, nil)
	if err != nil || preview.EvolutionReplayCount != 1 {
		t.Fatalf("re-exported history count = %d, %v", preview.EvolutionReplayCount, err)
	}
	if result, err := Restore(ctx, target, older, options); err != nil || result.RestoredEvolutionReplays != 0 {
		t.Fatalf("deleted replay restored = %d, %v", result.RestoredEvolutionReplays, err)
	}
	view, err = harness.Evolution(ctx, project)
	if err != nil || len(view.Replays) != 0 {
		t.Fatalf("forgotten replay remains = %+v, %v", view.Replays, err)
	}
}

func hasArchivedReplayState(records []eval.ReplayRecord, historicalState string) bool {
	for _, record := range records {
		if record.State == archivedEvolutionState && record.HistoricalState == historicalState {
			return true
		}
	}
	return false
}
