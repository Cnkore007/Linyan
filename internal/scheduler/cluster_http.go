package scheduler

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

const (
	clusterAcquirePath   = "/cluster/leases/acquire"
	clusterHeartbeatPath = "/cluster/leases/heartbeat"
	clusterCompletePath  = "/cluster/leases/complete"
	clusterReconcilePath = "/cluster/leases/reconcile"

	defaultClusterLeaseTTL = 15 * time.Minute
	maxClusterBodyBytes    = 1 << 20 // 1 MiB
)

var (
	// ErrUnauthorized indicates missing or invalid shared bearer authentication.
	ErrUnauthorized = errors.New("cluster: unauthorized")
	// ErrStaleEpoch indicates a lease mutation carried an epoch older than the current lease epoch.
	ErrStaleEpoch = errors.New("cluster: stale epoch conflict")
)

// ClusterHTTPError wraps structured HTTP error responses from ClusterLeaseHandler.
type ClusterHTTPError struct {
	StatusCode   int    `json:"-"`
	Code         string `json:"error"`
	Message      string `json:"message,omitempty"`
	CurrentEpoch int64  `json:"current_epoch,omitempty"`
	Requested    int64  `json:"requested_epoch,omitempty"`
}

func (e *ClusterHTTPError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("cluster http %d (%s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("cluster http %d (%s)", e.StatusCode, e.Code)
}

func (e *ClusterHTTPError) Unwrap() error {
	switch e.StatusCode {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusConflict:
		return ErrStaleEpoch
	default:
		return nil
	}
}

// TLSOptions configures optional TLS 1.2+ transport security for cluster lease RPC.
type TLSOptions struct {
	CertFile     string
	KeyFile      string
	ClientCAFile string // Optional: enables mTLS client verification when provided
	RootCAFile   string // Optional: trusted CA bundle for clients
	ServerName   string
}

// TLSConfig builds a *tls.Config enforcing TLS 1.2+ with optional cert/CA files.
func TLSConfig(opts TLSOptions) (*tls.Config, error) {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: opts.ServerName,
	}
	if opts.CertFile != "" || opts.KeyFile != "" {
		cert, err := tls.LoadX509KeyPair(opts.CertFile, opts.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("cluster tls: load key pair: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	if opts.ClientCAFile != "" {
		pool, err := loadCertPool(opts.ClientCAFile)
		if err != nil {
			return nil, fmt.Errorf("cluster tls: load client CA: %w", err)
		}
		cfg.ClientCAs = pool
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	}
	if opts.RootCAFile != "" {
		pool, err := loadCertPool(opts.RootCAFile)
		if err != nil {
			return nil, fmt.Errorf("cluster tls: load root CA: %w", err)
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

func loadCertPool(path string) (*x509.CertPool, error) {
	pemData, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemData) {
		return nil, fmt.Errorf("no valid PEM certificates in %s", path)
	}
	return pool, nil
}

// LeaseAcquireRequest acquires or re-activates an epoch-fenced node lease.
type LeaseAcquireRequest struct {
	TaskID     string   `json:"task_id"`
	NodeID     string   `json:"node_id"`
	Epoch      int64    `json:"epoch"`
	ItemIDs    []string `json:"item_ids,omitempty"`
	TTLSeconds int      `json:"ttl_seconds,omitempty"`
}

// LeaseHeartbeatRequest renews an active lease without changing completed receipts.
type LeaseHeartbeatRequest struct {
	TaskID     string `json:"task_id"`
	NodeID     string `json:"node_id"`
	Epoch      int64  `json:"epoch"`
	TTLSeconds int    `json:"ttl_seconds,omitempty"`
}

// LeaseCompleteRequest records confirmed item completions for an epoch-fenced lease.
type LeaseCompleteRequest struct {
	TaskID       string   `json:"task_id"`
	NodeID       string   `json:"node_id"`
	Epoch        int64    `json:"epoch"`
	CompletedIDs []string `json:"completed_ids"`
}

// LeaseCompleteResponse returns whether completion was accepted alongside the resulting lease.
type LeaseCompleteResponse struct {
	Accepted bool           `json:"accepted"`
	Lease    core.NodeLease `json:"lease"`
}

// LeaseReconcileRequest triggers disconnect reconciliation for expired leases of a task.
type LeaseReconcileRequest struct {
	TaskID string    `json:"task_id"`
	Now    time.Time `json:"now,omitempty"`
}

// UncertainItem marks an item belonging to an expired/disconnected lease for manual/state verification.
type UncertainItem struct {
	NodeID     string `json:"node_id"`
	TaskID     string `json:"task_id"`
	ItemID     string `json:"item_id"`
	Epoch      int64  `json:"epoch"`
	State      string `json:"state"`      // "unknown_needs_verification"
	Replayable bool   `json:"replayable"` // always false
	Reason     string `json:"reason"`
}

// ReconcileResult summarizes leases expired during disconnect reconciliation and non-replayable uncertain items.
type ReconcileResult struct {
	TaskID         string          `json:"task_id"`
	ReconciledAt   time.Time       `json:"reconciled_at"`
	ExpiredNodes   []string        `json:"expired_nodes,omitempty"`
	ActiveNodes    []string        `json:"active_nodes,omitempty"`
	UncertainItems []UncertainItem `json:"uncertain_items,omitempty"`
	ReportNote     string          `json:"report_note"`
}

// ReconcileDisconnected expires stale node leases and returns uncertain items marked for verification
// without erasing confirmed completions or replaying side effects.
func (m *MultiNodeCoordinator) ReconcileDisconnected(ctx context.Context, taskID string, now time.Time) (ReconcileResult, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	leases, err := m.store.ListNodeLeasesByTask(ctx, taskID)
	if err != nil {
		return ReconcileResult{}, err
	}

	res := ReconcileResult{
		TaskID:       taskID,
		ReconciledAt: now,
	}
	for _, l := range leases {
		expired := !l.ExpiresAt.IsZero() && !l.ExpiresAt.After(now)
		if (l.State == "active" && expired) || l.State == "offline" {
			if l.State == "active" {
				l.State = "offline"
				l.UpdatedAt = now
				if err := m.store.UpsertNodeLease(ctx, l); err != nil {
					return ReconcileResult{}, err
				}
			}
			res.ExpiredNodes = append(res.ExpiredNodes, l.NodeID)

			done := make(map[string]struct{}, len(l.CompletedIDs))
			for _, id := range l.CompletedIDs {
				done[id] = struct{}{}
			}
			for _, id := range l.ItemIDs {
				if _, ok := done[id]; ok {
					continue
				}
				res.UncertainItems = append(res.UncertainItems, UncertainItem{
					NodeID:     l.NodeID,
					TaskID:     taskID,
					ItemID:     id,
					Epoch:      l.Epoch,
					State:      "unknown_needs_verification",
					Replayable: false,
					Reason:     "节点租约已过期且未收到确认回执，已标记为待核验，禁止盲目重放。",
				})
			}
			continue
		}
		if l.State == "active" {
			res.ActiveNodes = append(res.ActiveNodes, l.NodeID)
		}
	}

	res.ReportNote = fmt.Sprintf(
		"已过期离线节点 %d 个，在线活跃节点 %d 个；%d 项未确认任务已标记为待核验（未重放副作用）。",
		len(res.ExpiredNodes), len(res.ActiveNodes), len(res.UncertainItems),
	)
	return res, nil
}

// ClusterLeaseHandler exposes authenticated HTTP/TLS lease coordination endpoints wrapping MultiNodeCoordinator.
type ClusterLeaseHandler struct {
	coord     *MultiNodeCoordinator
	authToken string
	leaseTTL  time.Duration
	nowFn     func() time.Time
	mu        sync.Mutex
}

// NewClusterLeaseHandler creates a new handler enforcing constant-time shared bearer token authentication.
// If authToken is empty, all requests fail closed with HTTP 401.
func NewClusterLeaseHandler(coord *MultiNodeCoordinator, authToken string) *ClusterLeaseHandler {
	return &ClusterLeaseHandler{
		coord:     coord,
		authToken: authToken,
		leaseTTL:  defaultClusterLeaseTTL,
		nowFn:     func() time.Time { return time.Now().UTC() },
	}
}

func (h *ClusterLeaseHandler) ttlFor(seconds int) time.Duration {
	if seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if h.leaseTTL > 0 {
		return h.leaseTTL
	}
	return defaultClusterLeaseTTL
}

func (h *ClusterLeaseHandler) now() time.Time {
	if h.nowFn != nil {
		return h.nowFn().UTC()
	}
	return time.Now().UTC()
}

func checkBearerToken(r *http.Request, expected string) bool {
	if expected == "" {
		return false
	}
	authz := r.Header.Get("Authorization")
	scheme, token, ok := strings.Cut(authz, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	token = strings.TrimSpace(token)
	return subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

func (h *ClusterLeaseHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !checkBearerToken(r, h.authToken) {
		writeClusterJSON(w, http.StatusUnauthorized, ClusterHTTPError{
			Code:    "unauthorized",
			Message: "missing or invalid bearer token",
		})
		return
	}
	if r.Method != http.MethodPost {
		writeClusterJSON(w, http.StatusMethodNotAllowed, ClusterHTTPError{
			Code:    "method_not_allowed",
			Message: "only POST is permitted",
		})
		return
	}

	switch r.URL.Path {
	case clusterAcquirePath:
		h.handleAcquire(w, r)
	case clusterHeartbeatPath:
		h.handleHeartbeat(w, r)
	case clusterCompletePath:
		h.handleComplete(w, r)
	case clusterReconcilePath:
		h.handleReconcile(w, r)
	default:
		writeClusterJSON(w, http.StatusNotFound, ClusterHTTPError{
			Code:    "not_found",
			Message: "unknown cluster lease endpoint",
		})
	}
}

func (h *ClusterLeaseHandler) findLease(ctx context.Context, taskID, nodeID string) (*core.NodeLease, error) {
	leases, err := h.coord.store.ListNodeLeasesByTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	for i := range leases {
		if leases[i].NodeID == nodeID {
			return &leases[i], nil
		}
	}
	return nil, nil
}

func (h *ClusterLeaseHandler) handleAcquire(w http.ResponseWriter, r *http.Request) {
	var req LeaseAcquireRequest
	if err := decodeClusterJSON(r.Body, &req); err != nil {
		writeClusterJSON(w, http.StatusBadRequest, ClusterHTTPError{Code: "invalid_request", Message: err.Error()})
		return
	}
	if req.TaskID == "" || req.NodeID == "" || req.Epoch <= 0 {
		writeClusterJSON(w, http.StatusBadRequest, ClusterHTTPError{
			Code:    "invalid_request",
			Message: "task_id, node_id, and positive epoch are required",
		})
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	existing, err := h.findLease(r.Context(), req.TaskID, req.NodeID)
	if err != nil {
		writeClusterJSON(w, http.StatusInternalServerError, ClusterHTTPError{Code: "store_error", Message: err.Error()})
		return
	}

	now := h.now()
	var lease core.NodeLease
	if existing != nil {
		if req.Epoch < existing.Epoch {
			writeClusterJSON(w, http.StatusConflict, ClusterHTTPError{
				Code:         "stale_epoch",
				Message:      "requested epoch is older than current lease epoch",
				CurrentEpoch: existing.Epoch,
				Requested:    req.Epoch,
			})
			return
		}
		if existing.State == "revoked" && req.Epoch == existing.Epoch {
			writeClusterJSON(w, http.StatusConflict, ClusterHTTPError{
				Code:         "lease_revoked",
				Message:      "cannot re-acquire revoked lease with same epoch",
				CurrentEpoch: existing.Epoch,
				Requested:    req.Epoch,
			})
			return
		}
		// Never discard already confirmed completions or assigned items on re-acquire / epoch bump.
		lease = *existing
		lease.ItemIDs = mergeUniqueIDs(existing.ItemIDs, req.ItemIDs)
	} else {
		lease = core.NodeLease{
			NodeID:  req.NodeID,
			TaskID:  req.TaskID,
			ItemIDs: mergeUniqueIDs(nil, req.ItemIDs),
		}
	}

	lease.Epoch = req.Epoch
	lease.State = "active"
	lease.ExpiresAt = now.Add(h.ttlFor(req.TTLSeconds))
	lease.UpdatedAt = now
	if err := h.coord.store.UpsertNodeLease(r.Context(), lease); err != nil {
		writeClusterJSON(w, http.StatusInternalServerError, ClusterHTTPError{Code: "store_error", Message: err.Error()})
		return
	}
	writeClusterJSON(w, http.StatusOK, lease)
}

func (h *ClusterLeaseHandler) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	var req LeaseHeartbeatRequest
	if err := decodeClusterJSON(r.Body, &req); err != nil {
		writeClusterJSON(w, http.StatusBadRequest, ClusterHTTPError{Code: "invalid_request", Message: err.Error()})
		return
	}
	if req.TaskID == "" || req.NodeID == "" || req.Epoch <= 0 {
		writeClusterJSON(w, http.StatusBadRequest, ClusterHTTPError{
			Code:    "invalid_request",
			Message: "task_id, node_id, and positive epoch are required",
		})
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	existing, err := h.findLease(r.Context(), req.TaskID, req.NodeID)
	if err != nil {
		writeClusterJSON(w, http.StatusInternalServerError, ClusterHTTPError{Code: "store_error", Message: err.Error()})
		return
	}
	if existing == nil {
		writeClusterJSON(w, http.StatusNotFound, ClusterHTTPError{Code: "lease_not_found", Message: "lease does not exist"})
		return
	}
	if req.Epoch < existing.Epoch {
		writeClusterJSON(w, http.StatusConflict, ClusterHTTPError{
			Code:         "stale_epoch",
			Message:      "heartbeat epoch is older than current lease epoch",
			CurrentEpoch: existing.Epoch,
			Requested:    req.Epoch,
		})
		return
	}
	if existing.State == "revoked" && req.Epoch == existing.Epoch {
		writeClusterJSON(w, http.StatusConflict, ClusterHTTPError{
			Code:         "lease_revoked",
			Message:      "revoked lease cannot be renewed with same epoch",
			CurrentEpoch: existing.Epoch,
			Requested:    req.Epoch,
		})
		return
	}

	now := h.now()
	existing.Epoch = req.Epoch
	existing.State = "active"
	existing.ExpiresAt = now.Add(h.ttlFor(req.TTLSeconds))
	existing.UpdatedAt = now
	if err := h.coord.store.UpsertNodeLease(r.Context(), *existing); err != nil {
		writeClusterJSON(w, http.StatusInternalServerError, ClusterHTTPError{Code: "store_error", Message: err.Error()})
		return
	}
	writeClusterJSON(w, http.StatusOK, *existing)
}

func (h *ClusterLeaseHandler) handleComplete(w http.ResponseWriter, r *http.Request) {
	var req LeaseCompleteRequest
	if err := decodeClusterJSON(r.Body, &req); err != nil {
		writeClusterJSON(w, http.StatusBadRequest, ClusterHTTPError{Code: "invalid_request", Message: err.Error()})
		return
	}
	if req.TaskID == "" || req.NodeID == "" || req.Epoch <= 0 {
		writeClusterJSON(w, http.StatusBadRequest, ClusterHTTPError{
			Code:    "invalid_request",
			Message: "task_id, node_id, and positive epoch are required",
		})
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	existing, err := h.findLease(r.Context(), req.TaskID, req.NodeID)
	if err != nil {
		writeClusterJSON(w, http.StatusInternalServerError, ClusterHTTPError{Code: "store_error", Message: err.Error()})
		return
	}
	if existing == nil {
		writeClusterJSON(w, http.StatusNotFound, ClusterHTTPError{Code: "lease_not_found", Message: "lease does not exist"})
		return
	}
	if req.Epoch < existing.Epoch {
		writeClusterJSON(w, http.StatusConflict, ClusterHTTPError{
			Code:         "stale_epoch",
			Message:      "completion epoch is older than current lease epoch; existing receipts preserved",
			CurrentEpoch: existing.Epoch,
			Requested:    req.Epoch,
		})
		return
	}
	if existing.State == "revoked" && req.Epoch == existing.Epoch {
		writeClusterJSON(w, http.StatusConflict, ClusterHTTPError{
			Code:         "lease_revoked",
			Message:      "revoked lease cannot accept completions with same epoch",
			CurrentEpoch: existing.Epoch,
			Requested:    req.Epoch,
		})
		return
	}

	accepted, err := h.coord.CompleteBatch(r.Context(), req.TaskID, req.NodeID, req.Epoch, req.CompletedIDs)
	if err != nil {
		writeClusterJSON(w, http.StatusInternalServerError, ClusterHTTPError{Code: "store_error", Message: err.Error()})
		return
	}
	if !accepted {
		writeClusterJSON(w, http.StatusConflict, ClusterHTTPError{
			Code:         "stale_epoch",
			Message:      "stale completion rejected",
			CurrentEpoch: existing.Epoch,
			Requested:    req.Epoch,
		})
		return
	}

	updated, err := h.findLease(r.Context(), req.TaskID, req.NodeID)
	if err != nil || updated == nil {
		writeClusterJSON(w, http.StatusInternalServerError, ClusterHTTPError{Code: "store_error", Message: "failed to reload updated lease"})
		return
	}
	writeClusterJSON(w, http.StatusOK, LeaseCompleteResponse{
		Accepted: true,
		Lease:    *updated,
	})
}

func (h *ClusterLeaseHandler) handleReconcile(w http.ResponseWriter, r *http.Request) {
	var req LeaseReconcileRequest
	if err := decodeClusterJSON(r.Body, &req); err != nil {
		writeClusterJSON(w, http.StatusBadRequest, ClusterHTTPError{Code: "invalid_request", Message: err.Error()})
		return
	}
	if req.TaskID == "" {
		writeClusterJSON(w, http.StatusBadRequest, ClusterHTTPError{
			Code:    "invalid_request",
			Message: "task_id is required",
		})
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	now := req.Now
	if now.IsZero() {
		now = h.now()
	}
	res, err := h.coord.ReconcileDisconnected(r.Context(), req.TaskID, now)
	if err != nil {
		writeClusterJSON(w, http.StatusInternalServerError, ClusterHTTPError{Code: "store_error", Message: err.Error()})
		return
	}
	writeClusterJSON(w, http.StatusOK, res)
}

func decodeClusterJSON(body io.Reader, dst any) error {
	dec := json.NewDecoder(io.LimitReader(body, maxClusterBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func writeClusterJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func mergeUniqueIDs(existing, incoming []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	out := make([]string, 0, len(existing)+len(incoming))
	for _, id := range existing {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	for _, id := range incoming {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

// ClusterLeaseClient calls a ClusterLeaseHandler over HTTP/TLS using mandatory bearer authentication.
type ClusterLeaseClient struct {
	baseURL   string
	authToken string
	client    *http.Client
}

// NewClusterLeaseClient creates a client for the controlled cluster lease endpoints.
func NewClusterLeaseClient(baseURL, authToken string, client *http.Client) *ClusterLeaseClient {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &ClusterLeaseClient{
		baseURL:   strings.TrimRight(baseURL, "/"),
		authToken: authToken,
		client:    client,
	}
}

func (c *ClusterLeaseClient) Acquire(ctx context.Context, req LeaseAcquireRequest) (core.NodeLease, error) {
	var out core.NodeLease
	if err := c.postJSON(ctx, clusterAcquirePath, req, &out); err != nil {
		return core.NodeLease{}, err
	}
	return out, nil
}

func (c *ClusterLeaseClient) Heartbeat(ctx context.Context, req LeaseHeartbeatRequest) (core.NodeLease, error) {
	var out core.NodeLease
	if err := c.postJSON(ctx, clusterHeartbeatPath, req, &out); err != nil {
		return core.NodeLease{}, err
	}
	return out, nil
}

func (c *ClusterLeaseClient) Complete(ctx context.Context, req LeaseCompleteRequest) (LeaseCompleteResponse, error) {
	var out LeaseCompleteResponse
	if err := c.postJSON(ctx, clusterCompletePath, req, &out); err != nil {
		return LeaseCompleteResponse{}, err
	}
	return out, nil
}

func (c *ClusterLeaseClient) Reconcile(ctx context.Context, req LeaseReconcileRequest) (ReconcileResult, error) {
	var out ReconcileResult
	if err := c.postJSON(ctx, clusterReconcilePath, req, &out); err != nil {
		return ReconcileResult{}, err
	}
	return out, nil
}

func (c *ClusterLeaseClient) postJSON(ctx context.Context, path string, payload any, dst any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxClusterBodyBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &ClusterHTTPError{StatusCode: resp.StatusCode}
		if err := json.Unmarshal(raw, apiErr); err != nil || apiErr.Code == "" {
			apiErr.Code = "http_error"
			apiErr.Message = strings.TrimSpace(string(raw))
		}
		return apiErr
	}
	if dst == nil {
		return nil
	}
	return json.Unmarshal(raw, dst)
}
