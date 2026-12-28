package learning

import (
	"context"
	"errors"
	"time"

	"github.com/Cnkore007/Linyan/internal/store"
)

type ExecutionSourceDeletion struct {
	ProjectID    string `json:"project_id"`
	SourceDigest string `json:"source_digest"`
}

type ExecutionHistory struct {
	Events          []ExecutionEvent          `json:"events,omitempty"`
	SourceDeletions []ExecutionSourceDeletion `json:"source_deletions,omitempty"`
}

func ExportExecutionHistory(ctx context.Context, st *store.Store, scopeAllowed func(string) bool) (ExecutionHistory, error) {
	if scopeAllowed == nil {
		return ExecutionHistory{}, errors.New("execution history export requires an explicit scope filter")
	}
	rows, err := st.Queries().QueryContext(ctx, `SELECT event_json FROM execution_history ORDER BY id`)
	if err != nil {
		return ExecutionHistory{}, err
	}
	events, err := readExecutionEvents(rows)
	if err != nil {
		return ExecutionHistory{}, err
	}
	var history ExecutionHistory
	for _, ev := range events {
		if scopeAllowed("project:" + ev.ProjectID) {
			history.Events = append(history.Events, ev)
		}
	}
	rows, err = st.Queries().QueryContext(ctx, `SELECT project_id, source_digest FROM evolution_source_deletions ORDER BY project_id, source_digest`)
	if err != nil {
		return ExecutionHistory{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var deletion ExecutionSourceDeletion
		if err := rows.Scan(&deletion.ProjectID, &deletion.SourceDigest); err != nil {
			return ExecutionHistory{}, err
		}
		if scopeAllowed("project:" + deletion.ProjectID) {
			history.SourceDeletions = append(history.SourceDeletions, deletion)
		}
	}
	return history, rows.Err()
}

// ImportExecutionHistory is intended to run inside the enclosing archive merge transaction.
func ImportExecutionHistory(ctx context.Context, st *store.Store, history ExecutionHistory) error {
	ranker := New(st)
	for _, deletion := range history.SourceDeletions {
		if err := ranker.ForgetExecutionSource(ctx, deletion.ProjectID, deletion.SourceDigest); err != nil {
			return err
		}
	}
	for _, ev := range history.Events {
		if err := ranker.RecordExecution(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

// AdoptionMetrics aggregates a fixed project batch. Failed runs and silence stay
// in the denominator. Edited, withdrawn or revised drafts cannot count as first-draft adoptions.
type AdoptionMetrics struct {
	Evaluatable       int            `json:"evaluatable"`
	AdoptedFirstDraft int            `json:"adopted_first_draft"`
	AdoptedAfterEdit  int            `json:"adopted_after_edit"`
	Withdrawn         int            `json:"withdrawn"`
	Unanswered        int            `json:"unanswered"`
	Failed            int            `json:"failed"`
	Revised           int            `json:"revised"`
	AdoptionRate      *float64       `json:"adoption_rate"`
	Phases            map[string]int `json:"phases"`
	Failures          map[string]int `json:"failures"`
}

type taskAttribution struct {
	revision      int
	firstRunAt    time.Time
	firstOutput   string
	adoptedOutput string
	adoptionAt    time.Time
	edited        bool
	failed        bool
	revised       bool
	withdrawn     bool
}

func SummarizeAdoption(events []ExecutionEvent) AdoptionMetrics {
	stats := AdoptionMetrics{Phases: make(map[string]int), Failures: make(map[string]int)}
	tasks := make(map[[2]string]*taskAttribution)
	for _, ev := range events {
		stats.Phases[ev.Kind]++
		if ev.Failure != "" {
			stats.Failures[ev.Failure]++
		}
		key := [2]string{ev.ProjectID, ev.TaskID}
		item := tasks[key]
		if item == nil {
			item = &taskAttribution{revision: ev.RevisionID}
			tasks[key] = item
		}
		if ev.RevisionID != item.revision || ev.Kind == ExecutionRevised {
			item.revised = true
		}
		if ev.Kind == ExecutionExecuted && authorExecutionRole(ev.Role) && (item.firstRunAt.IsZero() || ev.CreatedAt.Before(item.firstRunAt)) {
			item.firstOutput = ev.OutputDigest
			item.firstRunAt = ev.CreatedAt
		}
		switch ev.Kind {
		case ExecutionAdopted, ExecutionRevoked:
			if ev.Role == "user" && !ev.CreatedAt.Before(item.adoptionAt) {
				item.adoptionAt = ev.CreatedAt
				item.adoptedOutput = ev.OutputDigest
				item.withdrawn = ev.Kind == ExecutionRevoked
			}
		case ExecutionEdited:
			item.edited = true
		case ExecutionFailed:
			item.failed = true
		}
	}
	for _, item := range tasks {
		if item.revised {
			stats.Revised++
			continue
		}
		stats.Evaluatable++
		switch {
		case item.withdrawn:
			stats.Withdrawn++
		case item.adoptedOutput != "" && !item.edited && item.firstOutput == item.adoptedOutput:
			stats.AdoptedFirstDraft++
		case item.adoptedOutput != "":
			stats.AdoptedAfterEdit++
		case item.failed:
			stats.Failed++
		default:
			stats.Unanswered++
		}
	}
	if stats.AdoptedFirstDraft+stats.AdoptedAfterEdit+stats.Withdrawn > 0 {
		rate := float64(stats.AdoptedFirstDraft) / float64(stats.Evaluatable)
		stats.AdoptionRate = &rate
	}
	return stats
}
