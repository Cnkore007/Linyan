package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

const (
	// ACPModeSession executes session/new followed by session/prompt over JSON-RPC 2.0.
	ACPModeSession = "session"
	// ACPModeExecute executes a single acp/execute RPC call over JSON-RPC 2.0.
	ACPModeExecute = "execute"

	maxACPResponseBytes = 4 << 20 // 4 MiB safety cap for 8GB machines
)

var (
	// ErrACPTimeout indicates an ACP request timed out after dispatch; outcome is unknown and non-replayable.
	ErrACPTimeout = errors.New("runtime: acp request timed out; remote execution status is unknown and non-replayable")
	// ErrACPProtocol indicates a malformed or error JSON-RPC 2.0 response from the ACP endpoint.
	ErrACPProtocol = errors.New("runtime: acp json-rpc protocol error")
)

var _ ExecutorAdapter = (*ACPAdapter)(nil)

// ACPConfig configures a generic Agent Client Protocol (ACP) executor over JSON-RPC 2.0 HTTP.
type ACPConfig struct {
	ID                  string
	Version             string
	Endpoint            string
	Model               string
	APIKey              string
	ClaimedLocal        bool
	CloudProxyModel     bool // true when a loopback endpoint proxies requests to a remote/cloud model
	CostPerCallCents    int64
	EstimatedMemMiB     int
	Timeout             time.Duration
	ProtocolMode        string // ACPModeSession (default) or ACPModeExecute
	Isolation           IsolationCaps
	SupportedOperations []string
}

// ACPAdapter implements ExecutorAdapter for generic ACP-compatible HTTP JSON-RPC 2.0 executors.
type ACPAdapter struct {
	cfg    ACPConfig
	client *http.Client
	reqSeq atomic.Uint64
}

// NewACPAdapter constructs an ACPAdapter with strict redirect refusal and bounded timeout.
func NewACPAdapter(cfg ACPConfig) *ACPAdapter {
	if cfg.ID == "" {
		cfg.ID = "acp-adapter"
	}
	if cfg.Version == "" {
		cfg.Version = "1.0.0"
	}
	if cfg.ProtocolMode == "" {
		cfg.ProtocolMode = ACPModeSession
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	client := &http.Client{
		Timeout: cfg.Timeout,
		// Never follow redirects from a verified loopback endpoint to an unverified remote host.
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &ACPAdapter{
		cfg:    cfg,
		client: client,
	}
}

func (a *ACPAdapter) ID() string      { return a.cfg.ID }
func (a *ACPAdapter) Version() string { return a.cfg.Version }

func (a *ACPAdapter) isLoopbackEndpoint() bool {
	u, err := url.Parse(strings.TrimSpace(a.cfg.Endpoint))
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func isCloudOrRemoteModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return false
	}
	if m == "cloud" ||
		strings.Contains(m, ":cloud") ||
		strings.Contains(m, "-cloud") ||
		strings.Contains(m, "/cloud") ||
		strings.HasPrefix(m, "cloud:") ||
		strings.HasPrefix(m, "cloud-") {
		return true
	}
	if strings.Contains(m, "remote") || strings.Contains(m, "proxy") {
		return true
	}
	return false
}

// LocalityVerified returns true ONLY when the caller claims locality, no proxy flag is set,
// the model name does not indicate cloud/remote/proxy routing, and the endpoint is strictly loopback.
func (a *ACPAdapter) LocalityVerified() bool {
	if !a.cfg.ClaimedLocal || a.cfg.CloudProxyModel {
		return false
	}
	if isCloudOrRemoteModel(a.cfg.Model) {
		return false
	}
	return a.isLoopbackEndpoint()
}

func (a *ACPAdapter) Locality() string {
	if a.LocalityVerified() {
		return "local"
	}
	return "authorized_cloud"
}

func (a *ACPAdapter) Deterministic() bool { return false }

func (a *ACPAdapter) EstimatedMemMiB() int {
	if a.cfg.EstimatedMemMiB > 0 {
		return a.cfg.EstimatedMemMiB
	}
	if a.LocalityVerified() {
		return 1024
	}
	return 64
}

func (a *ACPAdapter) EstimatedCostCents(_ core.CapabilityRequest) int64 {
	return a.cfg.CostPerCallCents
}

// IsolationCaps returns the explicitly declared isolation guarantees without overclaiming.
// Non-local or unverified endpoints can never claim ControlledNetwork isolation.
func (a *ACPAdapter) IsolationCaps() IsolationCaps {
	caps := a.cfg.Isolation
	if caps == (IsolationCaps{}) {
		caps = IsolationCaps{
			CleanSession:        true,
			ReadOnlyWorkspace:   false,
			ControlledNetwork:   false,
			ControlledTools:     false,
			IsolatedCredentials: false,
		}
	}
	if !a.LocalityVerified() {
		caps.ControlledNetwork = false
		caps.IsolatedCredentials = false
	}
	return caps
}

func (a *ACPAdapter) SupportsOperation(op string) bool {
	if len(a.cfg.SupportedOperations) > 0 {
		for _, allowed := range a.cfg.SupportedOperations {
			if allowed == op {
				return true
			}
		}
		return false
	}
	switch op {
	case "draft_explanation", "weekly_report", "general", "acp_execute":
		return true
	default:
		return false
	}
}

type acpRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type acpRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *acpRPCError) Error() string {
	return fmt.Sprintf("acp rpc error %d: %s", e.Code, e.Message)
}

type acpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpRPCError    `json:"error,omitempty"`
}

type acpSessionNewResult struct {
	SessionID string `json:"session_id"`
	CamelID   string `json:"sessionId"`
}

type acpExecResult struct {
	Status          string         `json:"status,omitempty"`
	ArtifactTitle   string         `json:"artifact_title,omitempty"`
	ArtifactContent string         `json:"artifact_content,omitempty"`
	Content         string         `json:"content,omitempty"`
	Text            string         `json:"text,omitempty"`
	ArtifactKind    string         `json:"artifact_kind,omitempty"`
	Sources         []string       `json:"sources,omitempty"`
	Observations    []string       `json:"observations,omitempty"`
	UnverifiedItems []string       `json:"unverified_items,omitempty"`
	CostCents       int64          `json:"cost_cents,omitempty"`
	Data            map[string]any `json:"data,omitempty"`
}

func (a *ACPAdapter) Execute(ctx context.Context, req core.CapabilityRequest, grant core.ContextGrant) (core.ExecutionReceipt, error) {
	isLocal := a.LocalityVerified()
	if req.LocalOnly && !isLocal {
		return core.ExecutionReceipt{}, ErrUnverifiedLocality
	}
	if !isLocal && !req.AllowUpload {
		return core.ExecutionReceipt{}, ErrUploadNotPermitted
	}
	if a.cfg.CostPerCallCents > 0 && (!req.AllowPaidCall || a.cfg.CostPerCallCents > req.BudgetCapCents) {
		return core.ExecutionReceipt{}, ErrPaidNotPermitted
	}

	// Refuse before dispatching any network traffic if the caller context is already done.
	if err := ctx.Err(); err != nil {
		return core.ExecutionReceipt{}, err
	}

	timeout := a.cfg.Timeout
	if req.TimeoutSeconds > 0 {
		reqTO := time.Duration(req.TimeoutSeconds) * time.Second
		if timeout <= 0 || reqTO < timeout {
			timeout = reqTO
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	var (
		rawResult  json.RawMessage
		err        error
		dispatched bool
	)

	switch a.cfg.ProtocolMode {
	case ACPModeExecute:
		params := map[string]any{
			"model":               a.cfg.Model,
			"task_id":             req.TaskID,
			"task_revision":       req.TaskRevision,
			"scope":               req.Scope,
			"request_id":          req.RequestID,
			"operation":           req.Operation,
			"operation_version":   req.OperationVersion,
			"inputs":              req.Inputs,
			"output_constraints":  req.OutputConstraints,
			"acceptance_criteria": req.AcceptanceCriteria,
		}
		rawResult, dispatched, err = a.callRPC(callCtx, "acp/execute", params)
	default:
		// Standard ACP session flow: session/new -> session/prompt.
		newParams := map[string]any{
			"model":         a.cfg.Model,
			"task_id":       req.TaskID,
			"task_revision": req.TaskRevision,
			"scope":         req.Scope,
			"request_id":    req.RequestID,
			"operation":     req.Operation,
		}
		var newRaw json.RawMessage
		newRaw, dispatched, err = a.callRPC(callCtx, "session/new", newParams)
		if err != nil {
			break
		}
		var sess acpSessionNewResult
		if decErr := json.Unmarshal(newRaw, &sess); decErr != nil {
			err = fmt.Errorf("%w: invalid session/new result: %v", ErrACPProtocol, decErr)
			break
		}
		sessionID := sess.SessionID
		if sessionID == "" {
			sessionID = sess.CamelID
		}
		if sessionID == "" {
			err = fmt.Errorf("%w: session/new returned empty session_id", ErrACPProtocol)
			break
		}
		promptParams := map[string]any{
			"session_id":          sessionID,
			"model":               a.cfg.Model,
			"operation":           req.Operation,
			"inputs":              req.Inputs,
			"output_constraints":  req.OutputConstraints,
			"acceptance_criteria": req.AcceptanceCriteria,
		}
		rawResult, dispatched, err = a.callRPC(callCtx, "session/prompt", promptParams)
	}

	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		if dispatched && isTimeoutOrCancelError(callCtx, ctx, err) {
			actionID := req.RequestID
			if actionID == "" {
				actionID = fmt.Sprintf("acp-%s-%d", req.TaskID, req.TaskRevision)
			}
			now := time.Now().UTC()
			reason := "ACP 请求已发出但超时或被取消，远端执行结果未知，禁止盲目重放"
			wrappedErr := err
			if isTimeoutError(callCtx, err) {
				wrappedErr = fmt.Errorf("%w: %v", ErrACPTimeout, err)
			}
			return core.ExecutionReceipt{
				Status:   "unknown",
				EngineID: a.cfg.ID,
				CommittedActions: []core.Action{{
					ID:           actionID,
					TaskID:       req.TaskID,
					RunID:        grant.RunID,
					TaskRevision: req.TaskRevision,
					Operation:    req.Operation,
					State:        core.ActionUnknown,
					Replayable:   false,
					CostCents:    0,
					CreatedAt:    start.UTC(),
					UpdatedAt:    now,
				}},
				UnverifiedItems: []string{reason},
				DurationMs:      elapsed,
				ErrorMessage:    wrappedErr.Error(),
			}, wrappedErr
		}
		return core.ExecutionReceipt{}, err
	}

	var parsed acpExecResult
	if err := json.Unmarshal(rawResult, &parsed); err != nil {
		return core.ExecutionReceipt{}, fmt.Errorf("%w: invalid execution result: %v", ErrACPProtocol, err)
	}

	status := parsed.Status
	switch status {
	case "completed", "partial", "waiting_user", "failed", "unknown":
	case "":
		status = "completed"
	default:
		status = "unknown"
	}

	content := parsed.ArtifactContent
	if content == "" {
		content = parsed.Content
	}
	if content == "" {
		content = parsed.Text
	}

	cost := a.cfg.CostPerCallCents
	if parsed.CostCents > cost {
		cost = parsed.CostCents
	}

	return core.ExecutionReceipt{
		Status:          status,
		EngineID:        a.cfg.ID,
		ArtifactTitle:   parsed.ArtifactTitle,
		ArtifactContent: content,
		ArtifactKind:    parsed.ArtifactKind,
		Sources:         parsed.Sources,
		Observations:    parsed.Observations,
		UnverifiedItems: parsed.UnverifiedItems,
		Data:            parsed.Data,
		CostCents:       cost,
		DurationMs:      elapsed,
	}, nil
}

func (a *ACPAdapter) callRPC(ctx context.Context, method string, params any) (json.RawMessage, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	endpoint := strings.TrimSpace(a.cfg.Endpoint)
	if endpoint == "" {
		return nil, false, fmt.Errorf("%w: empty endpoint", ErrACPProtocol)
	}
	rpcReq := acpRPCRequest{
		JSONRPC: "2.0",
		ID:      a.reqSeq.Add(1),
		Method:  method,
		Params:  params,
	}
	body, err := json.Marshal(rpcReq)
	if err != nil {
		return nil, false, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if a.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	}

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return nil, true, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, true, fmt.Errorf("runtime: acp endpoint returned HTTP %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxACPResponseBytes))
	if err != nil {
		return nil, true, err
	}

	var rpcResp acpRPCResponse
	if err := json.Unmarshal(raw, &rpcResp); err != nil {
		return nil, true, fmt.Errorf("%w: invalid json-rpc response: %v", ErrACPProtocol, err)
	}
	if rpcResp.JSONRPC != "2.0" {
		return nil, true, fmt.Errorf("%w: expected jsonrpc 2.0, got %q", ErrACPProtocol, rpcResp.JSONRPC)
	}
	if rpcResp.Error != nil {
		return nil, true, fmt.Errorf("%w: %w", ErrACPProtocol, rpcResp.Error)
	}
	return rpcResp.Result, true, nil
}

func isTimeoutError(callCtx context.Context, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func isTimeoutOrCancelError(callCtx, parentCtx context.Context, err error) bool {
	return isTimeoutError(callCtx, err) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(parentCtx.Err(), context.Canceled)
}
