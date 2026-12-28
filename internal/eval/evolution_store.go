package eval

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/store"
)

func listReplays(ctx context.Context, db *store.Store, project string) ([]ReplayRecord, error) {
	rows, err := db.Queries().QueryContext(ctx, `SELECT state, replay_json FROM evolution_replays
        WHERE project_id = ? ORDER BY created_at DESC, id DESC`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := []ReplayRecord{}
	for rows.Next() {
		var body, state string
		var record ReplayRecord
		if err := rows.Scan(&state, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &record); err != nil {
			return nil, err
		}
		record.State = state
		records = append(records, record)
	}
	return records, rows.Err()
}

func (h *Harness) saveReplay(ctx context.Context, project string, sources []string, record replayStorage) error {
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	sourceData, err := json.Marshal(sources)
	if err != nil {
		return err
	}
	return h.store.Transaction(ctx, func(db *store.Store) error {
		available, err := learning.EvolutionSourcesAvailable(ctx, db, project, sources)
		if err != nil {
			return err
		}
		if !available {
			return ErrReplaySample
		}
		if err := replayManifestCurrent(ctx, db, project, record.Customer, record.Manifest); err != nil {
			return err
		}
		_, err = db.Queries().ExecContext(ctx, `INSERT INTO evolution_replays (id, project_id, state, source_digests_json, replay_json, created_at)
            VALUES (?, ?, ?, ?, ?, ?)`, record.ID, project, record.State, string(sourceData), string(body), record.CreatedAt.Format(time.RFC3339Nano))
		if err != nil || record.Decision != ReplayEligible {
			return err
		}
		return db.UpsertWaitingItem(ctx, core.WaitingItem{
			ID: "evolution-" + record.ID, Scope: "project:" + project, Kind: ReplayWaitingKind,
			Title: "周报核验试用方案", Detail: record.ID, CreatedAt: record.CreatedAt,
		})
	})
}

func (h *Harness) SetWeeklyTrial(ctx context.Context, project, id string, enable, confirmed bool) (ReplayRecord, error) {
	if !confirmed {
		return ReplayRecord{}, ErrReplayConsent
	}
	var record replayStorage
	err := h.store.Transaction(ctx, func(db *store.Store) error {
		var state, body string
		err := db.Queries().QueryRowContext(ctx, `SELECT state, replay_json FROM evolution_replays WHERE project_id = ? AND id = ?`, project, id).Scan(&state, &body)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrReplayTransition
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(body), &record); err != nil {
			return err
		}
		record.State = state
		now := time.Now().UTC()
		switch {
		case enable && state == ReplayProvisional, !enable && state == ReplayRolledBack:
			return nil
		case enable && state == ReplayEvaluated && record.Decision == ReplayEligible && record.Program == learning.WeeklyProgramVersion:
			var hasActive bool
			if err := db.Queries().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM evolution_replays
                WHERE project_id = ? AND state = 'provisional')`, project).Scan(&hasActive); err != nil {
				return err
			}
			if hasActive {
				return ErrReplayTransition
			}
			if err := replayManifestCurrent(ctx, db, project, record.Customer, record.Manifest); err != nil {
				return ErrReplayTransition
			}
			record.State = ReplayProvisional
			record.EnabledAt = now
		case !enable && state == ReplayProvisional:
			record.State = ReplayRolledBack
		default:
			return ErrReplayTransition
		}
		bodyJSON, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if _, err := db.Queries().ExecContext(ctx, `UPDATE evolution_replays SET state = ?, replay_json = ? WHERE project_id = ? AND id = ?`, record.State, string(bodyJSON), project, id); err != nil {
			return err
		}
		item, err := db.GetWaitingItem(ctx, "evolution-"+id)
		if err != nil || item == nil {
			return err
		}
		item.Resolved = true
		item.ResolvedAt = &now
		item.Resolution = record.State
		return db.UpsertWaitingItem(ctx, *item)
	})
	return record.ReplayRecord, err
}

func replayManifestCurrent(ctx context.Context, db *store.Store, project, customer string, manifest []frozenReplayInput) error {
	if len(manifest) < 3 {
		return ErrReplaySample
	}
	journal, err := learning.New(db).ExecutionEvents(ctx, project, "")
	if err != nil {
		return err
	}
	for _, item := range manifest {
		task, err := db.GetTask(ctx, item.TaskID)
		if err != nil {
			return err
		}
		if task == nil || !supportsReplay(*task, project) || task.Revision != item.Revision || scheduler.WeeklyEvolutionCustomer(*task) != customer {
			return ErrReplaySample
		}
		exact, trigger, err := replayArtifact(ctx, db, *task, journal)
		if err != nil {
			return err
		}
		if exact == nil || exact.ID != item.ArtifactID || exact.Version != item.ArtifactVersion || exact.ContentSHA256 != item.ArtifactDigest ||
			(item.Trigger != nil && trigger != *item.Trigger) {
			return ErrReplaySample
		}
		corrections, err := weeklyReplayCorrections(ctx, db, *task, *exact)
		if err != nil {
			return err
		}
		layout, correctionSources := consistentReplayCorrection(corrections)
		if layout != item.CorrectedLayout || !slices.Equal(correctionSources, item.CorrectionSources) {
			return ErrReplaySample
		}
		var adoptedLayout string
		if exactReplayAdoption(journal, *task, *exact) != nil {
			adoptedLayout = scheduler.WeeklyReplayLayout(exact.Content)
		}
		if adoptedLayout != item.AdoptedLayout {
			return ErrReplaySample
		}
		sample, err := scheduler.FreezeWeeklyEvolutionSample(ctx, db, *task, *exact)
		if err != nil {
			return err
		}
		facts, err := json.Marshal(sample.Facts)
		if err != nil {
			return err
		}
		if sample.RuleDigest != item.RuleDigest || sample.SourceDigest != item.SourceDigest ||
			learning.ExecutionDigest([]byte(sample.Model)) != item.ModelDigest || learning.ExecutionDigest(facts) != item.InputDigest {
			return ErrReplaySample
		}
	}
	return nil
}
