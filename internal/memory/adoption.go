package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

const adoptionResult = "artifact_adopted"

var (
	ErrAdoptionNotFound = errors.New("制品不存在")
	ErrAdoptionConflict = errors.New("任务或制品版本已变更，请刷新后重试")
)

// Reference identifies the exact adopted version in downstream draft sources.
func (p PinnedRef) Reference() string {
	return fmt.Sprintf("artifact:%s@v%d#sha256:%s", p.ArtifactID, p.Version, p.ContentSHA256)
}

// AdoptArtifact records the current artifact version under its task's exact scope.
// Later edits create new versions and leave the recorded pin and template ordering intact.
func (s *Service) AdoptArtifact(ctx context.Context, taskID, artifactID string, taskRevision, expectedVersion int) (PinnedRef, error) {
	var pin PinnedRef
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		task, err := tx.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		if task == nil {
			return ErrAdoptionNotFound
		}
		if task.Revision != taskRevision || task.Status == core.TaskStatusCancelled {
			return ErrAdoptionConflict
		}
		artifacts, err := tx.ListArtifactsByTask(ctx, taskID)
		if err != nil {
			return err
		}
		for _, artifact := range artifacts {
			if artifact.ID != artifactID || artifact.Scope != task.Scope {
				continue
			}
			sum := sha256.Sum256([]byte(artifact.Content))
			if artifact.Version != expectedVersion || artifact.ContentSHA256 != hex.EncodeToString(sum[:]) {
				return ErrAdoptionConflict
			}
			if task.Kind == core.TaskKindWeeklyReport {
				inputs, err := tx.GetWeeklyReviewInputs(ctx, artifact.ID)
				if err != nil {
					return err
				}
				if inputs != nil && inputs.TaskRevision > 0 && inputs.TaskRevision != task.Revision {
					return ErrAdoptionConflict
				}
				allowed, err := weekly.OutputAllowed(ctx, tx, *task, artifact)
				if err != nil {
					return err
				}
				if !allowed {
					return ErrAdoptionConflict
				}
			}
			pin = PinArtifact(artifact)
			return New(tx).recordAdoption(ctx, *task, artifact, pin)
		}
		return ErrAdoptionNotFound
	})
	return pin, err
}

func (s *Service) recordAdoption(ctx context.Context, task core.Task, artifact core.Artifact, pin PinnedRef) error {
	ref := pin.Reference()
	digest := sha256.Sum256([]byte(ref))
	id := fmt.Sprintf("adoption-%x", digest)
	forgotten, err := s.store.IsMemoryTombstoned(ctx, id, task.Scope)
	if err != nil {
		return err
	}
	if forgotten {
		return ErrAdoptionConflict
	}
	existing, err := s.store.GetMemoryNode(ctx, id)
	if err != nil || existing != nil {
		return err
	}
	metadata := map[string]any{"task_id": task.ID, "artifact_version": pin.Version, "content_sha256": pin.ContentSHA256}
	if task.Kind == core.TaskKindWeeklyReport {
		metadata["project_id"] = weekly.ProjectID(task)
		metadata["customer_id"] = weekly.CustomerID(task)
		risk := strings.Index("\n"+artifact.Content, "\n## 风险与待确认\n")
		changes := strings.Index("\n"+artifact.Content, "\n## 本周变更\n")
		if risk >= 0 && changes >= 0 {
			metadata["risk_first"] = risk < changes
		}
	}
	_, err = s.AddNode(ctx, core.MemoryNode{
		ID: id, Kind: core.MemoryEpisodic, Scope: task.Scope, Title: "已采纳终稿", Text: artifact.Title,
		Source: ref, ArtifactID: artifact.ID, Confirmed: true, Result: adoptionResult,
		Metadata: metadata,
	})
	if err != nil {
		return err
	}
	if project := weekly.ProjectID(task); project != "" {
		if err := learning.New(s.store).RecordExecutionFeedback(ctx, project, task.ID, task.Revision, learning.ExecutionAdopted, pin.ContentSHA256, id); err != nil {
			return err
		}
	}
	if artifact.Version != 1 {
		return nil
	}
	return s.recordVerifiedAdoptionFeedback(ctx, id, task, artifact)
}

func (s *Service) recordVerifiedAdoptionFeedback(ctx context.Context, adoptionID string, task core.Task, artifact core.Artifact) error {
	var executorID string
	err := s.store.Queries().QueryRowContext(ctx, `
		SELECT r.executor_id FROM runs r
		WHERE r.id = ? AND r.task_id = ? AND r.task_revision = ? AND r.epoch = 1 AND r.status = ?
		  AND EXISTS (SELECT 1 FROM evidences e
				WHERE e.task_id = r.task_id AND e.run_id = r.id AND e.artifact_id = ?
				  AND e.artifact_version = ? AND e.artifact_content_sha256 = ?
				  AND e.independent_review = 1 AND e.verdict = 'pass')`,
		artifact.RunID, task.ID, task.Revision, core.TaskStatusCompleted,
		artifact.ID, artifact.Version, artifact.ContentSHA256).Scan(&executorID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var modelID string
	if project := weekly.ProjectID(task); project != "" {
		events, err := learning.New(s.store).ExecutionEvents(ctx, project, task.ID)
		if err != nil {
			return err
		}
		for _, event := range events {
			if event.RevisionID == task.Revision && event.Kind == learning.ExecutionExecuted && event.RunID == artifact.RunID && event.OutputDigest == artifact.ContentSHA256 {
				modelID = event.ModelID
				break
			}
		}
	}
	return learning.New(s.store).RecordFeedback(ctx, learning.FeedbackEvent{
		ID: "feedback:" + adoptionID, TaskKind: string(task.Kind), Scope: task.Scope, ChosenID: executorID,
		Attribution: learning.AttrVerifiedAdoption, Accepted: true, SourceMemoryID: adoptionID, ModelID: modelID,
	})
}

// Adoptions returns version pins for one task, newest decision first.
func (s *Service) Adoptions(ctx context.Context, task core.Task) ([]PinnedRef, error) {
	var pins []PinnedRef
	err := s.store.AssetTransaction(ctx, func(tx *store.Store) error {
		ids, err := selectNodeIDs(ctx, tx, activeAdoptionsSQL+`
			AND json_extract(n.metadata_json, '$.task_id') = ? ORDER BY n.created_at DESC, n.id DESC`,
			task.Scope, adoptionResult, task.ID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			node, err := tx.GetMemoryNode(ctx, id)
			if err != nil {
				return err
			}
			if pin, ok := adoptionPin(*node); ok {
				pins = append(pins, pin)
			}
		}
		return nil
	})
	return pins, err
}

const activeAdoptionsSQL = `
	SELECT n.id FROM memory_nodes n
	WHERE n.scope = ? AND n.result = ? AND n.confirmed = 1 AND n.revoked_at IS NULL AND n.superseded_by = ''
	  AND NOT EXISTS (SELECT 1 FROM scoped_memory_tombstones t WHERE t.node_id = n.id AND t.scope = n.scope)`

func adoptionPin(node core.MemoryNode) (PinnedRef, bool) {
	version, _ := node.Metadata["artifact_version"].(float64)
	hash, _ := node.Metadata["content_sha256"].(string)
	digest, err := hex.DecodeString(hash)
	pin := PinnedRef{ArtifactID: node.ArtifactID, Version: int(version), ContentSHA256: hash, Locked: true}
	return pin, node.ArtifactID != "" && version > 0 && float64(pin.Version) == version && err == nil && len(digest) == sha256.Size
}
