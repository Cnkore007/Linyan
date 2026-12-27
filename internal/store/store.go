package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	_ "modernc.org/sqlite"
)

// Store is the single-writer SQLite + FTS5 persistence layer for a Linyan personal space.
type Store struct {
	db     SQLQueries
	path   string
	memory bool
}

// NewID generates a compact time-ordered random identifier with prefix.
func NewID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%d-%s", prefix, time.Now().UTC().UnixMilli(), hex.EncodeToString(b))
}

// Open initializes a SQLite database at path (or ":memory:" for ephemeral tests).
// Always caps open connections to 1 to guarantee single-writer consistency and avoid SQLITE_BUSY.
func Open(path string) (*Store, error) {
	isMem := path == "" || path == ":memory:"
	dsn := ":memory:"
	if !isMem {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("store: mkdir %s: %w", filepath.Dir(path), err)
		}
		dsn = path
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if _, err := db.Exec(`PRAGMA busy_timeout = 5000;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: pragma busy_timeout: %w", err)
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = ON;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: pragma foreign_keys: %w", err)
	}
	if !isMem {
		if _, err := db.Exec(`PRAGMA journal_mode = WAL;`); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("store: pragma journal_mode: %w", err)
		}
		if _, err := db.Exec(`PRAGMA synchronous = FULL;`); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("store: pragma synchronous: %w", err)
		}
	}

	if _, err := db.Exec(schemaSQL + draftEditSchema + externalRecoverySchema + localModelSchema + weeklyReviewSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: migrate schema: %w", err)
	}
	if err := migrateEvidenceVersions(context.Background(), db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: migrate evidence versions: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_meta(key, value) VALUES ('version', '1')`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: set schema version: %w", err)
	}

	return &Store{db: db, path: path, memory: isMem}, nil
}

// DB exposes the underlying *sql.DB for specialized package queries.
func (s *Store) DB() *sql.DB { return s.db.(*sql.DB) }

// SQLQueries is the query surface shared by a store and its transactional view.
type SQLQueries interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Queries returns the store's current database or transaction.
func (s *Store) Queries() SQLQueries { return s.db }

// Transaction runs the supplied work atomically against a transaction-bound store.
func (s *Store) Transaction(ctx context.Context, fn func(*Store) error) error {
	tx, err := s.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	view := *s
	view.db = tx
	if err := fn(&view); err != nil {
		return err
	}
	return tx.Commit()
}

// Path returns the filesystem path (or ":memory:").
func (s *Store) Path() string { return s.path }

// Close cleanly closes the SQLite connection.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.DB().Close()
}

// ConsistentSnapshotSQLite writes a consistent backup copy using VACUUM INTO
// rather than raw-copying a live WAL database file.
func (s *Store) ConsistentSnapshotSQLite(ctx context.Context, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return err
	}
	_ = os.Remove(destPath)
	_, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, destPath)
	return err
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func formatTimePtr(t *time.Time) sql.NullString {
	if t == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: t.UTC().Format(time.RFC3339Nano), Valid: true}
}

func parseTime(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t
	}
	t, _ := time.Parse(time.RFC3339, v)
	return t
}

func parseTimePtr(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t := parseTime(ns.String)
	if t.IsZero() {
		return nil
	}
	return &t
}

func mustJSON(v any, fallback string) string {
	if v == nil {
		return fallback
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fallback
	}
	return string(b)
}

