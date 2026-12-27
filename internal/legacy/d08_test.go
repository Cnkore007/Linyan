package legacy

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestDesktopMigrationKeepsRulesAndLeavesPermissionsLocal(t *testing.T) {
	ctx := context.Background()
	source := openBackupTestStore(t, ":memory:")
	target := openBackupTestStore(t, filepath.Join(t.TempDir(), "target.sqlite"))
	const scope = "project:d08"
	const passphrase = "archival test passphrase"

	project := core.Project{ID: "project", Scope: scope, Title: "D08", ResolveOnRestore: true}
	task := core.Task{ID: "task", ProjectID: project.ID, Scope: scope, Status: core.TaskStatusRunning,
		Revision: 2, ActiveRunID: "source-run", Metadata: map[string]any{"local_sources": []string{"/old-machine/private"}}}
	action := core.Action{ID: "submitted", TaskID: task.ID, RunID: task.ActiveRunID, TaskRevision: task.Revision,
		Operation: "send", AccountRef: "old-service-account", Replayable: true, State: core.ActionSubmitted}
	policy := core.Policy{ID: "policy", Scope: scope, AllowUpload: true, AllowPaidCall: true, AllowDownload: true,
		ForbiddenActions: []string{"publish"}, ForbiddenTerms: []string{"private"}}
	rule := core.MemoryNode{ID: "rule", Scope: scope, Kind: core.MemorySemantic, Confirmed: true,
		Result: "confirmed_rule", Version: 1, Text: "Keep release evidence"}
	adoption := core.MemoryNode{ID: "adoption", Scope: scope, Kind: core.MemoryEpisodic, Confirmed: true,
		Result: "artifact_adopted", Text: "Approved draft", ArtifactID: "draft", Metadata: map[string]any{"artifact_version": 2}}
	draft := core.Artifact{ID: "draft", Scope: scope, TaskID: task.ID, Version: 2, Content: "Approved report"}
	digest := sha256.Sum256([]byte(draft.Content))
	draft.ContentSHA256 = hex.EncodeToString(digest[:])
	adoption.Metadata["task_id"] = task.ID
	adoption.Metadata["content_sha256"] = draft.ContentSHA256
	for _, err := range []error{
		source.UpsertProject(ctx, project), source.UpsertTask(ctx, task), source.UpsertAction(ctx, action), source.UpsertPolicy(ctx, policy),
		source.UpsertMemoryNode(ctx, rule), source.UpsertMemoryNode(ctx, adoption), source.UpsertArtifact(ctx, draft),
		skills.NewRegistry(source, nil).Upsert(ctx, skills.Skill{ID: "custom", Scope: scope, Enabled: true, SourcePath: "/old-machine/SKILL.md"}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := source.ApplyDraftEdits(ctx, task.ID, task.Revision, []store.DraftEdit{{
		ArtifactID: draft.ID, ExpectedVersion: draft.Version, Content: "Later draft revision",
	}}, ""); err != nil {
		t.Fatal(err)
	}
	pending := action
	pending.ID, pending.State = "reserved", core.ActionReserved
	if err := source.UpsertAction(ctx, pending); err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(t.TempDir(), "evidence.txt")
	if err := os.WriteFile(attachment, []byte("Opt-in evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AddAttachment(ctx, source, attachment); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "workspace.linyan")
	if _, err := Export(ctx, source, ExportOptions{OutputPath: archive, Passphrase: passphrase, ExcludeAttachments: true}); err != nil {
		t.Fatal(err)
	}
	preview, err := Inspect(ctx, archive, passphrase, target)
	if err != nil || !preview.Encrypted || preview.PayloadBytes == 0 || preview.AttachmentCount != 0 || preview.AttachmentBytes != 0 || preview.ReceiptCount != 2 || preview.ArtifactVersionCount != 1 {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if existing, err := target.GetTask(ctx, task.ID); err != nil || existing != nil {
		t.Fatalf("preview changed target: %+v, %v", existing, err)
	}
	result, err := Restore(ctx, target, archive, RestoreOptions{Passphrase: passphrase})
	if err != nil || result.RestoredNodes != 2 || result.RestoredArts != 1 || result.PendingActions != 0 {
		t.Fatalf("restore = %+v, %v", result, err)
	}
	restoredTask, err := target.GetTask(ctx, task.ID)
	if err != nil || restoredTask == nil || restoredTask.Status != core.TaskStatusPaused || restoredTask.ActiveRunID != "" || len(restoredTask.Metadata) != 0 {
		t.Fatalf("restored task = %+v, %v", restoredTask, err)
	}
	for id, state := range map[string]core.ActionState{action.ID: core.ActionUnknown, pending.ID: core.ActionInvalidated} {
		restored, err := target.GetAction(ctx, id)
		if err != nil || restored == nil || restored.Replayable || restored.AccountRef != "" || restored.State != state {
			t.Fatalf("restored action = %+v, %v", restored, err)
		}
	}
	waiting, err := target.ListWaitingItems(ctx, true)
	if err != nil || len(waiting) != 1 || waiting[0].Scope != scope || waiting[0].Kind != "reconcile_receipt" {
		t.Fatalf("restored reviews = %+v, %v", waiting, err)
	}
	restoredPolicies, err := target.ListPolicies(ctx, scope)
	if err != nil || len(restoredPolicies) != 1 || restoredPolicies[0].AllowUpload || restoredPolicies[0].AllowPaidCall || restoredPolicies[0].AllowDownload || len(restoredPolicies[0].ForbiddenActions) != 1 {
		t.Fatalf("restored policies = %+v, %v", restoredPolicies, err)
	}
	restoredSkill, err := skills.NewRegistry(target, nil).Get(ctx, "custom")
	if err != nil || restoredSkill == nil || restoredSkill.Enabled || !restoredSkill.ScriptsDisabled || restoredSkill.SourcePath != "" {
		t.Fatalf("restored skill = %+v, %v", restoredSkill, err)
	}
	if restored, err := target.GetMemoryNode(ctx, rule.ID); err != nil || restored == nil || !restored.Confirmed || restored.Text != rule.Text {
		t.Fatalf("restored rule = %+v, %v", restored, err)
	}
	history, err := target.GetDraftHistory(ctx, task.ID, draft.ID)
	if err != nil || len(history.Versions) != 2 || history.Versions[0].Content != "Later draft revision" || history.Versions[1].Content != draft.Content || history.Versions[1].Version != draft.Version {
		t.Fatalf("pinned draft version missing = %+v, %v", history, err)
	}
	if pin, err := target.GetMemoryNode(ctx, adoption.ID); err != nil || pin == nil || pin.Metadata["content_sha256"] != draft.ContentSHA256 {
		t.Fatalf("adoption pin = %+v, %v", pin, err)
	}
	if replay, err := Restore(ctx, target, archive, RestoreOptions{Passphrase: passphrase}); err != nil || !replay.SkippedReplay {
		t.Fatalf("duplicate restore = %+v, %v", replay, err)
	}
}

func TestRestoreIssuesTombstonesAcrossDifferentSnapshots(t *testing.T) {
	ctx := context.Background()
	source := openBackupTestStore(t, ":memory:")
	target := openBackupTestStore(t, ":memory:")
	const scope = "project:tombstones"
	episode := core.MemoryNode{ID: "episode", Kind: core.MemoryEpisodic, Scope: scope, Text: "Original correction"}
	rule := core.MemoryNode{ID: "derived-rule", Kind: core.MemorySemantic, Scope: scope, Confirmed: true,
		Result: "confirmed_rule", Text: "derived correction rule", Metadata: map[string]any{"correction_episode_id": episode.ID}}
	for _, node := range []core.MemoryNode{episode, rule} {
		if err := source.UpsertMemoryNode(ctx, node); err != nil {
			t.Fatal(err)
		}
	}
	archive := func(name string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name+".linyan")
		if _, err := Export(ctx, source, ExportOptions{OutputPath: path, SnapshotID: name}); err != nil {
			t.Fatal(err)
		}
		return path
	}
	old, duplicateOld := archive("old"), archive("another-old")
	if _, err := Restore(ctx, target, old, RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := source.ForgetMemoryNode(ctx, episode.ID, "forgotten"); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, target, archive("deleted"), RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	if result, err := Restore(ctx, target, duplicateOld, RestoreOptions{}); err != nil || result.SkippedTomb != 2 {
		t.Fatalf("older snapshot = %+v, %v", result, err)
	}
	for _, id := range []string{episode.ID, rule.ID} {
		if found, err := target.GetMemoryNode(ctx, id); err != nil || found != nil {
			t.Fatalf("forgotten memory = %+v, %v", found, err)
		}
		var indexed int
		if err := target.Queries().QueryRowContext(ctx, `SELECT count(*) FROM memory_fts WHERE node_id = ?`, id).Scan(&indexed); err != nil || indexed != 0 {
			t.Fatalf("forgotten memory index count = %d, %v", indexed, err)
		}
	}
}

func TestRestoreRejectsAuthenticatedMalformedRecords(t *testing.T) {
	ctx := context.Background()
	source := openBackupTestStore(t, ":memory:")
	target := openBackupTestStore(t, ":memory:")
	const entry = "memory/nodes.json"
	const passphrase = "record validation test passphrase"
	invalid := []byte(`[{"id": "malformed", "confirmed": "yes"}]`)
	digest := sha256.Sum256(invalid)
	manifest := Manifest{Format: FormatName, FormatVersion: FormatVersion, SnapshotID: "malformed", Encrypted: true,
		Files: []ManifestFile{{Path: entry, Bytes: int64(len(invalid)), SHA256: hex.EncodeToString(digest[:])}}}
	path := filepath.Join(t.TempDir(), "malformed.linyan")
	if _, err := writeStreamArchive(ctx, source, ExportOptions{OutputPath: path, Passphrase: passphrase}, manifest, []archiveFile{{path: entry, data: invalid}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(ctx, path, passphrase, target); !errors.Is(err, ErrIntegrityMismatch) {
		t.Fatalf("inspect error = %v", err)
	}
	if _, err := Restore(ctx, target, path, RestoreOptions{Passphrase: passphrase}); !errors.Is(err, ErrIntegrityMismatch) {
		t.Fatalf("restore error = %v", err)
	}
	if alreadyImported, err := target.HasLegacySnapshot(ctx, manifest.SnapshotID); err != nil || alreadyImported {
		t.Fatalf("invalid snapshot recorded = %v, %v", alreadyImported, err)
	}
}

func TestOpeningPreDesktopWorkspaceRetainsRetiredRecords(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "previous.sqlite")
	before, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	const legacyRows = `
CREATE TABLE IF NOT EXISTS entitlements (
	id TEXT PRIMARY KEY,
	provider TEXT NOT NULL,
	product TEXT NOT NULL,
	plan_name TEXT NOT NULL,
	entry_type TEXT NOT NULL,
	verification_state TEXT NOT NULL,
	billing_entity TEXT NOT NULL,
	payment_model TEXT NOT NULL,
	prepaid_active INTEGER NOT NULL DEFAULT 0,
	quota_pool_id TEXT NOT NULL,
	remaining_units INTEGER,
	unit_name TEXT NOT NULL DEFAULT '',
	expires_at TEXT,
	evidence_at TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT '',
	fetched_at TEXT,
	effective_at TEXT,
	evidence_meta_json TEXT NOT NULL DEFAULT '{}',
	notes TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS entitlement_reservations (
	action_id TEXT PRIMARY KEY,
	pool_id TEXT NOT NULL,
	amount INTEGER NOT NULL,
	state TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ent_res_pool ON entitlement_reservations(pool_id);


INSERT INTO entitlements (id, provider, product, plan_name, entry_type, verification_state,
 billing_entity, payment_model, prepaid_active, quota_pool_id, remaining_units, evidence_at, updated_at)
VALUES ('old-subscription', 'provider', 'product', 'old-plan', 'subscription', 'verified',
 'old-billing', 'prepaid', 1, 'old-pool', 7, '2025-01-01', '2025-01-02');
INSERT INTO entitlement_reservations (action_id, pool_id, amount, state, created_at, updated_at)
VALUES ('old-action', 'old-pool', 3, 'reserved', '2025-01-01', '2025-01-02');
`
	if _, err := before.DB().ExecContext(ctx, legacyRows); err != nil {
		before.Close()
		t.Fatal(err)
	}
	if err := before.UpsertMemoryNode(ctx, core.MemoryNode{ID: "old-rule", Scope: "personal", Kind: core.MemorySemantic, Confirmed: true, Title: "已确认规则", Text: "旧工作区规则"}); err != nil {
		before.Close()
		t.Fatal(err)
	}
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}
	after := openBackupTestStore(t, path)
	var plan, state string
	var remaining, amount int
	if err := after.Queries().QueryRowContext(ctx, `SELECT plan_name, remaining_units FROM entitlements WHERE id = 'old-subscription'`).Scan(&plan, &remaining); err != nil || plan != "old-plan" || remaining != 7 {
		t.Fatalf("legacy account row = %s, %d, %v", plan, remaining, err)
	}
	if err := after.Queries().QueryRowContext(ctx, `SELECT state, amount FROM entitlement_reservations WHERE action_id = 'old-action'`).Scan(&state, &amount); err != nil || state != "reserved" || amount != 3 {
		t.Fatalf("legacy reservation = %s, %d, %v", state, amount, err)
	}
	if rule, err := after.GetMemoryNode(ctx, "old-rule"); err != nil || rule == nil || !rule.Confirmed || rule.Text != "旧工作区规则" {
		t.Fatalf("legacy rule = %+v, %v", rule, err)
	}
	archive := filepath.Join(t.TempDir(), "upgraded.linyan")
	if _, err := Export(ctx, after, ExportOptions{OutputPath: archive, Passphrase: "legacy migration test"}); err != nil {
		t.Fatal(err)
	}
	target := openBackupTestStore(t, ":memory:")
	if _, err := Restore(ctx, target, archive, RestoreOptions{Passphrase: "legacy migration test"}); err != nil {
		t.Fatal(err)
	}
	var retired string
	err = target.Queries().QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE name IN ('entitlements', 'entitlement_reservations')`).Scan(&retired)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("retired local tables transferred: %s, %v", retired, err)
	}
}

func TestStorageLimitLeavesExistingWorkspaceIntact(t *testing.T) {
	ctx := context.Background()
	source := openBackupTestStore(t, ":memory:")
	target := openBackupTestStore(t, filepath.Join(t.TempDir(), "limited.sqlite"))
	existing := core.MemoryNode{ID: "existing", Text: "existing target data", Scope: "personal", Kind: core.MemorySemantic}
	if err := target.UpsertMemoryNode(ctx, existing); err != nil {
		t.Fatal(err)
	}
	var pages int
	if err := target.Queries().QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if err := target.Queries().QueryRowContext(ctx, fmt.Sprintf(`PRAGMA max_page_count = %d`, pages)).Scan(&pages); err != nil {
		t.Fatal(err)
	}
	attachment := filepath.Join(t.TempDir(), "large.bin")
	if err := os.WriteFile(attachment, make([]byte, 2*1024*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AddAttachment(ctx, source, attachment); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "large.linyan")
	if _, err := Export(ctx, source, ExportOptions{OutputPath: archive, SnapshotID: "too-large"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, target, archive, RestoreOptions{}); err == nil {
		t.Fatal("archive exceeded the database storage budget")
	}
	if node, err := target.GetMemoryNode(ctx, existing.ID); err != nil || node == nil || node.Text != existing.Text {
		t.Fatalf("existing workspace data = %+v, %v", node, err)
	}
	if attachments, err := target.ListLegacyAttachments(ctx); err != nil || len(attachments) != 0 {
		t.Fatalf("partial attachments = %+v, %v", attachments, err)
	}
	if imported, err := target.HasLegacySnapshot(ctx, "too-large"); err != nil || imported {
		t.Fatalf("failed snapshot was recorded = %v, %v", imported, err)
	}
}
