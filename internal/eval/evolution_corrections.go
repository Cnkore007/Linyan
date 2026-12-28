package eval

import (
	"context"
	"slices"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

type replayCorrection struct {
	layout string
	source string
}

// weeklyReplayCorrections reads only exact, live correction metadata. Raw
// corrections stay in the user's memory store.
func weeklyReplayCorrections(ctx context.Context, db *store.Store, task core.Task, artifact core.Artifact) ([]replayCorrection, error) {
	rows, err := db.Queries().QueryContext(ctx, `
		SELECT json_extract(n.metadata_json, '$.correction_layout'), n.id
		FROM memory_nodes n
		WHERE n.scope = ? AND n.artifact_id = ? AND n.kind = 'episodic' AND n.result = 'user_corrected'
		  AND n.confirmed = 1 AND n.revoked_at IS NULL AND n.superseded_by = ''
		  AND (n.expires_at IS NULL OR n.expires_at > ?)
		  AND json_extract(n.metadata_json, '$.customer_id') = ?
		  AND json_extract(n.metadata_json, '$.correction_revision') = ?
		  AND json_extract(n.metadata_json, '$.correction_artifact_digest') = ?
		  AND json_extract(n.metadata_json, '$.correction_layout') IN ('risks_first', 'changes_first')
		  AND NOT EXISTS (SELECT 1 FROM scoped_memory_tombstones t WHERE t.node_id = n.id AND t.scope = n.scope)
		ORDER BY n.id`, task.Scope, artifact.ID, time.Now().UTC().Format(time.RFC3339Nano), weekly.CustomerID(task), task.Revision, artifact.ContentSHA256)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var corrections []replayCorrection
	for rows.Next() {
		var correction replayCorrection
		if err := rows.Scan(&correction.layout, &correction.source); err != nil {
			return nil, err
		}
		correction.source = learning.EvolutionSourceDigest(correction.source)
		corrections = append(corrections, correction)
	}
	return corrections, rows.Err()
}

func consistentReplayCorrection(corrections []replayCorrection) (string, []string) {
	if len(corrections) == 0 {
		return "", nil
	}
	layout := corrections[0].layout
	if slices.ContainsFunc(corrections, func(c replayCorrection) bool { return c.layout != layout }) {
		return "", nil
	}
	sources := make([]string, 0, len(corrections))
	for _, correction := range corrections {
		sources = append(sources, correction.source)
	}
	return layout, sources
}

func bindReplayCorrections(inputs []replayInput, sources map[string]bool) bool {
	caseCounts := make(map[string]int)
	for i := range inputs {
		in := &inputs[i]
		in.correctedLayout, in.correctionSources = consistentReplayCorrection(in.corrections)
		if !in.holdout && in.correctedLayout != "" {
			caseCounts[in.correctedLayout]++
		}
	}
	triggered := false
	for i := range inputs {
		in := &inputs[i]
		in.repeatedCorrection = !in.holdout && caseCounts[in.correctedLayout] >= 2
		triggered = triggered || in.repeatedCorrection
		for _, source := range in.correctionSources {
			sources[source] = true
		}
	}
	return triggered
}
