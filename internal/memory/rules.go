package memory

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

const (
	confirmedRuleResult     = "confirmed_rule"
	correctionWaitingPrefix = "wait-correction-"
)

func isExplicitRule(n core.MemoryNode) bool {
	return n.Kind == core.MemorySemantic && (n.Result == confirmedRuleResult ||
		n.Title == "已确认规则" || n.Title == "用户确认规则" || strings.HasSuffix(n.Title, "周报规则"))
}

// ScopedRules loads confirmed, applicable rules independently of the recall query and limit.
// The task's exact scope precedes explicitly confirmed personal rules.
func (s *Service) ScopedRules(ctx context.Context, scope string, now time.Time) ([]core.MemoryNode, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var rules []core.MemoryNode
	err := s.store.AssetTransaction(ctx, func(tx *store.Store) error {
		ids, err := selectNodeIDs(ctx, tx, `
			SELECT n.id FROM memory_nodes n
			WHERE n.scope IN (?, ?) AND n.kind = ? AND n.confirmed = 1
			  AND (n.result = ? OR n.title IN ('已确认规则', '用户确认规则') OR n.title LIKE '%周报规则')
			  AND n.revoked_at IS NULL AND n.superseded_by = ''
			  AND NOT EXISTS (SELECT 1 FROM scoped_memory_tombstones t WHERE t.node_id = n.id AND t.scope = n.scope)
			  AND NOT EXISTS (SELECT 1 FROM memory_edges e JOIN memory_nodes from_n ON from_n.id = e.from_id
				WHERE e.to_id = n.id AND from_n.scope = n.scope AND e.type IN (?, ?))
			  AND NOT EXISTS (SELECT 1 FROM scoped_memory_tombstones t WHERE t.scope = n.scope AND t.node_id = json_extract(n.metadata_json, '$.correction_episode_id'))
			ORDER BY (n.scope = ?) DESC, n.id`, scope, core.ScopePersonal, core.MemorySemantic,
			confirmedRuleResult, core.EdgeSupersedes, core.EdgeRevokes, scope)
		if err != nil {
			return err
		}
		for _, id := range ids {
			n, err := tx.GetMemoryNode(ctx, id)
			if err != nil {
				return err
			}
			if n.ExpiresAt != nil && !now.Before(*n.ExpiresAt) {
				continue
			}
			usable := true
			for _, sourceID := range store.MemorySourceIDs(*n) {
				source, err := tx.GetMemoryNode(ctx, sourceID)
				if err != nil {
					return err
				}
				if source == nil || source.Scope != n.Scope || source.RevokedAt != nil || source.SupersededBy != "" || (source.ExpiresAt != nil && !now.Before(*source.ExpiresAt)) {
					usable = false
					break
				}
			}
			if usable {
				rules = append(rules, *n)
			}
		}
		return nil
	})
	return rules, err
}

func selectNodeIDs(ctx context.Context, tx *store.Store, query string, args ...any) ([]string, error) {
	rows, err := tx.Queries().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Service) addConfirmedRule(ctx context.Context, scope, text, source string, episode *core.MemoryNode) (core.MemoryNode, error) {
	rule := core.MemoryNode{
		Kind: core.MemorySemantic, Scope: scope, Title: "已确认规则", Text: text,
		Source: source, Confirmed: true, Result: confirmedRuleResult,
	}
	if episode != nil {
		rule.ArtifactID = episode.ArtifactID
		rule.Metadata = map[string]any{"correction_episode_id": episode.ID}
		if customer, bound := episode.Metadata["customer_id"].(string); bound {
			rule.Metadata["customer_id"] = customer
		}
	}
	saved, err := s.AddNode(ctx, rule)
	if err != nil || episode == nil {
		return saved, err
	}
	_, err = s.AddEdge(ctx, core.MemoryEdge{FromID: saved.ID, ToID: episode.ID, Type: core.EdgeGround})
	return saved, err
}

// WeeklyCorrectionVisible verifies the customer of a pending weekly correction.
func WeeklyCorrectionVisible(ctx context.Context, db *store.Store, task core.Task, item core.WaitingItem) (bool, error) {
	episodeID, correction := strings.CutPrefix(item.ID, correctionWaitingPrefix)
	if task.Kind != core.TaskKindWeeklyReport || !correction {
		return true, nil
	}
	episode, err := db.GetMemoryNode(ctx, episodeID)
	return episode != nil && weekly.MemoryMatchesCustomer(task, *episode), err
}

// ResolveWaiting records the user's decision and any explicit rule in one transaction.
func (s *Service) ResolveWaiting(ctx context.Context, id, resolution string, promote bool) (*core.WaitingItem, error) {
	var item *core.WaitingItem
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		var err error
		item, err = tx.GetWaitingItem(ctx, id)
		if err != nil {
			return err
		}
		if item == nil {
			return sql.ErrNoRows
		}
		if item.Resolved {
			return nil
		}
		if promote && item.Kind == "confirm_preference" {
			task, err := tx.GetTask(ctx, item.TaskID)
			if err != nil {
				return err
			}
			if task != nil && task.Kind == core.TaskKindWeeklyReport {
				visible, err := WeeklyCorrectionVisible(ctx, tx, *task, *item)
				if err != nil {
					return err
				}
				terms, err := weekly.ForbiddenTerms(ctx, tx, *task, nil)
				if err != nil {
					return err
				}
				if !visible || weekly.RestrictedText(item.Detail, terms) {
					return ErrWeeklyCorrectionRestricted
				}
			}
			if strings.TrimSpace(item.Detail) == "" || item.Scope == "" {
				return errors.New("规则内容和范围不能为空")
			}
			var episode *core.MemoryNode
			if episodeID, ok := strings.CutPrefix(item.ID, correctionWaitingPrefix); ok {
				episode, err = tx.GetMemoryNode(ctx, episodeID)
				if err != nil {
					return err
				}
				if episode == nil || episode.Scope != item.Scope {
					return errors.New("修正记录已不存在")
				}
			}
			if _, err := New(tx).addConfirmedRule(ctx, item.Scope, item.Detail, "waiting:"+item.ID, episode); err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		item.Resolved, item.Resolution, item.ResolvedAt = true, resolution, &now
		return tx.UpsertWaitingItem(ctx, *item)
	})
	return item, err
}
