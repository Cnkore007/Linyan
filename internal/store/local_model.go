package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

const localModelSchema = `
CREATE TABLE IF NOT EXISTS local_model_checkpoints (
	task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
	task_revision INTEGER NOT NULL,
	run_id TEXT NOT NULL,
	engine_id TEXT NOT NULL,
	started_at TEXT NOT NULL,
	result_json TEXT NOT NULL
);
`

type LocalModelCheckpoint struct {
	RunID     string
	EngineID  string
	StartedAt time.Time
	Result    LocalModelResult
}

// LocalModelResult contains the original routing evidence and the response to publish.
type LocalModelResult struct {
	Plan              core.ExecutionPlan    `json:"plan"`
	Receipt           core.ExecutionReceipt `json:"receipt"`
	Model             string                `json:"model,omitempty"`
	ModelConfigDigest string                `json:"model_config_digest,omitempty"`
}

func (s *Store) GetLocalModelCheckpoint(ctx context.Context, task core.Task) (*LocalModelCheckpoint, error) {
	var checkpoint LocalModelCheckpoint
	var started, receipt string
	err := s.db.QueryRowContext(ctx, `SELECT run_id, engine_id, started_at, result_json
		FROM local_model_checkpoints WHERE task_id = ? AND task_revision = ?`, task.ID, task.Revision).
		Scan(&checkpoint.RunID, &checkpoint.EngineID, &started, &receipt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	checkpoint.StartedAt, err = time.Parse(time.RFC3339Nano, started)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(receipt), &checkpoint.Result); err != nil {
		return nil, err
	}
	return &checkpoint, nil
}

func (s *Store) SaveLocalModelCheckpoint(ctx context.Context, task core.Task, checkpoint LocalModelCheckpoint) error {
	receipt, err := json.Marshal(checkpoint.Result)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO local_model_checkpoints(task_id, task_revision, run_id, engine_id, started_at, result_json)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(task_id) DO UPDATE SET task_revision=excluded.task_revision,
		run_id=excluded.run_id, engine_id=excluded.engine_id, started_at=excluded.started_at, result_json=excluded.result_json`,
		task.ID, task.Revision, checkpoint.RunID, checkpoint.EngineID, formatTime(checkpoint.StartedAt), string(receipt))
	return err
}

func (s *Store) DeleteLocalModelCheckpoint(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM local_model_checkpoints WHERE task_id = ?`, taskID)
	return err
}

// SetLocalModelRunStatus checks the exact task state that was read before a transition.
func (s *Store) SetLocalModelRunStatus(ctx context.Context, current core.Task, runID string, status core.TaskStatus) error {
	res, err := s.db.ExecContext(ctx, `UPDATE tasks SET active_run_id = ?, status = ?, updated_at = ?
		WHERE id = ? AND revision = ? AND status = ? AND active_run_id = ? AND updated_at = ?`,
		runID, string(status), formatTime(time.Now().UTC()), current.ID, current.Revision, string(current.Status),
		current.ActiveRunID, formatTime(current.UpdatedAt))
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("任务状态已变更，请重新打开任务")
	}
	return nil
}
