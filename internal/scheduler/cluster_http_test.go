package scheduler

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func newTestCluster(t *testing.T, token string) (*ClusterLeaseHandler, *MultiNodeCoordinator, *store.Store) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	coord := NewMultiNodeCoordinator(st)
	handler := NewClusterLeaseHandler(coord, token)
	return handler, coord, st
}

func TestClusterLeaseAuthRejection(t *testing.T) {
	h, _, _ := newTestCluster(t, "s3cr3t-cluster-token")
	srv := httptest.NewServer(h)
	defer srv.Close()

	ctx := context.Background()

	// Missing token -> 401.
	noAuth := NewClusterLeaseClient(srv.URL, "", nil)
	if _, err := noAuth.Acquire(ctx, LeaseAcquireRequest{TaskID: "t1", NodeID: "n1", Epoch: 1}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for missing token, got %v", err)
	}

	// Wrong token -> 401.
	badAuth := NewClusterLeaseClient(srv.URL, "wrong-token", nil)
	if _, err := badAuth.Heartbeat(ctx, LeaseHeartbeatRequest{TaskID: "t1", NodeID: "n1", Epoch: 1}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for wrong token, got %v", err)
	}

	// Empty server token fails closed -> 401.
	emptyH, _, _ := newTestCluster(t, "")
	emptySrv := httptest.NewServer(emptyH)
	defer emptySrv.Close()
	c := NewClusterLeaseClient(emptySrv.URL, "anything", nil)
	if _, err := c.Reconcile(ctx, LeaseReconcileRequest{TaskID: "t1"}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected fail-closed ErrUnauthorized when server token is empty, got %v", err)
	}
}

func TestClusterLeaseHeartbeatRenewalAndStaleEpoch409(t *testing.T) {
	h, _, _ := newTestCluster(t, "cluster-tok")
	baseNow := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	curNow := baseNow
	h.nowFn = func() time.Time { return curNow }

	srv := httptest.NewServer(h)
	defer srv.Close()

	client := NewClusterLeaseClient(srv.URL, "cluster-tok", nil)
	ctx := context.Background()

	// Acquire epoch 1.
	lease, err := client.Acquire(ctx, LeaseAcquireRequest{
		TaskID:     "task-split",
		NodeID:     "host-a",
		Epoch:      1,
		ItemIDs:    []string{"item-1", "item-2"},
		TTLSeconds: 60,
	})
	if err != nil {
		t.Fatalf("acquire epoch 1 failed: %v", err)
	}
	if !lease.ExpiresAt.Equal(baseNow.Add(60 * time.Second)) {
		t.Fatalf("unexpected expiry: %v", lease.ExpiresAt)
	}

	// Renew via heartbeat.
	curNow = baseNow.Add(30 * time.Second)
	renewed, err := client.Heartbeat(ctx, LeaseHeartbeatRequest{
		TaskID:     "task-split",
		NodeID:     "host-a",
		Epoch:      1,
		TTLSeconds: 120,
	})
	if err != nil {
		t.Fatalf("heartbeat renewal failed: %v", err)
	}
	if !renewed.ExpiresAt.Equal(curNow.Add(120 * time.Second)) {
		t.Fatalf("expected renewed expiry %v, got %v", curNow.Add(120*time.Second), renewed.ExpiresAt)
	}

	// Bump lease to epoch 2 and confirm item-1 receipt.
	if _, err := client.Acquire(ctx, LeaseAcquireRequest{
		TaskID:  "task-split",
		NodeID:  "host-a",
		Epoch:   2,
		ItemIDs: []string{"item-1", "item-2"},
	}); err != nil {
		t.Fatalf("acquire epoch 2 failed: %v", err)
	}
	comp, err := client.Complete(ctx, LeaseCompleteRequest{
		TaskID:       "task-split",
		NodeID:       "host-a",
		Epoch:        2,
		CompletedIDs: []string{"item-1"},
	})
	if err != nil || !comp.Accepted {
		t.Fatalf("complete epoch 2 failed: %+v err=%v", comp, err)
	}

	// Stale epoch 1 MUST return 409 Conflict across acquire, heartbeat, and complete.
	var httpErr *ClusterHTTPError
	_, err = client.Acquire(ctx, LeaseAcquireRequest{
		TaskID:  "task-split",
		NodeID:  "host-a",
		Epoch:   1,
		ItemIDs: []string{"bogus"},
	})
	if !errors.Is(err, ErrStaleEpoch) || !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 stale epoch on acquire, got %v", err)
	}

	_, err = client.Heartbeat(ctx, LeaseHeartbeatRequest{
		TaskID: "task-split",
		NodeID: "host-a",
		Epoch:  1,
	})
	if !errors.Is(err, ErrStaleEpoch) || !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 stale epoch on heartbeat, got %v", err)
	}

	_, err = client.Complete(ctx, LeaseCompleteRequest{
		TaskID:       "task-split",
		NodeID:       "host-a",
		Epoch:        1,
		CompletedIDs: []string{"item-2"},
	})
	if !errors.Is(err, ErrStaleEpoch) || !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 stale epoch on complete, got %v", err)
	}

	// Verify confirmed receipt (item-1) and epoch (2) were NOT overwritten.
	leases, err := h.coord.store.ListNodeLeasesByTask(ctx, "task-split")
	if err != nil || len(leases) != 1 {
		t.Fatalf("expected 1 lease, got %+v err=%v", leases, err)
	}
	if leases[0].Epoch != 2 || len(leases[0].CompletedIDs) != 1 || leases[0].CompletedIDs[0] != "item-1" {
		t.Fatalf("confirmed lease corrupted after stale epoch attempts: %+v", leases[0])
	}

	// Revoked lease with matching epoch MUST return 409 (lease_revoked) and preserve confirmed receipts.
	revoked := leases[0]
	revoked.State = "revoked"
	if err := h.coord.store.UpsertNodeLease(ctx, revoked); err != nil {
		t.Fatal(err)
	}
	_, err = client.Complete(ctx, LeaseCompleteRequest{
		TaskID:       "task-split",
		NodeID:       "host-a",
		Epoch:        2,
		CompletedIDs: []string{"item-2"},
	})
	if !errors.Is(err, ErrStaleEpoch) || !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusConflict || httpErr.Code != "lease_revoked" {
		t.Fatalf("expected 409 lease_revoked on complete, got %v", err)
	}
	after, err := h.coord.store.ListNodeLeasesByTask(ctx, "task-split")
	if err != nil || len(after) != 1 || len(after[0].CompletedIDs) != 1 || after[0].CompletedIDs[0] != "item-1" {
		t.Fatalf("revoked lease mutated on rejected complete: %+v err=%v", after, err)
	}
}