func fromJSON(s string, dst any) {
	if s == "" {
		return
	}
	_ = json.Unmarshal([]byte(s), dst)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// --- Persona ---

func (s *Store) UpsertPersona(ctx context.Context, p core.Persona) error {
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO personas(id, version, name, style, tone, proactivity, interrupt_rule, objection_rule, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			version=excluded.version, name=excluded.name, style=excluded.style, tone=excluded.tone,
			proactivity=excluded.proactivity, interrupt_rule=excluded.interrupt_rule,
			objection_rule=excluded.objection_rule, updated_at=excluded.updated_at`,
		p.ID, p.Version, p.Name, p.Style, p.Tone, p.Proactivity, p.InterruptRule, p.ObjectionRule, formatTime(p.UpdatedAt),
	)
	return err
}

func (s *Store) GetDefaultPersona(ctx context.Context) (*core.Persona, error) {
	var p core.Persona
	var updated string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, version, name, style, tone, proactivity, interrupt_rule, objection_rule, updated_at
		FROM personas ORDER BY updated_at DESC LIMIT 1`).
		Scan(&p.ID, &p.Version, &p.Name, &p.Style, &p.Tone, &p.Proactivity, &p.InterruptRule, &p.ObjectionRule, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.UpdatedAt = parseTime(updated)
	return &p, nil
}

// --- Projects ---

func (s *Store) UpsertProject(ctx context.Context, p core.Project) error {
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO projects(id, version, title, scope, resource_alias, resolve_on_restore, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			version=excluded.version, title=excluded.title, scope=excluded.scope,
			resource_alias=excluded.resource_alias, resolve_on_restore=excluded.resolve_on_restore`,
		p.ID, p.Version, p.Title, p.Scope, p.ResourceAlias, boolInt(p.ResolveOnRestore), formatTime(p.CreatedAt),
	)
	return err
}

func (s *Store) ListProjects(ctx context.Context) ([]core.Project, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, version, title, scope, resource_alias, resolve_on_restore, created_at
		FROM projects ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Project
	for rows.Next() {
		var p core.Project
		var rr int
		var created string
		if err := rows.Scan(&p.ID, &p.Version, &p.Title, &p.Scope, &p.ResourceAlias, &rr, &created); err != nil {
			return nil, err
		}
		p.ResolveOnRestore = rr != 0
		p.CreatedAt = parseTime(created)
		out = append(out, p)
	}
	return out, rows.Err()
}

// --- Policies ---

func (s *Store) UpsertPolicy(ctx context.Context, p core.Policy) error {
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = time.Now().UTC()
	}
	if p.Version <= 0 {
		p.Version = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO policies(id, scope, version, allow_upload, allow_paid_call, allow_download, local_only,
			budget_cap_cents, forbidden_actions_json, forbidden_terms_json, prefer_order_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			scope=excluded.scope, version=excluded.version, allow_upload=excluded.allow_upload,
			allow_paid_call=excluded.allow_paid_call, allow_download=excluded.allow_download,
			local_only=excluded.local_only, budget_cap_cents=excluded.budget_cap_cents,
			forbidden_actions_json=excluded.forbidden_actions_json, forbidden_terms_json=excluded.forbidden_terms_json,
			prefer_order_json=excluded.prefer_order_json, updated_at=excluded.updated_at`,
		p.ID, p.Scope, p.Version, boolInt(p.AllowUpload), boolInt(p.AllowPaidCall), boolInt(p.AllowDownload),
		boolInt(p.LocalOnly), p.BudgetCapCents, mustJSON(p.ForbiddenActions, "[]"),
		mustJSON(p.ForbiddenTerms, "[]"), mustJSON(p.PreferOrder, "[]"), formatTime(p.UpdatedAt),
	)
	return err
}

func (s *Store) ListPolicies(ctx context.Context, scopes ...string) ([]core.Policy, error) {
	query := `SELECT id, scope, version, allow_upload, allow_paid_call, allow_download, local_only,
		budget_cap_cents, forbidden_actions_json, forbidden_terms_json, prefer_order_json, updated_at FROM policies`
	var args []any
	if len(scopes) > 0 {
		placeholders := make([]string, len(scopes))
		for i, sc := range scopes {
			placeholders[i] = "?"
			args = append(args, sc)
		}
		query += " WHERE scope IN (" + strings.Join(placeholders, ",") + ")"
	}
	query += " ORDER BY updated_at ASC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Policy
	for rows.Next() {
		var p core.Policy
		var au, ap, ad, lo int
		var fa, ft, po, upd string
		if err := rows.Scan(&p.ID, &p.Scope, &p.Version, &au, &ap, &ad, &lo, &p.BudgetCapCents, &fa, &ft, &po, &upd); err != nil {
			return nil, err
		}
		p.AllowUpload = au != 0
		p.AllowPaidCall = ap != 0
		p.AllowDownload = ad != 0
		p.LocalOnly = lo != 0
		fromJSON(fa, &p.ForbiddenActions)
		fromJSON(ft, &p.ForbiddenTerms)
		fromJSON(po, &p.PreferOrder)
		p.UpdatedAt = parseTime(upd)
		out = append(out, p)
	}
	return out, rows.Err()
}

// --- Tasks ---

func (s *Store) UpsertTask(ctx context.Context, t core.Task) error {
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	if t.Revision <= 0 {
		t.Revision = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO tasks(id, project_id, scope, title, goal, kind, revision, status, acceptance_criteria_json,
			budget_cap_cents, local_only, active_run_id, metadata_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			project_id=excluded.project_id, scope=excluded.scope, title=excluded.title, goal=excluded.goal,
			kind=excluded.kind, revision=excluded.revision, status=excluded.status,
			acceptance_criteria_json=excluded.acceptance_criteria_json, budget_cap_cents=excluded.budget_cap_cents,
			local_only=excluded.local_only, active_run_id=excluded.active_run_id,
			metadata_json=excluded.metadata_json, updated_at=excluded.updated_at`,
		t.ID, t.ProjectID, t.Scope, t.Title, t.Goal, string(t.Kind), t.Revision, string(t.Status),
		mustJSON(t.AcceptanceCriteria, "[]"), t.BudgetCapCents, boolInt(t.LocalOnly), t.ActiveRunID,
		mustJSON(t.Metadata, "{}"), formatTime(t.CreatedAt), formatTime(t.UpdatedAt),
	)
	return err
}

func (s *Store) GetTask(ctx context.Context, id string) (*core.Task, error) {
	var t core.Task
	var kind, status, ac, meta, created, updated string
	var lo int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, project_id, scope, title, goal, kind, revision, status, acceptance_criteria_json,
			budget_cap_cents, local_only, active_run_id, metadata_json, created_at, updated_at
		FROM tasks WHERE id = ?`, id).
		Scan(&t.ID, &t.ProjectID, &t.Scope, &t.Title, &t.Goal, &kind, &t.Revision, &status,
			&ac, &t.BudgetCapCents, &lo, &t.ActiveRunID, &meta, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.Kind = core.TaskKind(kind)
	t.Status = core.TaskStatus(status)
	t.LocalOnly = lo != 0
	fromJSON(ac, &t.AcceptanceCriteria)
	fromJSON(meta, &t.Metadata)
	t.CreatedAt = parseTime(created)
	t.UpdatedAt = parseTime(updated)
	return &t, nil
}

func (s *Store) ListTasks(ctx context.Context) ([]core.Task, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, scope, title, goal, kind, revision, status, acceptance_criteria_json,
			budget_cap_cents, local_only, active_run_id, metadata_json, created_at, updated_at
		FROM tasks ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Task
	for rows.Next() {
		var t core.Task
		var kind, status, ac, meta, created, updated string
		var lo int
		if err := rows.Scan(&t.ID, &t.ProjectID, &t.Scope, &t.Title, &t.Goal, &kind, &t.Revision, &status,
			&ac, &t.BudgetCapCents, &lo, &t.ActiveRunID, &meta, &created, &updated); err != nil {
			return nil, err
		}
		t.Kind = core.TaskKind(kind)
		t.Status = core.TaskStatus(status)
		t.LocalOnly = lo != 0
		fromJSON(ac, &t.AcceptanceCriteria)
		fromJSON(meta, &t.Metadata)
		t.CreatedAt = parseTime(created)
		t.UpdatedAt = parseTime(updated)
		out = append(out, t)
	}
	return out, rows.Err()
}

// --- Runs ---

func (s *Store) UpsertRun(ctx context.Context, r core.Run) error {
	if r.StartedAt.IsZero() {
		r.StartedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runs(id, task_id, task_revision, engine_id, executor_id, epoch, status, handoff_note,
			cost_cents, context_stats_json, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			status=excluded.status, handoff_note=excluded.handoff_note, cost_cents=excluded.cost_cents,
			context_stats_json=excluded.context_stats_json, finished_at=excluded.finished_at`,
		r.ID, r.TaskID, r.TaskRevision, r.EngineID, r.ExecutorID, r.Epoch, string(r.Status), r.HandoffNote,
		r.CostCents, mustJSON(r.ContextStats, "{}"), formatTime(r.StartedAt), formatTimePtr(r.FinishedAt),
	)
	return err
}

func (s *Store) ListRunsByTask(ctx context.Context, taskID string) ([]core.Run, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, task_revision, engine_id, executor_id, epoch, status, handoff_note,
			cost_cents, context_stats_json, started_at, finished_at
		FROM runs WHERE task_id = ? ORDER BY started_at DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Run
	for rows.Next() {
		var r core.Run
		var status, cs, started string
		var finished sql.NullString
		if err := rows.Scan(&r.ID, &r.TaskID, &r.TaskRevision, &r.EngineID, &r.ExecutorID, &r.Epoch,
			&status, &r.HandoffNote, &r.CostCents, &cs, &started, &finished); err != nil {
			return nil, err
		}
		r.Status = core.TaskStatus(status)
		fromJSON(cs, &r.ContextStats)
		r.StartedAt = parseTime(started)
		r.FinishedAt = parseTimePtr(finished)
		out = append(out, r)
	}
	return out, rows.Err()
}

// --- ContextGrants ---

func (s *Store) UpsertGrant(ctx context.Context, g core.ContextGrant) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO context_grants(id, task_id, run_id, task_revision, role, allowed_scopes_json,
			allowed_artifact_ids_json, allowed_actions_json, denied_actions_json, hide_author_claims,
			expires_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			revoked_at=excluded.revoked_at, expires_at=excluded.expires_at`,
		g.ID, g.TaskID, g.RunID, g.TaskRevision, g.Role,
		mustJSON(g.AllowedScopes, "[]"), mustJSON(g.AllowedArtifactIDs, "[]"),
		mustJSON(g.AllowedActions, "[]"), mustJSON(g.DeniedActions, "[]"),
		boolInt(g.HideAuthorClaims), formatTimePtr(g.ExpiresAt), formatTimePtr(g.RevokedAt),
	)
	return err
}

func (s *Store) ListGrantsByTask(ctx context.Context, taskID string) ([]core.ContextGrant, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, run_id, task_revision, role, allowed_scopes_json, allowed_artifact_ids_json,
			allowed_actions_json, denied_actions_json, hide_author_claims, expires_at, revoked_at
		FROM context_grants WHERE task_id = ?`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.ContextGrant
	for rows.Next() {
		var g core.ContextGrant
		var as, aa, act, den string
		var hide int
		var exp, rev sql.NullString
		if err := rows.Scan(&g.ID, &g.TaskID, &g.RunID, &g.TaskRevision, &g.Role, &as, &aa, &act, &den, &hide, &exp, &rev); err != nil {
			return nil, err
		}
		fromJSON(as, &g.AllowedScopes)
		fromJSON(aa, &g.AllowedArtifactIDs)
		fromJSON(act, &g.AllowedActions)
		fromJSON(den, &g.DeniedActions)
		g.HideAuthorClaims = hide != 0
		g.ExpiresAt = parseTimePtr(exp)
		g.RevokedAt = parseTimePtr(rev)
		out = append(out, g)
	}
	return out, rows.Err()
}

// --- Artifacts ---

func (s *Store) UpsertArtifact(ctx context.Context, a core.Artifact) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	if a.Version <= 0 {
		a.Version = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO artifacts(id, task_id, run_id, version, scope, kind, title, content, content_sha256,
			sources_json, accepted, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			title=excluded.title, content=excluded.content, content_sha256=excluded.content_sha256,
			sources_json=excluded.sources_json, accepted=excluded.accepted, version=excluded.version`,
		a.ID, a.TaskID, a.RunID, a.Version, a.Scope, a.Kind, a.Title, a.Content, a.ContentSHA256,
		mustJSON(a.Sources, "[]"), boolInt(a.Accepted), formatTime(a.CreatedAt),
	)
	return err
}

func (s *Store) ListArtifactsByTask(ctx context.Context, taskID string) ([]core.Artifact, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, run_id, version, scope, kind, title, content, content_sha256,
			sources_json, accepted, created_at
		FROM artifacts WHERE task_id = ? ORDER BY version DESC, created_at DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Artifact
	for rows.Next() {
		var a core.Artifact
		var src, created string
		var acc int
		if err := rows.Scan(&a.ID, &a.TaskID, &a.RunID, &a.Version, &a.Scope, &a.Kind, &a.Title,
			&a.Content, &a.ContentSHA256, &src, &acc, &created); err != nil {
			return nil, err
		}
		fromJSON(src, &a.Sources)
		a.Accepted = acc != 0
		a.CreatedAt = parseTime(created)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ListAllArtifacts(ctx context.Context) ([]core.Artifact, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, run_id, version, scope, kind, title, content, content_sha256,
			sources_json, accepted, created_at
		FROM artifacts ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Artifact
	for rows.Next() {
		var a core.Artifact
		var src, created string
		var acc int
		if err := rows.Scan(&a.ID, &a.TaskID, &a.RunID, &a.Version, &a.Scope, &a.Kind, &a.Title,
			&a.Content, &a.ContentSHA256, &src, &acc, &created); err != nil {
			return nil, err
		}
		fromJSON(src, &a.Sources)
		a.Accepted = acc != 0
		a.CreatedAt = parseTime(created)
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- Evidences ---

func (s *Store) InsertEvidence(ctx context.Context, e core.Evidence) error {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT OR REPLACE INTO evidences(id, task_id, run_id, artifact_id, artifact_version, artifact_content_sha256, check_method, input_digest,
			observations_json, unverified_items_json, findings_json, verdict, independent_review, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.TaskID, e.RunID, e.ArtifactID, e.ArtifactVersion, e.ArtifactContentSHA256, e.CheckMethod, e.InputDigest,
		mustJSON(e.Observations, "[]"), mustJSON(e.UnverifiedItems, "[]"),
		mustJSON(e.Findings, "[]"), e.Verdict, boolInt(e.IndependentReview), formatTime(e.CreatedAt),
	)
	return err
}

func (s *Store) ListEvidencesByTask(ctx context.Context, taskID string) ([]core.Evidence, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, run_id, artifact_id, artifact_version, artifact_content_sha256, check_method, input_digest,
			observations_json, unverified_items_json, findings_json, verdict, independent_review, created_at
		FROM evidences WHERE task_id = ? ORDER BY created_at DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Evidence
	for rows.Next() {
		var e core.Evidence
		var obs, unv, fin, created string
		var ind int
		if err := rows.Scan(&e.ID, &e.TaskID, &e.RunID, &e.ArtifactID, &e.ArtifactVersion, &e.ArtifactContentSHA256, &e.CheckMethod, &e.InputDigest,
			&obs, &unv, &fin, &e.Verdict, &ind, &created); err != nil {
			return nil, err
		}
		fromJSON(obs, &e.Observations)
		fromJSON(unv, &e.UnverifiedItems)
		fromJSON(fin, &e.Findings)
		e.IndependentReview = ind != 0
		e.CreatedAt = parseTime(created)
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- Actions ---

func (s *Store) UpsertAction(ctx context.Context, a core.Action) error {
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	a.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO actions(id, task_id, run_id, task_revision, operation, param_digest, account_ref,
			state, external_receipt, replayable, cost_cents, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			state=excluded.state, external_receipt=excluded.external_receipt,
			replayable=excluded.replayable, cost_cents=excluded.cost_cents, updated_at=excluded.updated_at`,
		a.ID, a.TaskID, a.RunID, a.TaskRevision, a.Operation, a.ParamDigest, a.AccountRef,
		string(a.State), a.ExternalReceipt, boolInt(a.Replayable), a.CostCents,
		formatTime(a.CreatedAt), formatTime(a.UpdatedAt),
	)
	return err
}

func (s *Store) GetAction(ctx context.Context, id string) (*core.Action, error) {
	var a core.Action
	var st, created, updated string
	var rep int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, task_id, run_id, task_revision, operation, param_digest, account_ref,
			state, external_receipt, replayable, cost_cents, created_at, updated_at
		FROM actions WHERE id = ?`, id).
		Scan(&a.ID, &a.TaskID, &a.RunID, &a.TaskRevision, &a.Operation, &a.ParamDigest, &a.AccountRef,
			&st, &a.ExternalReceipt, &rep, &a.CostCents, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a.State = core.ActionState(st)
	a.Replayable = rep != 0
	a.CreatedAt = parseTime(created)
	a.UpdatedAt = parseTime(updated)
	return &a, nil
}

func (s *Store) ListActionsByTask(ctx context.Context, taskID string) ([]core.Action, error) {
	return s.queryActions(ctx, `WHERE task_id = ?`, taskID)
}

func (s *Store) ListAllActions(ctx context.Context) ([]core.Action, error) {
	return s.queryActions(ctx, ``)
}

func (s *Store) queryActions(ctx context.Context, where string, args ...any) ([]core.Action, error) {
	q := `SELECT id, task_id, run_id, task_revision, operation, param_digest, account_ref,
		state, external_receipt, replayable, cost_cents, created_at, updated_at FROM actions ` + where + ` ORDER BY updated_at DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Action
	for rows.Next() {
		var a core.Action
		var st, created, updated string
		var rep int
		if err := rows.Scan(&a.ID, &a.TaskID, &a.RunID, &a.TaskRevision, &a.Operation, &a.ParamDigest, &a.AccountRef,
			&st, &a.ExternalReceipt, &rep, &a.CostCents, &created, &updated); err != nil {
			return nil, err
		}
		a.State = core.ActionState(st)
		a.Replayable = rep != 0
		a.CreatedAt = parseTime(created)
		a.UpdatedAt = parseTime(updated)
		out = append(out, a)
	}
	return out, rows.Err()
}

// InvalidatePendingActions marks any planned/reserved actions for a task revision
// older than currentRevision as invalidated so mid-flight user edits take effect immediately.
func (s *Store) InvalidatePendingActions(ctx context.Context, taskID string, olderThanRevision int) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE actions SET state = ?, replayable = 0, updated_at = ?
		WHERE task_id = ? AND task_revision < ? AND state IN (?, ?)`,
		string(core.ActionInvalidated), formatTime(time.Now().UTC()),
		taskID, olderThanRevision, string(core.ActionPlanned), string(core.ActionReserved),
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// --- Waiting Queue ---

func (s *Store) UpsertWaitingItem(ctx context.Context, w core.WaitingItem) error {
	if w.CreatedAt.IsZero() {
		w.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO waiting_items(id, task_id, scope, kind, title, detail, resolved, resolution, created_at, resolved_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			resolved=excluded.resolved, resolution=excluded.resolution, resolved_at=excluded.resolved_at`,
		w.ID, w.TaskID, w.Scope, w.Kind, w.Title, w.Detail, boolInt(w.Resolved), w.Resolution,
		formatTime(w.CreatedAt), formatTimePtr(w.ResolvedAt),
	)
	return err
}

func (s *Store) GetWaitingItem(ctx context.Context, id string) (*core.WaitingItem, error) {
	var w core.WaitingItem
	var res int
	var created string
	var resolvedAt sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, task_id, scope, kind, title, detail, resolved, resolution, created_at, resolved_at
		FROM waiting_items WHERE id = ?`, id).
		Scan(&w.ID, &w.TaskID, &w.Scope, &w.Kind, &w.Title, &w.Detail, &res, &w.Resolution, &created, &resolvedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	w.Resolved = res != 0
	w.CreatedAt = parseTime(created)
	w.ResolvedAt = parseTimePtr(resolvedAt)
	return &w, nil
}

func (s *Store) ListWaitingItems(ctx context.Context, onlyOpen bool) ([]core.WaitingItem, error) {
	q := `SELECT id, task_id, scope, kind, title, detail, resolved, resolution, created_at, resolved_at FROM waiting_items`
	if onlyOpen {
		q += ` WHERE resolved = 0`
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.WaitingItem
	for rows.Next() {
		var w core.WaitingItem
		var res int
		var created string
		var resolvedAt sql.NullString
		if err := rows.Scan(&w.ID, &w.TaskID, &w.Scope, &w.Kind, &w.Title, &w.Detail, &res, &w.Resolution, &created, &resolvedAt); err != nil {
			return nil, err
		}
		w.Resolved = res != 0
		w.CreatedAt = parseTime(created)
		w.ResolvedAt = parseTimePtr(resolvedAt)
		out = append(out, w)
	}
	return out, rows.Err()
}

// --- Memory Nodes / Edges / FTS / Tombstones ---

func (s *Store) UpsertMemoryNode(ctx context.Context, n core.MemoryNode) error {
	if _, inTransaction := s.db.(*sql.Tx); !inTransaction {
		return s.Transaction(ctx, func(tx *Store) error { return tx.UpsertMemoryNode(ctx, n) })
	}
	now := time.Now().UTC()
	if n.CreatedAt.IsZero() {
		n.CreatedAt = now
	}
	n.UpdatedAt = now
	if n.Version <= 0 {
		n.Version = 1
	}
	if n.Confidence <= 0 {
		n.Confidence = 1.0
	}

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO memory_nodes(id, version, kind, scope, title, text, source, artifact_id, confirmed, result,
			confidence, metadata_json, expires_at, revoked_at, superseded_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			version=excluded.version, kind=excluded.kind, scope=excluded.scope, title=excluded.title,
			text=excluded.text, source=excluded.source, artifact_id=excluded.artifact_id,
			confirmed=excluded.confirmed, result=excluded.result, confidence=excluded.confidence,
			metadata_json=excluded.metadata_json, expires_at=excluded.expires_at,
			revoked_at=excluded.revoked_at, superseded_by=excluded.superseded_by, updated_at=excluded.updated_at`,
		n.ID, n.Version, string(n.Kind), n.Scope, n.Title, n.Text, n.Source, n.ArtifactID,
		boolInt(n.Confirmed), n.Result, n.Confidence, mustJSON(n.Metadata, "{}"),
		formatTimePtr(n.ExpiresAt), formatTimePtr(n.RevokedAt), n.SupersededBy,
		formatTime(n.CreatedAt), formatTime(n.UpdatedAt),
	)
	if err != nil {
		return err
	}

	if _, err := s.db.ExecContext(ctx, `DELETE FROM memory_fts WHERE node_id = ?`, n.ID); err != nil {
		return err
	}
	if n.RevokedAt == nil && n.SupersededBy == "" {
		indexed := IndexText(n.Title + " " + n.Text + " " + n.Source)
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO memory_fts(node_id, scope, kind, indexed_text) VALUES (?, ?, ?, ?)`,
			n.ID, n.Scope, string(n.Kind), indexed,
		); err != nil {
			return err
		}
	}

	return nil
}

func (s *Store) GetMemoryNode(ctx context.Context, id string) (*core.MemoryNode, error) {
	var n core.MemoryNode
	var kind, meta, created, updated string
	var conf int
	var exp, rev sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, version, kind, scope, title, text, source, artifact_id, confirmed, result,
			confidence, metadata_json, expires_at, revoked_at, superseded_by, created_at, updated_at
		FROM memory_nodes WHERE id = ?`, id).
		Scan(&n.ID, &n.Version, &kind, &n.Scope, &n.Title, &n.Text, &n.Source, &n.ArtifactID,
			&conf, &n.Result, &n.Confidence, &meta, &exp, &rev, &n.SupersededBy, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	n.Kind = core.MemoryKind(kind)
	n.Confirmed = conf != 0
	fromJSON(meta, &n.Metadata)
	n.ExpiresAt = parseTimePtr(exp)
	n.RevokedAt = parseTimePtr(rev)
	n.CreatedAt = parseTime(created)
	n.UpdatedAt = parseTime(updated)
	return &n, nil
}

func (s *Store) ListMemoryNodes(ctx context.Context, scope string) ([]core.MemoryNode, error) {
	q := `SELECT id, version, kind, scope, title, text, source, artifact_id, confirmed, result,
		confidence, metadata_json, expires_at, revoked_at, superseded_by, created_at, updated_at FROM memory_nodes`
	var args []any
	if scope != "" {
		q += ` WHERE scope = ?`
		args = append(args, scope)
	}
	q += ` ORDER BY updated_at DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.MemoryNode
	for rows.Next() {
		var n core.MemoryNode
		var kind, meta, created, updated string
		var conf int
		var exp, rev sql.NullString
		if err := rows.Scan(&n.ID, &n.Version, &kind, &n.Scope, &n.Title, &n.Text, &n.Source, &n.ArtifactID,
			&conf, &n.Result, &n.Confidence, &meta, &exp, &rev, &n.SupersededBy, &created, &updated); err != nil {
			return nil, err
		}
		n.Kind = core.MemoryKind(kind)
		n.Confirmed = conf != 0
		fromJSON(meta, &n.Metadata)
		n.ExpiresAt = parseTimePtr(exp)
		n.RevokedAt = parseTimePtr(rev)
		n.CreatedAt = parseTime(created)
		n.UpdatedAt = parseTime(updated)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) SearchMemoryFTS(ctx context.Context, allowedScopes []string, query string, limit int) ([]string, error) {
	return s.SearchMemoryFTSFiltered(ctx, allowedScopes, query, limit, nil)
}

// SearchMemoryFTSFiltered applies accept to ranked IDs before counting them toward limit.
func (s *Store) SearchMemoryFTSFiltered(ctx context.Context, allowedScopes []string, query string, limit int, accept func(string) bool) ([]string, error) {
	ftsExpr := BuildFTSQuery(query)
	if ftsExpr == "" || len(allowedScopes) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	placeholders := make([]string, len(allowedScopes))
	args := make([]any, 0, len(allowedScopes)+2)
	args = append(args, ftsExpr)
	for i, sc := range allowedScopes {
		placeholders[i] = "?"
		args = append(args, sc)
	}
	sqlQ := `SELECT node_id FROM memory_fts WHERE memory_fts MATCH ? AND scope IN (` +
		strings.Join(placeholders, ",") + `) ORDER BY bm25(memory_fts), node_id`
	if accept == nil {
		sqlQ += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, sqlQ, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if accept == nil || accept(id) {
			ids = append(ids, id)
			if len(ids) == limit {
				break
			}
		}
	}
	return ids, rows.Err()
}

func (s *Store) UpsertMemoryEdge(ctx context.Context, e core.MemoryEdge) error {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	if e.Version <= 0 {
		e.Version = 1
	}
	if e.Weight <= 0 {
		e.Weight = 1.0
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO memory_edges(id, version, from_id, to_id, type, weight, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			version=excluded.version, from_id=excluded.from_id, to_id=excluded.to_id,
			type=excluded.type, weight=excluded.weight`,
		e.ID, e.Version, e.FromID, e.ToID, string(e.Type), e.Weight, formatTime(e.CreatedAt),
	)
	return err
}

func (s *Store) ListMemoryEdges(ctx context.Context) ([]core.MemoryEdge, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, version, from_id, to_id, type, weight, created_at FROM memory_edges ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.MemoryEdge
	for rows.Next() {
		var e core.MemoryEdge
		var typ, created string
		if err := rows.Scan(&e.ID, &e.Version, &e.FromID, &e.ToID, &typ, &e.Weight, &created); err != nil {
			return nil, err
		}
		e.Type = core.EdgeType(typ)
		e.CreatedAt = parseTime(created)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ForgetMemoryNode removes a memory and its derived data atomically.
func (s *Store) ForgetMemoryNode(ctx context.Context, nodeID, reason string) error {
	if _, inTransaction := s.db.(*sql.Tx); !inTransaction {
		return s.Transaction(ctx, func(tx *Store) error { return tx.ForgetMemoryNode(ctx, nodeID, reason) })
	}
	var scope string
	err := s.db.QueryRowContext(ctx, `SELECT scope FROM memory_nodes WHERE id = ?`, nodeID).Scan(&scope)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.ApplyMemoryTombstone(ctx, core.MemoryTombstone{NodeID: nodeID, Scope: scope, Reason: reason})
}

// ApplyMemoryTombstone merges a deletion record, including when the node has
// yet to be imported. A colliding identifier in another scope is left alone.
func (s *Store) ApplyMemoryTombstone(ctx context.Context, tomb core.MemoryTombstone) error {
	if _, inTransaction := s.db.(*sql.Tx); !inTransaction {
		return s.Transaction(ctx, func(tx *Store) error { return tx.ApplyMemoryTombstone(ctx, tomb) })
	}
	if tomb.NodeID == "" || tomb.Scope == "" {
		return errors.New("store: tombstone requires a memory ID and scope")
	}
	var scope string
	err := s.db.QueryRowContext(ctx, `SELECT scope FROM memory_nodes WHERE id = ?`, tomb.NodeID).Scan(&scope)
	if err == nil && scope != tomb.Scope {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if tomb.DeletedAt.IsZero() {
		tomb.DeletedAt = time.Now().UTC()
	}
	rows, err := s.db.QueryContext(ctx, `
		WITH RECURSIVE derived(id) AS (
			VALUES (?)
			UNION
			SELECT n.id FROM memory_nodes n JOIN derived d
			ON json_extract(n.metadata_json, '$.correction_episode_id') = d.id
			WHERE n.scope = ? AND n.result = 'confirmed_rule'
		)
		SELECT id FROM derived`, tomb.NodeID, tomb.Scope)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		for _, stmt := range []string{
			`DELETE FROM memory_fts WHERE node_id = ?1`,
			`DELETE FROM memory_edges WHERE from_id = ?1 OR to_id = ?1`,
			`DELETE FROM routing_feedback WHERE source_memory_id = ?1`,
			`DELETE FROM memory_nodes WHERE id = ?1`,
		} {
			if _, err := s.db.ExecContext(ctx, stmt, id); err != nil {
				return err
			}
		}
		derived := tomb
		derived.NodeID = id
		if err := s.InsertTombstone(ctx, derived); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ListTombstones(ctx context.Context) ([]core.MemoryTombstone, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, scope, reason, deleted_at FROM memory_tombstones ORDER BY deleted_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.MemoryTombstone
	for rows.Next() {
		var t core.MemoryTombstone
		var del string
		if err := rows.Scan(&t.NodeID, &t.Scope, &t.Reason, &del); err != nil {
			return nil, err
		}
		t.DeletedAt = parseTime(del)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) IsTombstoned(ctx context.Context, nodeID string) (bool, error) {
	var c int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM memory_tombstones WHERE node_id = ?`, nodeID).Scan(&c)
	return c > 0, err
}

func (s *Store) InsertTombstone(ctx context.Context, t core.MemoryTombstone) error {
	if t.DeletedAt.IsZero() {
		t.DeletedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO memory_tombstones(node_id, scope, reason, deleted_at)
		VALUES (?, ?, ?, ?)`, t.NodeID, t.Scope, t.Reason, formatTime(t.DeletedAt))
	return err
}

// --- Legacy Import Idempotency ---

func (s *Store) HasLegacySnapshot(ctx context.Context, snapshotID string) (bool, error) {
	var c int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM legacy_imports WHERE snapshot_id = ?`, snapshotID).Scan(&c)
	return c > 0, err
}

func (s *Store) RecordLegacySnapshot(ctx context.Context, snapshotID, sourcePlatform string, itemCount int) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO legacy_imports(snapshot_id, source_platform, item_count, imported_at)
		VALUES (?, ?, ?, ?)`, snapshotID, sourcePlatform, itemCount, formatTime(time.Now().UTC()))
	return err
}

// --- Node Leases ---

func (s *Store) UpsertNodeLease(ctx context.Context, l core.NodeLease) error {
	if l.UpdatedAt.IsZero() {
		l.UpdatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO node_leases(node_id, task_id, epoch, state, item_ids_json, completed_ids_json, expires_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(node_id, task_id) DO UPDATE SET
			epoch=excluded.epoch, state=excluded.state, item_ids_json=excluded.item_ids_json,
			completed_ids_json=excluded.completed_ids_json, expires_at=excluded.expires_at, updated_at=excluded.updated_at
		WHERE excluded.epoch >= node_leases.epoch`,
		l.NodeID, l.TaskID, l.Epoch, l.State, mustJSON(l.ItemIDs, "[]"),
		mustJSON(l.CompletedIDs, "[]"), formatTime(l.ExpiresAt), formatTime(l.UpdatedAt),
	)
	return err
}

func (s *Store) ListNodeLeasesByTask(ctx context.Context, taskID string) ([]core.NodeLease, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT node_id, task_id, epoch, state, item_ids_json, completed_ids_json, expires_at, updated_at
		FROM node_leases WHERE task_id = ? ORDER BY epoch DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.NodeLease
	for rows.Next() {
		var l core.NodeLease
		var items, done, exp, upd string
		if err := rows.Scan(&l.NodeID, &l.TaskID, &l.Epoch, &l.State, &items, &done, &exp, &upd); err != nil {
			return nil, err
		}
		fromJSON(items, &l.ItemIDs)
		fromJSON(done, &l.CompletedIDs)
		l.ExpiresAt = parseTime(exp)
		l.UpdatedAt = parseTime(upd)
		out = append(out, l)
	}
	return out, rows.Err()
}
