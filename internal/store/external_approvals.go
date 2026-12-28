package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

const externalRecoverySchema = `
CREATE TABLE IF NOT EXISTS external_approvals (
	token_digest TEXT PRIMARY KEY,
	task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
	task_revision INTEGER NOT NULL,
	parameter_digest TEXT NOT NULL,
	expires_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS external_action_results (
	action_id TEXT PRIMARY KEY REFERENCES actions(id) ON DELETE CASCADE,
	receipt_json TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS task_dispatch_epochs (
	task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
	epoch INTEGER NOT NULL
);`

// InsertExternalApproval stores a preview issued inside the caller's task transaction.
func (s *Store) InsertExternalApproval(ctx context.Context, tokenDigest, taskID string, revision int, binding string, expires time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM external_approvals WHERE julianday(expires_at) <= julianday('now')`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO external_approvals (token_digest, task_id, task_revision, parameter_digest, expires_at) VALUES (?, ?, ?, ?, ?)`,
		tokenDigest, taskID, revision, binding, formatTime(expires))
	return err
}

func (s *Store) RevokeTaskExternalApprovals(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM external_approvals WHERE task_id = ?`, taskID)
	return err
}

func (s *Store) TaskDispatchEpoch(ctx context.Context, taskID string) (int64, error) {
	var epoch int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT epoch FROM task_dispatch_epochs WHERE task_id = ?), 0)`, taskID).Scan(&epoch)
	return epoch, err
}

func (s *Store) FreezeTaskDispatch(ctx context.Context, taskID string) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO task_dispatch_epochs (task_id, epoch) VALUES (?, 1)
		ON CONFLICT(task_id) DO UPDATE SET epoch = epoch + 1`, taskID); err != nil {
		return err
	}
	if err := s.RevokeTaskExternalApprovals(ctx, taskID); err != nil {
		return err
	}
	// A pause invalidates a provider response that has yet to reach the workbench.
	_, err := s.db.ExecContext(ctx, `DELETE FROM external_action_results WHERE action_id IN (
		SELECT actions.id FROM actions WHERE actions.task_id = ? AND actions.operation = 'external_inference'
		AND NOT EXISTS (SELECT 1 FROM runs WHERE runs.id = actions.run_id))`, taskID)
	return err
}

func (s *Store) HasExternalApproval(ctx context.Context, tokenDigest, taskID string, revision int, binding string) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM external_approvals
		WHERE token_digest = ? AND task_id = ? AND task_revision = ? AND parameter_digest = ? AND julianday(expires_at) > julianday('now'))`,
		tokenDigest, taskID, revision, binding).Scan(&found)
	return found, err
}

func (s *Store) SaveExternalResult(ctx context.Context, actionID string, receipt core.ExecutionReceipt) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO external_action_results (action_id, receipt_json) VALUES (?, ?)`, actionID, data)
	return err
}

func (s *Store) DeleteExternalResult(ctx context.Context, actionID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM external_action_results WHERE action_id = ?`, actionID)
	return err
}

func (s *Store) GetExternalResult(ctx context.Context, actionID string) (*core.ExecutionReceipt, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT receipt_json FROM external_action_results WHERE action_id = ?`, actionID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var receipt core.ExecutionReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return nil, err
	}
	return &receipt, nil
}

// ExternalSpend counts submitted, completed and uncertain calls against the task cap.
// An already claimed step can reuse its result even if the remaining balance is zero.
func (s *Store) ExternalSpend(ctx context.Context, taskID, operation, excludingActionID string) (int64, error) {
	var spent int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(cost_cents), 0) FROM actions
		WHERE task_id = ? AND operation = ? AND id <> ? AND state IN (?, ?, ?)`, taskID, operation, excludingActionID,
		core.ActionSubmitted, core.ActionUnknown, core.ActionCompleted).Scan(&spent)
	return spent, err
}

func (s *Store) HasUnresolvedExternalAction(ctx context.Context, taskID, operation string) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM actions WHERE task_id = ? AND operation = ? AND state IN (?, ?))`,
		taskID, operation, core.ActionSubmitted, core.ActionUnknown).Scan(&found)
	return found, err
}

func (s *Store) RevokeExternalApproval(ctx context.Context, tokenDigest, taskID string) error {
	return s.Transaction(ctx, func(tx *Store) error {
		if _, err := tx.db.ExecContext(ctx, `DELETE FROM external_action_results
			WHERE json_extract(receipt_json, '$.data.approval_token_digest') = ? AND action_id IN (
			SELECT actions.id FROM actions WHERE actions.task_id = ?
			AND NOT EXISTS (SELECT 1 FROM runs WHERE runs.id = actions.run_id))`, tokenDigest, taskID); err != nil {
			return err
		}
		_, err := tx.db.ExecContext(ctx, `DELETE FROM external_approvals WHERE token_digest = ? AND task_id = ?`, tokenDigest, taskID)
		return err
	})
}
