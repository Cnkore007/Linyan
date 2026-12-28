package learning

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Cnkore007/Linyan/internal/store"
)

const (
	WeeklyBaseline       = "baseline"
	WeeklyGeneral        = "general"
	WeeklyDomain         = "domain"
	WeeklyComposite      = "composite"
	WeeklyProgramVersion = "weekly-review-v1"
	WorkflowCandidate    = "workflow_template"
)

// WeeklyReplayFact is an allowlisted projection of one evidence-backed change.
// All text, locations, credentials, customer references and original IDs are discarded.
type WeeklyReplayFact struct {
	Released bool `json:"released"`
	Conflict bool `json:"conflict"`
	Checks   int  `json:"checks"`
	Receipts int  `json:"receipts"`
}

type WeeklyReplayRow struct {
	Released        bool   `json:"released"`
	Qualification   string `json:"qualification,omitempty"`
	CheckedJobs     int    `json:"checked_jobs,omitempty"`
	CheckedReceipts int    `json:"checked_receipts,omitempty"`
}

// ExecuteWeeklyProgram operates only on copied scalar facts. Changes to
// permissions, rules, scoring, model weights and executable scripts cannot be
// represented by this program.
func ExecuteWeeklyProgram(variant string, facts []WeeklyReplayFact) ([]WeeklyReplayRow, error) {
	switch variant {
	case WeeklyBaseline, WeeklyGeneral, WeeklyDomain, WeeklyComposite:
	default:
		return nil, errors.New("candidate is outside the weekly replay program")
	}
	general := variant == WeeklyGeneral || variant == WeeklyComposite
	domain := variant == WeeklyDomain || variant == WeeklyComposite
	output := make([]WeeklyReplayRow, 0, len(facts))
	for _, fact := range facts {
		row := WeeklyReplayRow{Released: fact.Released}
		if general && !fact.Released {
			row.Qualification = "pending"
			if fact.Conflict {
				row.Qualification = "conflict"
			}
		}
		if domain {
			row.CheckedJobs = fact.Checks
			row.CheckedReceipts = fact.Receipts
		}
		output = append(output, row)
	}
	return output, nil
}

// WeeklyProgramMessages formats the same output used in replay as advisory
// observations. Stable evidence verdicts are decided independently.
func WeeklyProgramMessages(rows []WeeklyReplayRow) []string {
	var items []string
	for i, row := range rows {
		switch row.Qualification {
		case "pending":
			items = append(items, fmt.Sprintf("第 %d 项缺少有效发布回执，发布状态待确认。", i+1))
		case "conflict":
			items = append(items, fmt.Sprintf("第 %d 项来源冲突，发布状态待确认。", i+1))
		}
		if row.CheckedJobs > 0 || row.CheckedReceipts > 0 {
			items = append(items, fmt.Sprintf("第 %d 项复核了 %d 条作业检查和 %d 条发布回执。", i+1, row.CheckedJobs, row.CheckedReceipts))
		}
	}
	return items
}

func WeeklyReviewVariant(operations []string) string {
	risk := slices.Contains(operations, "review_risks")
	evidence := slices.Contains(operations, "review_evidence")
	switch {
	case risk && evidence:
		return WeeklyComposite
	case risk:
		return WeeklyGeneral
	case evidence:
		return WeeklyDomain
	default:
		return WeeklyBaseline
	}
}

type activeWeeklyReplay struct {
	Program    string    `json:"program"`
	Operations []string  `json:"operations"`
	Layout     string    `json:"layout"`
	Selected   string    `json:"selected"`
	Customer   string    `json:"customer"`
	EnabledAt  time.Time `json:"enabled_at"`
}

type WeeklyTrial struct {
	ID      string
	Review  string
	Layout  string
	Sources []string
}

func LoadWeeklyTrial(ctx context.Context, st *store.Store, projectID, customer string, taskCreatedAt time.Time) (WeeklyTrial, error) {
	var id, body, sourceJSON string
	err := st.Queries().QueryRowContext(ctx, `SELECT id, replay_json, source_digests_json FROM evolution_replays
        WHERE project_id = ? AND state = 'provisional'`, projectID).Scan(&id, &body, &sourceJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return WeeklyTrial{}, nil
	}
	if err != nil {
		return WeeklyTrial{}, err
	}
	var replay activeWeeklyReplay
	if err := json.Unmarshal([]byte(body), &replay); err != nil {
		return WeeklyTrial{}, err
	}
	if replay.Program != WeeklyProgramVersion || replay.Customer != customer || !taskCreatedAt.After(replay.EnabledAt) || replay.EnabledAt.IsZero() {
		return WeeklyTrial{}, nil
	}
	switch replay.Selected {
	case WeeklyGeneral, WeeklyDomain, WeeklyComposite:
		var stillCurrent bool
		if err := st.Queries().QueryRowContext(ctx, `SELECT coalesce(json_array_length(?, '$.manifest'), 0) >= 3 AND NOT EXISTS (
			SELECT 1 FROM json_each(?, '$.manifest') AS m
			LEFT JOIN tasks t ON t.id = json_extract(m.value, '$.task_id')
				AND t.revision = json_extract(m.value, '$.revision') AND t.scope = ?
				AND t.status IN ('completed', 'waiting_user')
			LEFT JOIN artifacts a ON a.id = json_extract(m.value, '$.artifact_id')
				AND a.task_id = t.id AND a.run_id = t.active_run_id
				AND a.version = json_extract(m.value, '$.artifact_version')
				AND a.content_sha256 = json_extract(m.value, '$.artifact_digest')
			WHERE a.id IS NULL
		)`, body, body, "project:"+projectID).Scan(&stillCurrent); err != nil || !stillCurrent {
			return WeeklyTrial{}, err
		}
		var sources []string
		if err := json.Unmarshal([]byte(sourceJSON), &sources); err != nil {
			return WeeklyTrial{}, err
		}
		review := WeeklyReviewVariant(replay.Operations)
		if replay.Operations == nil {
			review = replay.Selected
		}
		return WeeklyTrial{ID: id, Review: review, Layout: replay.Layout, Sources: sources}, nil
	}
	return WeeklyTrial{}, nil
}

func EvolutionSourcesAvailable(ctx context.Context, st *store.Store, projectID string, sourceIDs []string) (bool, error) {
	digests := make([]string, 0, len(sourceIDs))
	for _, source := range sourceIDs {
		if source != "" {
			digests = append(digests, EvolutionSourceDigest(source))
		}
	}
	encoded, err := json.Marshal(digests)
	if err != nil {
		return false, err
	}
	var available bool
	err = st.Queries().QueryRowContext(ctx, `SELECT NOT EXISTS (
        SELECT 1 FROM evolution_source_deletions AS deleted, json_each(?) AS source
        WHERE deleted.project_id = ? AND deleted.source_digest = source.value
    )`, string(encoded), projectID).Scan(&available)
	return available, err
}
