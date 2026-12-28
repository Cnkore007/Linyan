package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const executionGraphSchema = `
CREATE TABLE IF NOT EXISTS task_execution_graphs (
  task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  task_revision INTEGER NOT NULL,
  digest TEXT NOT NULL,
  snapshot_json TEXT NOT NULL,
  graph_json TEXT NOT NULL,
  origin TEXT NOT NULL,
  PRIMARY KEY (task_id, task_revision)
);
CREATE TABLE IF NOT EXISTS task_step_checkpoints (
  task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  task_revision INTEGER NOT NULL,
  attempt_id TEXT NOT NULL,
  step_id TEXT NOT NULL,
  graph_digest TEXT NOT NULL,
  checkpoint_json TEXT NOT NULL,
  PRIMARY KEY (task_id, task_revision, attempt_id, step_id)
);
`

type ExecutionGraphRecord struct {
	TaskID   string
	Revision int
	Digest   string
	Snapshot json.RawMessage
	Graph    json.RawMessage
	Origin   string
}

func (s *Store) GetExecutionGraph(ctx context.Context, taskID string, revision int) (*ExecutionGraphRecord, error) {
	record := ExecutionGraphRecord{TaskID: taskID, Revision: revision}
	var snapshot, graph []byte
	err := s.db.QueryRowContext(ctx, `SELECT digest, snapshot_json, graph_json, origin
FROM task_execution_graphs WHERE task_id=? AND task_revision=?`, taskID, revision).
		Scan(&record.Digest, &snapshot, &graph, &record.Origin)
	record.Snapshot, record.Graph = snapshot, graph
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &record, err
}

func (s *Store) SaveExecutionGraph(ctx context.Context, graph ExecutionGraphRecord) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO task_execution_graphs
(task_id, task_revision, digest, snapshot_json, graph_json, origin) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(task_id, task_revision) DO UPDATE SET digest=excluded.digest,
snapshot_json=excluded.snapshot_json, graph_json=excluded.graph_json, origin=excluded.origin`,
		graph.TaskID, graph.Revision, graph.Digest, string(graph.Snapshot), string(graph.Graph), graph.Origin)
	return err
}

type StepCheckpoint struct {
	StepID       string `json:"id"`
	Role         string `json:"role"`
	Status       string `json:"status"`
	Condition    string `json:"condition"`
	InputDigest  string `json:"input_digest"`
	OutputDigest string `json:"output_digest,omitempty"`
	Model        string `json:"model,omitempty"`
	SkillID      string `json:"skill_id,omitempty"`
	SkillVersion string `json:"skill_version,omitempty"`
	SkillDigest  string `json:"skill_digest,omitempty"`
	ArtifactBase string `json:"artifact_base,omitempty"`
}

func (s *Store) SaveStepCheckpoint(ctx context.Context, graph ExecutionGraphRecord, attemptID string, checkpoint StepCheckpoint) error {
	data, err := json.Marshal(checkpoint)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO task_step_checkpoints
(task_id, task_revision, attempt_id, step_id, graph_digest, checkpoint_json) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(task_id, task_revision, attempt_id, step_id)
DO UPDATE SET checkpoint_json=excluded.checkpoint_json WHERE graph_digest=excluded.graph_digest`,
		graph.TaskID, graph.Revision, attemptID, checkpoint.StepID, graph.Digest, string(data))
	return err
}

func (s *Store) ExecutionCheckpoints(ctx context.Context, graph ExecutionGraphRecord, attemptID string) ([]StepCheckpoint, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT checkpoint_json FROM task_step_checkpoints
WHERE task_id=? AND task_revision=? AND graph_digest=? AND (?='' OR attempt_id=?) ORDER BY rowid`,
		graph.TaskID, graph.Revision, graph.Digest, attemptID, attemptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var checkpoints []StepCheckpoint
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var checkpoint StepCheckpoint
		if err := json.Unmarshal(data, &checkpoint); err != nil {
			return nil, err
		}
		checkpoints = append(checkpoints, checkpoint)
	}
	return checkpoints, rows.Err()
}