func TestClusterDisconnectReconciliation(t *testing.T) {
	h, coord, st := newTestCluster(t, "cluster-tok")
	srv := httptest.NewServer(h)
	defer srv.Close()

	baseNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()

	// Expired host-offline has item-a completed and item-b unconfirmed.
	if err := st.UpsertNodeLease(ctx, core.NodeLease{
		NodeID:       "host-offline",
		TaskID:       "task-rec",
		Epoch:        3,
		State:        "active",
		ItemIDs:      []string{"item-a", "item-b"},
		CompletedIDs: []string{"item-a"},
		ExpiresAt:    baseNow.Add(-10 * time.Second),
		UpdatedAt:    baseNow.Add(-2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	// Active host-online is still alive.
	if err := st.UpsertNodeLease(ctx, core.NodeLease{
		NodeID:    "host-online",
		TaskID:    "task-rec",
		Epoch:     3,
		State:     "active",
		ItemIDs:   []string{"item-c"},
		ExpiresAt: baseNow.Add(5 * time.Minute),
		UpdatedAt: baseNow,
	}); err != nil {
		t.Fatal(err)
	}

	client := NewClusterLeaseClient(srv.URL, "cluster-tok", nil)
	res, err := client.Reconcile(ctx, LeaseReconcileRequest{TaskID: "task-rec", Now: baseNow})
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if len(res.ExpiredNodes) != 1 || res.ExpiredNodes[0] != "host-offline" {
		t.Fatalf("unexpected expired nodes: %+v", res.ExpiredNodes)
	}
	if len(res.ActiveNodes) != 1 || res.ActiveNodes[0] != "host-online" {
		t.Fatalf("unexpected active nodes: %+v", res.ActiveNodes)
	}
	if len(res.UncertainItems) != 1 || res.UncertainItems[0].ItemID != "item-b" || res.UncertainItems[0].Replayable {
		t.Fatalf("expected only item-b uncertain & non-replayable, got %+v", res.UncertainItems)
	}

	// Confirm item-a stayed completed and host-offline transitioned to offline.
	leases, err := coord.store.ListNodeLeasesByTask(ctx, "task-rec")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range leases {
		if l.NodeID == "host-offline" {
			if l.State != "offline" || len(l.CompletedIDs) != 1 || l.CompletedIDs[0] != "item-a" {
				t.Fatalf("unexpected offline lease after reconcile: %+v", l)
			}
		}
	}
}

func TestClusterLeaseTLSLoopbackHandshake(t *testing.T) {
	tlsCfg, err := TLSConfig(TLSOptions{})
	if err != nil {
		t.Fatalf("TLSConfig failed: %v", err)
	}
	if tlsCfg.MinVersion < tls.VersionTLS12 {
		t.Fatalf("expected MinVersion >= TLS 1.2, got %d", tlsCfg.MinVersion)
	}

	h, _, _ := newTestCluster(t, "tls-tok")
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = tlsCfg.Clone()
	srv.StartTLS()
	defer srv.Close()

	// Use the server's trusted test client transport while enforcing TLS 1.2+.
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.MinVersion = tls.VersionTLS12
	httpClient := &http.Client{Transport: tr, Timeout: 5 * time.Second}

	client := NewClusterLeaseClient(srv.URL, "tls-tok", httpClient)
	lease, err := client.Acquire(context.Background(), LeaseAcquireRequest{
		TaskID:  "task-tls",
		NodeID:  "node-tls",
		Epoch:   1,
		ItemIDs: []string{"secure-item"},
	})
	if err != nil {
		t.Fatalf("TLS loopback acquire failed: %v", err)
	}
	if lease.State != "active" || lease.Epoch != 1 {
		t.Fatalf("unexpected lease over TLS: %+v", lease)
	}
}
