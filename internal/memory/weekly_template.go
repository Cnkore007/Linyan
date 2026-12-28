package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

// WeeklyTemplate returns the latest usable layout from a matching project and customer.
func (s *Service) WeeklyTemplate(ctx context.Context, task core.Task) (*PinnedRef, bool, error) {
	match, err := s.ResolveWeeklyTemplate(ctx, task, "")
	if err != nil || match == nil {
		return nil, false, err
	}
	return &match.Pin, match.RiskFirst, nil
}

type WeeklyTemplateMatch struct {
	Pin       PinnedRef
	TaskID    string
	RiskFirst bool
}

// ResolveWeeklyTemplate checks an exact previously adopted pin when reference
// is supplied. It never substitutes a newer adoption in an existing report.
func (s *Service) ResolveWeeklyTemplate(ctx context.Context, task core.Task, reference string) (*WeeklyTemplateMatch, error) {
	var match *WeeklyTemplateMatch
	err := s.store.AssetTransaction(ctx, func(tx *store.Store) error {
		ids, err := selectNodeIDs(ctx, tx, activeAdoptionsSQL+`
			AND json_extract(n.metadata_json, '$.task_id') <> ?
			AND json_type(n.metadata_json, '$.risk_first') IN ('true', 'false')
			AND (? = '' OR n.source = ?)
			ORDER BY n.created_at DESC, n.id DESC`, task.Scope, adoptionResult, task.ID, reference, reference)
		if err != nil {
			return err
		}
		terms, err := weekly.ForbiddenTerms(ctx, tx, task, nil)
		if err != nil {
			return err
		}
		for _, id := range ids {
			match, err = loadWeeklyTemplate(ctx, tx, task, id, terms)
			if err != nil || match != nil {
				return err
			}
		}
		return nil
	})
	return match, err
}

func loadWeeklyTemplate(ctx context.Context, db *store.Store, task core.Task, nodeID string, terms []string) (*WeeklyTemplateMatch, error) {
	node, err := db.GetMemoryNode(ctx, nodeID)
	if err != nil || node == nil {
		return nil, err
	}
	pin, ok := adoptionPin(*node)
	if !ok || weekly.RestrictedText(pin.Reference(), terms) {
		return nil, nil
	}
	ownerID, _ := node.Metadata["task_id"].(string)
	owner, err := db.GetTask(ctx, ownerID)
	if err != nil || owner == nil {
		return nil, err
	}
	if owner.Kind != core.TaskKindWeeklyReport || owner.Scope != task.Scope ||
		weekly.ProjectID(*owner) != weekly.ProjectID(task) || weekly.CustomerID(*owner) != weekly.CustomerID(task) {
		return nil, nil
	}
	if project, bound := node.Metadata["project_id"].(string); bound && project != weekly.ProjectID(task) {
		return nil, nil
	}
	if customer, bound := node.Metadata["customer_id"].(string); bound && customer != weekly.CustomerID(task) {
		return nil, nil
	}
	artifact, err := db.GetDraftVersion(ctx, ownerID, pin.ArtifactID, pin.Version)
	if errors.Is(err, store.ErrDraftNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(artifact.Content))
	if !VerifyPin(pin, artifact) || pin.ContentSHA256 != hex.EncodeToString(digest[:]) || !weekly.ArtifactTextAllowed(artifact, terms) {
		return nil, nil
	}
	allowed, err := weekly.OutputAllowed(ctx, db, *owner, artifact)
	if err != nil || !allowed {
		return nil, err
	}
	riskFirst, _ := node.Metadata["risk_first"].(bool)
	return &WeeklyTemplateMatch{Pin: pin, TaskID: ownerID, RiskFirst: riskFirst}, nil
}
