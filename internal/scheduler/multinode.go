package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

// SplitPlan partitions work items between a standalone host and a local laptop
// without ever uploading local-only items to the remote host.
type SplitPlan struct {
	TaskID            string   `json:"task_id"`
	Epoch             int64    `json:"epoch"`
	HostItems         []string `json:"host_items"`
	LocalOnlyItems    []string `json:"local_only_items"`
	HostCompleted     []string `json:"host_completed"`
	LocalCompleted    []string `json:"local_completed"`
	PendingLocalItems []string `json:"pending_local_items"`
	ReportNote        string   `json:"report_note"`
}

// MultiNodeCoordinator manages single-writer epoch-fenced split execution.
type MultiNodeCoordinator struct {
	store *store.Store
}

func NewMultiNodeCoordinator(st *store.Store) *MultiNodeCoordinator {
	return &MultiNodeCoordinator{store: st}
}

// AssignSplit records epoch-fenced leases for standalone host items vs laptop-only items.
func (m *MultiNodeCoordinator) AssignSplit(ctx context.Context, taskID string, epoch int64, hostNodeID string, hostItems []string, localNodeID string, localItems []string) error {
	now := time.Now().UTC()
	if err := m.store.UpsertNodeLease(ctx, core.NodeLease{
		NodeID:    hostNodeID,
		TaskID:    taskID,
		Epoch:     epoch,
		State:     "active",
		ItemIDs:   hostItems,
		ExpiresAt: now.Add(15 * time.Minute),
		UpdatedAt: now,
	}); err != nil {
		return err
	}
	return m.store.UpsertNodeLease(ctx, core.NodeLease{
		NodeID:    localNodeID,
		TaskID:    taskID,
		Epoch:     epoch,
		State:     "active",
		ItemIDs:   localItems,
		ExpiresAt: now.Add(15 * time.Minute),
		UpdatedAt: now,
	})
}

// CompleteBatch records completed item IDs ONLY if the supplied epoch matches or exceeds
// the lease's current epoch (preventing stale reconnected nodes from overwriting newer receipts).
func (m *MultiNodeCoordinator) CompleteBatch(ctx context.Context, taskID, nodeID string, epoch int64, completedIDs []string) (bool, error) {
	leases, err := m.store.ListNodeLeasesByTask(ctx, taskID)
	if err != nil {
		return false, err
	}
	var current *core.NodeLease
	for i := range leases {
		if leases[i].NodeID == nodeID {
			current = &leases[i]
			break
		}
	}
	if current == nil {
		return false, fmt.Errorf("multinode: lease not found for node %s", nodeID)
	}
	if epoch < current.Epoch {
		// Stale epoch rejected silently to preserve consistency.
		return false, nil
	}

	merged := make(map[string]struct{}, len(current.CompletedIDs)+len(completedIDs))
	var out []string
	for _, id := range current.CompletedIDs {
		if _, ok := merged[id]; !ok {
			merged[id] = struct{}{}
			out = append(out, id)
		}
	}
	for _, id := range completedIDs {
		if _, ok := merged[id]; !ok {
			merged[id] = struct{}{}
			out = append(out, id)
		}
	}
	current.CompletedIDs = out
	current.Epoch = epoch
	current.UpdatedAt = time.Now().UTC()
	if err := m.store.UpsertNodeLease(ctx, *current); err != nil {
		return false, err
	}
	return true, nil
}

// BuildSplitReport summarizes what finished on the standalone host vs what awaits laptop reconnection.
func (m *MultiNodeCoordinator) BuildSplitReport(ctx context.Context, taskID, hostNodeID, localNodeID string) (SplitPlan, error) {
	leases, err := m.store.ListNodeLeasesByTask(ctx, taskID)
	if err != nil {
		return SplitPlan{}, err
	}
	plan := SplitPlan{TaskID: taskID}
	for _, l := range leases {
		if l.Epoch > plan.Epoch {
			plan.Epoch = l.Epoch
		}
		if l.NodeID == hostNodeID {
			plan.HostItems = l.ItemIDs
			plan.HostCompleted = l.CompletedIDs
		} else if l.NodeID == localNodeID {
			plan.LocalOnlyItems = l.ItemIDs
			plan.LocalCompleted = l.CompletedIDs
		}
	}

	doneLocal := make(map[string]struct{}, len(plan.LocalCompleted))
	for _, id := range plan.LocalCompleted {
		doneLocal[id] = struct{}{}
	}
	for _, id := range plan.LocalOnlyItems {
		if _, ok := doneLocal[id]; !ok {
			plan.PendingLocalItems = append(plan.PendingLocalItems, id)
		}
	}
	plan.ReportNote = fmt.Sprintf(
		"独立主机已完成 %d/%d 份；本机专属资料已完成 %d/%d 份（剩余 %d 份等待本机上线，未擅自外传）。",
		len(plan.HostCompleted), len(plan.HostItems),
		len(plan.LocalCompleted), len(plan.LocalOnlyItems),
		len(plan.PendingLocalItems),
	)
	return plan, nil
}
