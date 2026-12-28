package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

const draftEditSchema = `
CREATE TABLE IF NOT EXISTS artifact_edit_history (
	artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
	version INTEGER NOT NULL,
	content TEXT NOT NULL,
	created_at TEXT NOT NULL,
	undoable INTEGER NOT NULL,
	PRIMARY KEY (artifact_id, version)
);
CREATE TABLE IF NOT EXISTS draft_edit_previews (
	token_digest TEXT PRIMARY KEY,
	binding TEXT NOT NULL,
	expires_at TEXT NOT NULL
);`

var (
	ErrDraftNotFound = errors.New("未找到稿件")
	ErrDraftConflict = errors.New("任务或稿件版本已变化，请刷新并重新确认")
	ErrDraftPreview  = errors.New("批量编辑需要确认本次预览")
	ErrDraftInvalid  = errors.New("编辑需要指定任务修订、不同的稿件及其版本")
	ErrDraftAccepted = errors.New("已采纳的版本不可覆盖")
	ErrDraftNoUndo   = errors.New("没有可恢复的稿件版本")
)

type DraftEdit struct {
	ArtifactID      string `json:"artifact_id"`
	ExpectedVersion int    `json:"expected_version"`
	Content         string `json:"content"`
}

type DraftChange struct {
	ArtifactID      string `json:"artifact_id"`
	ExpectedVersion int    `json:"expected_version"`
	Title           string `json:"title"`
	Before          string `json:"before"`
	After           string `json:"after"`
}

type DraftPreview struct {
	PreviewToken string        `json:"preview_token"`
	TaskRevision int           `json:"task_revision"`
	Changes      []DraftChange `json:"changes"`
}

type DraftVersion struct {
	Version       int       `json:"version"`
	Content       string    `json:"content"`
	ContentSHA256 string    `json:"content_sha256"`
	CreatedAt     time.Time `json:"created_at"`
}

type DraftHistory struct {
	Versions []DraftVersion `json:"versions"`
	CanUndo  bool           `json:"can_undo"`
}

func (s *Store) PreviewDraftEdits(ctx context.Context, taskID string, revision int, edits []DraftEdit) (DraftPreview, error) {
	var preview DraftPreview
	err := s.Transaction(ctx, func(tx *Store) error {
		var err error
		preview, _, err = tx.draftPreview(ctx, taskID, revision, edits)
		if err != nil {
			return err
		}
		if _, err := tx.db.ExecContext(ctx, `DELETE FROM draft_edit_previews WHERE julianday(expires_at) <= julianday('now')`); err != nil {
			return err
		}
		binding := preview.PreviewToken
		preview.PreviewToken = rand.Text()
		_, err = tx.db.ExecContext(ctx, `INSERT INTO draft_edit_previews (token_digest, binding, expires_at) VALUES (?, ?, ?)`,
			draftTokenDigest(preview.PreviewToken), binding, formatTime(time.Now().Add(15*time.Minute)))
		return err
	})
	return preview, err
}

func (s *Store) ApplyDraftEdits(ctx context.Context, taskID string, revision int, edits []DraftEdit, token string, review ...DraftReviewer) ([]core.Artifact, error) {
	var artifacts []core.Artifact
	err := s.Transaction(ctx, func(tx *Store) error {
		preview, current, err := tx.draftPreview(ctx, taskID, revision, edits)
		if err != nil {
			return err
		}
		if len(edits) > 1 || token != "" {
			result, err := tx.db.ExecContext(ctx, `DELETE FROM draft_edit_previews WHERE token_digest = ? AND binding = ?
				AND julianday(expires_at) > julianday('now')`, draftTokenDigest(token), preview.PreviewToken)
			if err != nil {
				return err
			}
			matched, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if matched != 1 {
				return ErrDraftPreview
			}
		}
		for i, edit := range edits {
			if current[i].Content == edit.Content {
				continue
			}
			if err := tx.writeDraftVersion(ctx, &current[i], edit.Content, true); err != nil {
				return err
			}
			for _, verify := range review {
				if err := verify(ctx, tx, current[i]); err != nil {
					return err
				}
			}
		}
		artifacts = current
		return nil
	})
	return artifacts, err
}

