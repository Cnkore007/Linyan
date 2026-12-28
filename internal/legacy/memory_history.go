package legacy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/store"
)

func mergeMemoryDeletions(ctx context.Context, target *store.Store, data snapshotContentsData) (map[string]bool, error) {
	localTombs, err := target.ListTombstones(ctx)
	if err != nil {
		return nil, err
	}
	// Build closure on archive references, even when a source was already deleted
	// on the destination or the old package omitted derived deletion records.
	allTombs := append(localTombs, data.tombs...)
	blocked := make(map[string]bool)
	byScope := make(map[string][]string)
	for _, tomb := range allTombs {
		byScope[tomb.Scope] = append(byScope[tomb.Scope], tomb.NodeID)
	}
	for scope, seeds := range byScope {
		for _, id := range store.MemoryDependants(scope, seeds, data.nodes, data.edges) {
			blocked[scope+"\x00"+id] = true
		}
	}
	for _, tomb := range data.tombs {
		if _, err := memory.ApplyTombstone(ctx, target, tomb); err != nil {
			return nil, err
		}
	}
	// Only add new derived tombstones. Existing local deletions keep their reason.
	for _, n := range data.nodes {
		if !blocked[n.Scope+"\x00"+n.ID] {
			continue
		}
		if _, err := memory.ApplyTombstone(ctx, target, core.MemoryTombstone{NodeID: n.ID, Scope: n.Scope, Reason: "derived_source_forgotten"}); err != nil {
			return nil, err
		}
	}
	return blocked, nil
}

func memoryContentDigest(n core.MemoryNode) [32]byte {
	n.CreatedAt, n.UpdatedAt = time.Time{}, time.Time{}
	n.Version = 0
	if len(n.Metadata) == 0 {
		n.Metadata = nil
	}
	content, _ := json.Marshal(n)
	return sha256.Sum256(content)
}

func memoryBranchID(n core.MemoryNode) string {
	return fmt.Sprintf("%s-branch-%x", n.ID, memoryContentDigest(n))
}

func remapMemorySources(ctx context.Context, target *store.Store, data []core.MemoryNode, mapped map[string]string, updated map[string]bool) error {
	for _, incoming := range data {
		id := mapped[incoming.ID]
		if id == "" || !updated[id] {
			continue
		}
		n, err := target.GetMemoryNode(ctx, id)
		if err != nil || n == nil {
			return err
		}
		changed := false
		if old, _ := n.Metadata["correction_episode_id"].(string); old != "" && mapped[old] != "" && mapped[old] != old {
			n.Metadata["correction_episode_id"] = mapped[old]
			changed = true
		}
		if sources, ok := n.Metadata["source_memory_ids"].([]any); ok {
			for i, source := range sources {
				old, _ := source.(string)
				if mapped[old] != "" && mapped[old] != old {
					sources[i] = mapped[old]
					changed = true
				}
			}
		}
		if mapped[n.SupersededBy] != "" && mapped[n.SupersededBy] != n.SupersededBy {
			n.SupersededBy = mapped[n.SupersededBy]
			changed = true
		}
		if changed {
			if err := target.UpsertMemoryNode(ctx, *n); err != nil {
				return err
			}
		}
	}
	return nil
}
