package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

// MemoryDeletion reports the effect of a deletion within the source's scope.
type MemoryDeletion struct {
	MemoryIDs     []string `json:"memory_ids"`
	EdgeCount     int64    `json:"edge_count"`
	FeedbackCount int64    `json:"feedback_count"`
	EvalCaseCount int64    `json:"eval_case_count"`
	WaitingCount  int64    `json:"waiting_count"`
}

// MemorySourceIDs returns explicit provenance links from a derived memory.
func MemorySourceIDs(node core.MemoryNode) []string {
	var ids []string
	if id, ok := node.Metadata["correction_episode_id"].(string); ok && id != "" {
		ids = append(ids, id)
	}
	switch values := node.Metadata["source_memory_ids"].(type) {
	case []string:
		ids = append(ids, values...)
	case []any:
		for _, value := range values {
			if id, ok := value.(string); ok && id != "" {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// MemoryDependants walks explicit provenance and forward distillation edges.
// Ground edges can attach supporting evidence in either direction and carry no ownership.
func MemoryDependants(scope string, seeds []string, nodes []core.MemoryNode, edges []core.MemoryEdge) []string {
	byID := make(map[string]core.MemoryNode, len(nodes))
	for _, node := range nodes {
		byID[node.ID] = node
	}
	dependants := make(map[string][]string)
	addDependant := func(source string, derived core.MemoryNode) {
		if parent, exists := byID[source]; exists {
			parentCustomer, _ := parent.Metadata["customer_id"].(string)
			derivedCustomer, _ := derived.Metadata["customer_id"].(string)
			if parent.Scope != scope || (parentCustomer != "" && parentCustomer != derivedCustomer) {
				return
			}
		}
		dependants[source] = append(dependants[source], derived.ID)
	}
	for _, n := range nodes {
		if n.Scope != scope {
			continue
		}
		for _, source := range MemorySourceIDs(n) {
			addDependant(source, n)
		}
		if root, _ := n.Metadata["legacy_branch_of"].(string); root != "" {
			// The original identifier can be occupied by a conflict in another scope.
			dependants[root] = append(dependants[root], n.ID)
		}
	}
	for _, e := range edges {
		if target, exists := byID[e.ToID]; e.Type == core.EdgeDistill && exists && target.Scope == scope {
			addDependant(e.FromID, target)
		}
	}
	seen := make(map[string]bool)
	var ids []string
	for len(seeds) != 0 {
		id := seeds[0]
		seeds = seeds[1:]
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
			seeds = append(seeds, dependants[id]...)
		}
	}
	slices.Sort(ids)
	return ids
}

func (s *Store) MemoryDeletionImpact(ctx context.Context, nodeID, scope string) (MemoryDeletion, error) {
	nodes, err := s.ListMemoryNodes(ctx, "")
	if err != nil {
		return MemoryDeletion{}, err
	}
	edges, err := s.ListMemoryEdges(ctx)
	if err != nil {
		return MemoryDeletion{}, err
	}
	ids := MemoryDependants(scope, []string{nodeID}, nodes, edges)
	out := MemoryDeletion{MemoryIDs: ids}
	deletedNodes := make(map[string]bool, len(ids))
	for _, id := range ids {
		deletedNodes[id] = true
	}
	for _, node := range nodes {
		if node.Scope != scope {
			delete(deletedNodes, node.ID)
		}
	}
	for _, e := range edges {
		if deletedNodes[e.FromID] || deletedNodes[e.ToID] {
			out.EdgeCount++
		}
	}
	seenEvals := make(map[string]bool)
	for _, id := range ids {
		var feedback, waiting int64
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM routing_feedback WHERE source_memory_id = ? AND scope = ?`, id, scope).Scan(&feedback); err != nil {
			return MemoryDeletion{}, err
		}
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM waiting_items WHERE id = ? AND scope = ?`, "wait-correction-"+id, scope).Scan(&waiting); err != nil {
			return MemoryDeletion{}, err
		}
		rows, err := s.db.QueryContext(ctx, `SELECT e.id FROM eval_case_memory_sources l JOIN eval_cases e ON e.id = l.case_id
			WHERE l.memory_id = ? AND e.scope = ?`, id, scope)
		if err != nil {
			return MemoryDeletion{}, err
		}
		for rows.Next() {
			var caseID string
			if err := rows.Scan(&caseID); err != nil {
				rows.Close()
				return MemoryDeletion{}, err
			}
			seenEvals[caseID] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return MemoryDeletion{}, err
		}
		out.FeedbackCount += feedback
		out.WaitingCount += waiting
	}
	out.EvalCaseCount = int64(len(seenEvals))
	return out, nil
}

func (s *Store) ApplyMemoryTombstoneWithImpact(ctx context.Context, tomb core.MemoryTombstone) (MemoryDeletion, error) {
	var impact MemoryDeletion
	err := s.AssetTransaction(ctx, func(tx *Store) error {
		if tomb.NodeID == "" || tomb.Scope == "" {
			return errors.New("store: tombstone requires a memory ID and scope")
		}
		if tomb.DeletedAt.IsZero() {
			tomb.DeletedAt = time.Now().UTC()
		}
		var err error
		impact, err = tx.MemoryDeletionImpact(ctx, tomb.NodeID, tomb.Scope)
		if err != nil {
			return err
		}
		for _, id := range impact.MemoryIDs {
			for _, stmt := range []string{
				`DELETE FROM eval_cases WHERE scope = ?2 AND id IN (SELECT case_id FROM eval_case_memory_sources WHERE memory_id = ?1)`,
				`DELETE FROM waiting_items WHERE id = 'wait-correction-' || ?1 AND scope = ?2`,
				`DELETE FROM routing_feedback WHERE source_memory_id = ?1 AND scope = ?2`,
				`DELETE FROM memory_fts WHERE node_id = ?1 AND scope = ?2`,
				`DELETE FROM memory_edges WHERE (from_id = ?1 OR to_id = ?1)
					AND NOT EXISTS (SELECT 1 FROM memory_nodes WHERE id = ?1 AND scope <> ?2)`,
				`DELETE FROM memory_nodes WHERE id = ?1 AND scope = ?2`,
			} {
				if _, err := tx.db.ExecContext(ctx, stmt, id, tomb.Scope); err != nil {
					return err
				}
			}
			derived := tomb
			derived.NodeID = id
			if err := tx.InsertTombstone(ctx, derived); err != nil {
				return err
			}
		}
		return nil
	})
	return impact, err
}