func (s *Store) draftPreview(ctx context.Context, taskID string, revision int, edits []DraftEdit) (DraftPreview, []core.Artifact, error) {
	var preview DraftPreview
	if len(edits) == 0 || len(edits) > 100 {
		return preview, nil, ErrDraftInvalid
	}
	if err := s.checkDraftRevision(ctx, taskID, revision); err != nil {
		return preview, nil, err
	}
	preview.TaskRevision = revision
	artifacts := make([]core.Artifact, 0, len(edits))
	seen := make(map[string]bool, len(edits))
	for _, edit := range edits {
		if edit.ArtifactID == "" || edit.ExpectedVersion <= 0 || seen[edit.ArtifactID] {
			return DraftPreview{}, nil, ErrDraftInvalid
		}
		seen[edit.ArtifactID] = true
		artifact, err := s.editableDraft(ctx, taskID, edit.ArtifactID, edit.ExpectedVersion)
		if err != nil {
			return DraftPreview{}, nil, err
		}
		artifacts = append(artifacts, artifact)
		preview.Changes = append(preview.Changes, DraftChange{artifact.ID, artifact.Version, artifact.Title, artifact.Content, edit.Content})
	}
	payload, err := json.Marshal(preview)
	if err != nil {
		return DraftPreview{}, nil, err
	}
	digest := sha256.Sum256(append([]byte(taskID+"\x00"), payload...))
	preview.PreviewToken = hex.EncodeToString(digest[:])
	return preview, artifacts, nil
}

type DraftReviewer func(context.Context, *Store, core.Artifact) error

func (s *Store) UndoDraftEdit(ctx context.Context, taskID, artifactID string, revision, version int, review ...DraftReviewer) (core.Artifact, error) {
	var artifact core.Artifact
	err := s.Transaction(ctx, func(tx *Store) error {
		if err := tx.checkDraftRevision(ctx, taskID, revision); err != nil {
			return err
		}
		var err error
		artifact, err = tx.editableDraft(ctx, taskID, artifactID, version)
		if err != nil {
			return err
		}
		var prior int
		var content string
		err = tx.db.QueryRowContext(ctx, `SELECT version, content FROM artifact_edit_history
			WHERE artifact_id = ? AND undoable = 1 ORDER BY version DESC LIMIT 1`, artifactID).Scan(&prior, &content)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDraftNoUndo
		}
		if err != nil {
			return err
		}
		if err := tx.writeDraftVersion(ctx, &artifact, content, false); err != nil {
			return err
		}
		for _, verify := range review {
			if err := verify(ctx, tx, artifact); err != nil {
				return err
			}
		}
		_, err = tx.db.ExecContext(ctx, `UPDATE artifact_edit_history SET undoable = 0 WHERE artifact_id = ? AND version = ?`, artifactID, prior)
		return err
	})
	return artifact, err
}

func (s *Store) GetDraftHistory(ctx context.Context, taskID, artifactID string) (DraftHistory, error) {
	var history DraftHistory
	err := s.Transaction(ctx, func(tx *Store) error {
		artifact, err := tx.readDraft(ctx, taskID, artifactID)
		if err != nil {
			return err
		}
		history.Versions = []DraftVersion{{Version: artifact.Version, Content: artifact.Content,
			ContentSHA256: artifact.ContentSHA256, CreatedAt: artifact.CreatedAt}}
		rows, err := tx.db.QueryContext(ctx, `SELECT version, content, created_at, undoable FROM artifact_edit_history
			WHERE artifact_id = ? ORDER BY version DESC`, artifactID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var version DraftVersion
			var created string
			var undoable bool
			if err := rows.Scan(&version.Version, &version.Content, &created, &undoable); err != nil {
				return err
			}
			version.CreatedAt = parseTime(created)
			digest := sha256.Sum256([]byte(version.Content))
			version.ContentSHA256 = hex.EncodeToString(digest[:])
			history.Versions = append(history.Versions, version)
			history.CanUndo = history.CanUndo || (undoable && !artifact.Accepted)
		}
		return rows.Err()
	})
	return history, err
}

