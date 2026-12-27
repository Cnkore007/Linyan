package legacy

import (
	"context"
	"fmt"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

type artifactHistoryEntry struct {
	ArtifactID string `json:"artifact_id"`
	Version    int    `json:"version"`
	Content    string `json:"content"`
	CreatedAt  string `json:"created_at"`
	Undoable   bool   `json:"undoable"`
}

func readArtifactHistory(ctx context.Context, target *store.Store, selected map[string]bool) ([]artifactHistoryEntry, error) {
	rows, err := target.Queries().QueryContext(ctx, `SELECT artifact_id, version, content, created_at, undoable
		FROM artifact_edit_history ORDER BY artifact_id, version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history []artifactHistoryEntry
	for rows.Next() {
		var entry artifactHistoryEntry
		if err := rows.Scan(&entry.ArtifactID, &entry.Version, &entry.Content, &entry.CreatedAt, &entry.Undoable); err != nil {
			return nil, err
		}
		if selected[entry.ArtifactID] {
			history = append(history, entry)
		}
	}
	return history, rows.Err()
}

func validateArtifactHistory(artifacts []core.Artifact, history []artifactHistoryEntry) error {
	versions := make(map[string]int, len(artifacts))
	for _, a := range artifacts {
		versions[a.ID] = a.Version
	}
	type revision struct {
		artifactID string
		version    int
	}
	seen := make(map[revision]bool, len(history))
	for _, entry := range history {
		key := revision{entry.ArtifactID, entry.Version}
		_, timeErr := time.Parse(time.RFC3339Nano, entry.CreatedAt)
		if entry.Version <= 0 || entry.Version >= versions[entry.ArtifactID] || seen[key] || timeErr != nil {
			return fmt.Errorf("%w: invalid artifact history for %s version %d", ErrIntegrityMismatch, entry.ArtifactID, entry.Version)
		}
		seen[key] = true
	}
	return nil
}

func writeArtifactHistory(ctx context.Context, target *store.Store, history []artifactHistoryEntry, restored map[string]bool) error {
	for _, entry := range history {
		if !restored[entry.ArtifactID] {
			continue
		}
		if _, err := target.Queries().ExecContext(ctx, `INSERT INTO artifact_edit_history
			(artifact_id, version, content, created_at, undoable) VALUES (?, ?, ?, ?, ?)`,
			entry.ArtifactID, entry.Version, entry.Content, entry.CreatedAt, entry.Undoable); err != nil {
			return err
		}
	}
	return nil
}
