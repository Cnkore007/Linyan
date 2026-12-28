package learning

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Cnkore007/Linyan/internal/store"
)

// PortableFeedback contains the outcome or its deletion marker, keyed by event ID.
type PortableFeedback struct {
	FeedbackEvent
	Deleted bool `json:"deleted,omitempty"`
}

func ExportRoutingFeedback(ctx context.Context, st *store.Store, keep func(string) bool) ([]PortableFeedback, error) {
	rows, err := st.Queries().QueryContext(ctx, `
		SELECT f.id, f.task_kind, f.scope, f.chosen_id, f.rejected_id, f.attribution, f.accepted, f.reworked,
		f.latency_ms, f.source_memory_id, f.features_json, f.created_at,
		COALESCE(p.model_id, ''), COALESCE(p.model_version, ''), 0
		FROM routing_feedback f LEFT JOIN portable_routing_feedback p ON p.event_id = f.id
		UNION ALL SELECT event_id, '', scope, '', '', '', 0, 0, 0, '', '{}', '', '', '', 1
		FROM portable_routing_feedback WHERE deleted = 1 ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []PortableFeedback
	for rows.Next() {
		var event PortableFeedback
		var raw, created string
		if err := rows.Scan(&event.ID, &event.TaskKind, &event.Scope, &event.ChosenID, &event.RejectedID, &event.Attribution,
			&event.Accepted, &event.Reworked, &event.LatencyMs, &event.SourceMemoryID, &raw, &created,
			&event.ModelID, &event.ModelVersion, &event.Deleted); err != nil {
			return nil, err
		}
		if !keep(event.Scope) {
			continue
		}
		if err := json.Unmarshal([]byte(raw), &event.Features); err != nil {
			return nil, err
		}
		event.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		result = append(result, event)
	}
	return result, rows.Err()
}

func ValidateRoutingFeedback(events []PortableFeedback) error {
	seen := make(map[string]bool, len(events))
	for _, event := range events {
		if event.ID == "" || event.Scope == "" || event.NoRecord || seen[event.ID] {
			return errors.New("invalid or duplicate routing feedback event")
		}
		seen[event.ID] = true
	}
	return nil
}

func ImportRoutingFeedback(ctx context.Context, st *store.Store, events []PortableFeedback, remappedSources map[string]string) (int, error) {
	var added int
	for _, item := range events {
		if item.SourceMemoryID != "" && !item.Deleted {
			original := item.SourceMemoryID
			item.SourceMemoryID = remappedSources[original]
			if item.SourceMemoryID == "" {
				forgotten, err := st.IsMemoryTombstoned(ctx, original, item.Scope)
				if err != nil {
					return 0, err
				}
				if !forgotten {
					continue
				}
				item.Deleted = true
			} else {
				source, err := st.GetMemoryNode(ctx, item.SourceMemoryID)
				if err != nil {
					return 0, err
				}
				if source == nil || source.Scope != item.Scope {
					continue
				}
			}
		}
		if item.Deleted {
			if _, err := st.Queries().ExecContext(ctx, `DELETE FROM routing_feedback WHERE id = ? AND scope = ?`, item.ID, item.Scope); err != nil {
				return 0, err
			}
			if _, err := st.Queries().ExecContext(ctx, `INSERT INTO portable_routing_feedback(event_id, scope, deleted)
				SELECT ?, ?, 1 WHERE NOT EXISTS (SELECT 1 FROM routing_feedback WHERE id = ?)
				ON CONFLICT(event_id) DO UPDATE SET deleted = 1 WHERE scope = excluded.scope`, item.ID, item.Scope, item.ID); err != nil {
				return 0, err
			}
			continue
		}
		inserted, err := New(st).recordFeedback(ctx, item.FeedbackEvent, true)
		if err != nil {
			return 0, err
		}
		if inserted {
			added++
		}
	}
	return added, nil
}

func (r *Ranker) recordFeedback(ctx context.Context, ev FeedbackEvent, imported bool) (bool, error) {
	if ev.NoRecord {
		return false, nil
	}
	if ev.ID == "" {
		ev.ID = store.NewID("fb")
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	var inserted bool
	err := r.store.AssetTransaction(ctx, func(tx *store.Store) error {
		if ev.SourceMemoryID != "" {
			// Old integrations can supply an opaque provenance ID without a memory row.
			// A known deletion can never be used as provenance for a later outcome.
			forgotten, err := tx.IsMemoryTombstoned(ctx, ev.SourceMemoryID, ev.Scope)
			if err != nil || forgotten {
				return err
			}
		}
		payload, err := json.Marshal(ev.Features)
		if err != nil {
			return err
		}
		result, err := tx.Queries().ExecContext(ctx, `
			INSERT INTO routing_feedback(id, task_kind, scope, chosen_id, rejected_id, attribution, accepted, reworked,
				latency_ms, source_memory_id, features_json, created_at)
			SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
			WHERE NOT EXISTS (SELECT 1 FROM portable_routing_feedback WHERE event_id = ? AND deleted = 1)
			ON CONFLICT(id) DO NOTHING`, ev.ID, ev.TaskKind, ev.Scope, ev.ChosenID, ev.RejectedID, ev.Attribution,
			ev.Accepted, ev.Reworked, ev.LatencyMs, ev.SourceMemoryID, string(payload), ev.CreatedAt.Format(time.RFC3339Nano), ev.ID)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count == 0 {
			return err
		}
		inserted = true
		_, err = tx.Queries().ExecContext(ctx, `INSERT INTO portable_routing_feedback(event_id, scope, model_id, model_version, imported)
			VALUES (?, ?, ?, ?, ?)`, ev.ID, ev.Scope, ev.ModelID, ev.ModelVersion, imported)
		return err
	})
	return inserted, err
}
