package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const weeklyReviewSchema = `
CREATE TABLE IF NOT EXISTS weekly_review_inputs (
	artifact_id TEXT PRIMARY KEY REFERENCES artifacts(id) ON DELETE CASCADE,
	inputs_json TEXT NOT NULL
);`

// WeeklyReviewInputs holds the allowed source snapshot from one report run.
// Report edits recheck the same source versions and cutoff without reopening files.
type WeeklyReviewInputs struct {
	Intent           *WeeklyIntentSnapshot `json:"intent,omitempty"`
	Scope            string                `json:"scope"`
	Goal             *string               `json:"goal,omitempty"`
	TaskRevision     int                   `json:"task_revision,omitempty"`
	AsOf             time.Time             `json:"as_of"`
	RawCommits       []string              `json:"raw_commits,omitempty"`
	LocalSourceInput []string              `json:"local_source_input,omitempty"`
	ReleaseReceipts  []string              `json:"release_receipts,omitempty"`
	ForbiddenTerms   []string              `json:"forbidden_terms,omitempty"`
	TimeRangeLabel   string                `json:"time_range_label,omitempty"`
	MissingTemplate  bool                  `json:"missing_template,omitempty"`
}

// WeeklyIntentSnapshot records the conditions the local author and independent
// reviewer share. It carries no authorization that can be used to dispatch work.
type WeeklyIntentSnapshot struct {
	ProjectID          string    `json:"project_id,omitempty"`
	CustomerID         string    `json:"customer_id,omitempty"`
	Start              time.Time `json:"start"`
	End                time.Time `json:"end"`
	TimeZone           string    `json:"time_zone"`
	EndExclusive       bool      `json:"end_exclusive,omitempty"`
	AcceptanceCriteria []string  `json:"acceptance_criteria,omitempty"`
	AllowedActions     []string  `json:"allowed_actions,omitempty"`
	MissingInputs      []string  `json:"missing_inputs,omitempty"`
	SourceDigest       string    `json:"source_digest,omitempty"`
	PreferenceSources  []string  `json:"preference_sources,omitempty"`
	RiskFirst          bool      `json:"risk_first"`
	OrderSource        string    `json:"order_source"`
	ReviewOnly         bool      `json:"review_only"`
	SkillID            string    `json:"skill_id,omitempty"`
	SkillVersion       string    `json:"skill_version,omitempty"`
	SkillDigest        string    `json:"skill_digest,omitempty"`
	SkillCondition     string    `json:"skill_condition,omitempty"`
}

func (s *Store) InsertWeeklyReviewInputs(ctx context.Context, artifactID string, inputs WeeklyReviewInputs) error {
	encoded, err := json.Marshal(inputs)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO weekly_review_inputs(artifact_id, inputs_json) VALUES (?, ?)`, artifactID, string(encoded))
	return err
}

func (s *Store) GetWeeklyReviewInputs(ctx context.Context, artifactID string) (*WeeklyReviewInputs, error) {
	var encoded string
	err := s.db.QueryRowContext(ctx, `SELECT inputs_json FROM weekly_review_inputs WHERE artifact_id = ?`, artifactID).Scan(&encoded)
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

func migrateEvidenceVersions(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	columns := make(map[string]bool)
	rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info('evidences')`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !columns["artifact_version"] {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE evidences ADD COLUMN artifact_version INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !columns["artifact_content_sha256"] {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE evidences ADD COLUMN artifact_content_sha256 TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return tx.Commit()
}
