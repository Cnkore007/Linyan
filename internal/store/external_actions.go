package store

import (
	"context"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

// BeginExternalAction reserves a dispatch at the current task revision exactly once.
func (s *Store) BeginExternalAction(ctx context.Context, a core.Action) (bool, error) {
	now := formatTime(time.Now().UTC())
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO actions(id, task_id, run_id, task_revision, operation, param_digest,
			account_ref, state, replayable, cost_cents, created_at, updated_at)
		SELECT ?, id, ?, revision, ?, ?, ?, ?, 0, ?, ?, ?
		FROM tasks WHERE id = ? AND revision = ? AND local_only = 0 AND status != ?
		ON CONFLICT(id) DO NOTHING`,
		a.ID, a.RunID, a.Operation, a.ParamDigest, a.AccountRef, string(a.State), a.CostCents,
		now, now, a.TaskID, a.TaskRevision, string(core.TaskStatusCancelled))
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// SetRunStatusAtRevision leaves newer task revisions untouched when a run completes.
func (s *Store) SetRunStatusAtRevision(ctx context.Context, t core.Task) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET active_run_id = COALESCE(NULLIF(?, ''), active_run_id), status = ?, updated_at = ?
		WHERE id = ? AND revision = ? AND status NOT IN (?, ?)`,
		t.ActiveRunID, string(t.Status), formatTime(time.Now().UTC()), t.ID, t.Revision,
		string(core.TaskStatusCancelled), string(core.TaskStatusPaused))
	return err
}
