package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const archivedWeeklyInputsSchema = `
CREATE TABLE IF NOT EXISTS archived_weekly_inputs (
	artifact_id TEXT PRIMARY KEY REFERENCES artifacts(id) ON DELETE CASCADE,
	task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
	artifact_version INTEGER NOT NULL CHECK (artifact_version > 0),
	content_sha256 TEXT NOT NULL CHECK (length(content_sha256) = 64),
	inputs_json TEXT NOT NULL
);`

// ArchivedWeeklyReview binds inert verification inputs to an adopted artifact.
// The scheduler uses the separate live weekly_review_inputs table for task work.
type ArchivedWeeklyReview struct {
	TaskID        string             `json:"task_id"`
	ArtifactID    string             `json:"artifact_id"`
	Version       int                `json:"version"`
	ContentSHA256 string             `json:"content_sha256"`
	Inputs        WeeklyReviewInputs `json:"inputs"`
}

func (s *Store) InsertArchivedWeeklyReview(ctx context.Context, review ArchivedWeeklyReview) error {
	encoded, err := json.Marshal(review.Inputs)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO archived_weekly_inputs
		(artifact_id, task_id, artifact_version, content_sha256, inputs_json)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (artifact_id) DO NOTHING`, review.ArtifactID, review.TaskID, review.Version, review.ContentSHA256, string(encoded))
	return err
}

func (s *Store) GetArchivedWeeklyReview(ctx context.Context, taskID, artifactID string, version int, digest string) (*WeeklyReviewInputs, error) {
	var encoded string
	err := s.db.QueryRowContext(ctx, `SELECT inputs_json FROM archived_weekly_inputs
		WHERE task_id = ? AND artifact_id = ? AND artifact_version = ? AND content_sha256 = ?`,
		taskID, artifactID, version, digest).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var inputs WeeklyReviewInputs
	if err := json.Unmarshal([]byte(encoded), &inputs); err != nil {
		return nil, err
	}
	return &inputs, nil
}