func (s *Store) checkDraftRevision(ctx context.Context, taskID string, revision int) error {
	if revision <= 0 {
		return ErrDraftInvalid
	}
	var current int
	err := s.db.QueryRowContext(ctx, `SELECT revision FROM tasks WHERE id = ?`, taskID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDraftNotFound
	}
	if err != nil {
		return err
	}
	if current != revision {
		return ErrDraftConflict
	}
	return nil
}

func (s *Store) editableDraft(ctx context.Context, taskID, artifactID string, version int) (core.Artifact, error) {
	artifact, err := s.readDraft(ctx, taskID, artifactID)
	if err != nil {
		return artifact, err
	}
	if version != artifact.Version {
		return artifact, ErrDraftConflict
	}
	if artifact.Accepted {
		return artifact, ErrDraftAccepted
	}
	return artifact, nil
}

// GetDraftVersion returns the recorded bytes for an exact artifact version.
// Historical versions keep the artifact's scope, title, and source references.
func (s *Store) GetDraftVersion(ctx context.Context, taskID, artifactID string, version int) (core.Artifact, error) {
	artifact, err := s.readDraft(ctx, taskID, artifactID)
	if err != nil || artifact.Version == version {
		return artifact, err
	}
	var created string
	err = s.db.QueryRowContext(ctx, `SELECT content, created_at FROM artifact_edit_history
		WHERE artifact_id = ? AND version = ?`, artifactID, version).Scan(&artifact.Content, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return core.Artifact{}, ErrDraftNotFound
	}
	if err != nil {
		return core.Artifact{}, err
	}
	artifact.Version = version
	artifact.CreatedAt = parseTime(created)
	sum := sha256.Sum256([]byte(artifact.Content))
	artifact.ContentSHA256 = hex.EncodeToString(sum[:])
	return artifact, nil
}

func (s *Store) readDraft(ctx context.Context, taskID, artifactID string) (core.Artifact, error) {
	var a core.Artifact
	var sources, created string
	err := s.db.QueryRowContext(ctx, `SELECT id, task_id, run_id, version, scope, kind, title, content, content_sha256,
		sources_json, accepted, created_at FROM artifacts WHERE task_id = ? AND id = ?`, taskID, artifactID).Scan(
		&a.ID, &a.TaskID, &a.RunID, &a.Version, &a.Scope, &a.Kind, &a.Title, &a.Content, &a.ContentSHA256,
		&sources, &a.Accepted, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrDraftNotFound
	}
	if err != nil {
		return a, err
	}
	fromJSON(sources, &a.Sources)
	a.CreatedAt = parseTime(created)
	return a, nil
}

func (s *Store) writeDraftVersion(ctx context.Context, a *core.Artifact, content string, undoable bool) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO artifact_edit_history (artifact_id, version, content, created_at, undoable)
		VALUES (?, ?, ?, ?, ?)`, a.ID, a.Version, a.Content, formatTime(a.CreatedAt), undoable); err != nil {
		return fmt.Errorf("save prior draft version: %w", err)
	}
	digest := sha256.Sum256([]byte(content))
	a.Version++
	a.Content = content
	a.ContentSHA256 = hex.EncodeToString(digest[:])
	a.CreatedAt = time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `UPDATE artifacts SET version = ?, content = ?, content_sha256 = ?, created_at = ? WHERE id = ?`,
		a.Version, a.Content, a.ContentSHA256, formatTime(a.CreatedAt), a.ID)
	return err
}

// UnverifiedEditedArtifacts identifies current versions whose text differs from the originally reviewed draft.
func (s *Store) UnverifiedEditedArtifacts(ctx context.Context, taskID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.id FROM artifacts a
		JOIN artifact_edit_history h ON h.artifact_id = a.id
		AND h.version = (SELECT MIN(version) FROM artifact_edit_history WHERE artifact_id = a.id)
		WHERE a.task_id = ? AND a.content != h.content
		AND NOT EXISTS (SELECT 1 FROM evidences e WHERE e.task_id = a.task_id AND e.artifact_id = a.id
			AND e.artifact_version = a.version AND e.artifact_content_sha256 = a.content_sha256 AND e.independent_review = 1)
		ORDER BY a.id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func draftTokenDigest(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}
