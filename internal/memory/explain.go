package memory

import (
	"context"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/store"
)

type Explanation struct {
	Node   core.MemoryNode      `json:"node"`
	Edges  []core.MemoryEdge    `json:"edges"`
	Impact store.MemoryDeletion `json:"impact"`
}

func (s *Service) Explain(ctx context.Context, id string) (*Explanation, error) {
	var result *Explanation
	err := s.store.AssetTransaction(ctx, func(tx *store.Store) error {
		node, err := tx.GetMemoryNode(ctx, id)
		if err != nil || node == nil {
			return err
		}
		impact, err := tx.MemoryDeletionImpact(ctx, id, node.Scope)
		if err != nil {
			return err
		}
		edges, err := tx.ListMemoryEdges(ctx)
		if err != nil {
			return err
		}
		result = &Explanation{Node: *node, Edges: []core.MemoryEdge{}, Impact: impact}
		for _, e := range edges {
			var otherID string
			switch id {
			case e.FromID:
				otherID = e.ToID
			case e.ToID:
				otherID = e.FromID
			default:
				continue
			}
			other, err := tx.GetMemoryNode(ctx, otherID)
			if err != nil {
				return err
			}
			if other != nil && other.Scope == node.Scope {
				result.Edges = append(result.Edges, e)
			}
		}
		return nil
	})
	return result, err
}

func (s *Service) ForgetWithImpact(ctx context.Context, nodeID, reason string) (store.MemoryDeletion, error) {
	var impact store.MemoryDeletion
	err := s.store.AssetTransaction(ctx, func(tx *store.Store) error {
		node, err := tx.GetMemoryNode(ctx, nodeID)
		if err != nil || node == nil {
			return err
		}
		impact, err = ApplyTombstone(ctx, tx, core.MemoryTombstone{NodeID: nodeID, Scope: node.Scope, Reason: reason})
		return err
	})
	return impact, err
}

// ApplyTombstone carries deletion through local memory and the evolution ledger.
func ApplyTombstone(ctx context.Context, st *store.Store, tomb core.MemoryTombstone) (store.MemoryDeletion, error) {
	var impact store.MemoryDeletion
	err := st.AssetTransaction(ctx, func(tx *store.Store) error {
		var err error
		impact, err = tx.ApplyMemoryTombstoneWithImpact(ctx, tomb)
		if err != nil {
			return err
		}
		project, ok := strings.CutPrefix(tomb.Scope, "project:")
		if !ok {
			return nil
		}
		for _, id := range impact.MemoryIDs {
			for _, ref := range []string{id, "memory:" + id} {
				if err := learning.New(tx).ForgetExecutionSource(ctx, project, ref); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return impact, err
}

func filterUnavailableSources(nodes map[string]core.MemoryNode, edges []core.MemoryEdge) {
	provenance := make(map[string][]string)
	for _, edge := range edges {
		if edge.Type == core.EdgeDistill {
			provenance[edge.ToID] = append(provenance[edge.ToID], edge.FromID)
		}
	}
	for changed := true; changed; {
		changed = false
		for id, node := range nodes {
			for _, sourceID := range append(store.MemorySourceIDs(node), provenance[id]...) {
				source, ok := nodes[sourceID]
				if !ok || source.Scope != node.Scope {
					delete(nodes, id)
					changed = true
					break
				}
			}
		}
	}
}
