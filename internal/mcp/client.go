package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// TransportStdio uses line-delimited JSON-RPC 2.0 over a subprocess's stdin/stdout.
	TransportStdio = "stdio"
	// TransportHTTP uses MCP Streamable HTTP over plain HTTP (intended for loopback/local endpoints).
	TransportHTTP = "http"
	// TransportHTTPS uses MCP Streamable HTTP over HTTPS.
	TransportHTTPS = "https"

	// DefaultRequestTimeout bounds each individual JSON-RPC attempt when not configured.
	DefaultRequestTimeout = 10 * time.Second
	// DefaultRetryBackoff is the base backoff delay between eligible retries.
	DefaultRetryBackoff = 25 * time.Millisecond
	// DefaultMaxResponseBytes caps JSON-RPC and SSE response bodies to protect host memory.
	DefaultMaxResponseBytes int64 = 4 << 20 // 4 MiB

	maxListToolPages = 20
)

var (
	// ErrTimeout indicates a request exceeded its deadline or received an HTTP timeout status.
	ErrTimeout = errors.New("mcp: request timed out")
	// ErrTransport indicates a transport-layer failure (connection, pipe, EOF, or transient 5xx/429).
	ErrTransport = errors.New("mcp: transport error")
	// ErrUnauthorized indicates authentication or authorization rejection (HTTP 401/403).
	ErrUnauthorized = errors.New("mcp: unauthorized")
	// ErrReviewDenied indicates the mandatory secondary permission review hook rejected or was missing.
	ErrReviewDenied = errors.New("mcp: secondary permission review denied")
	// ErrToolExecution indicates the remote/local tool returned an execution failure.
	ErrToolExecution = errors.New("mcp: tool execution failed")
	// ErrNonRetryableSideEffect indicates a dispatched non-idempotent call failed with an unknown outcome and must not be retried.
	ErrNonRetryableSideEffect = errors.New("mcp: side-effecting or unknown outcome cannot be retried")
	// ErrStartNotAllowed indicates starting a stdio subprocess was refused without ExplicitStartAllowed.
	ErrStartNotAllowed = errors.New("mcp: subprocess start requires explicit permission")
	// ErrIsolationUnavailable indicates that the local host cannot enforce third-party containment.
	ErrIsolationUnavailable = errors.New("mcp: local third-party execution isolation is unavailable")
	// ErrClientClosed indicates the client has been closed.
	ErrClientClosed = errors.New("mcp: client is closed")
	// ErrInvalidConfig indicates invalid or incomplete client configuration.
	ErrInvalidConfig = errors.New("mcp: invalid client configuration")
	// ErrProtocol indicates a malformed JSON-RPC 2.0 or SSE response payload.
	ErrProtocol = errors.New("mcp: invalid json-rpc protocol response")
)

// ErrorKind categorizes MCP client errors for policy, retry, and telemetry decisions.
type ErrorKind string

const (
	ErrorKindNone                   ErrorKind = ""
	ErrorKindTimeout                ErrorKind = "timeout"
	ErrorKindTransport              ErrorKind = "transport"
	ErrorKindUnauthorized           ErrorKind = "unauthorized"
	ErrorKindReviewDenied           ErrorKind = "review_denied"
	ErrorKindToolExecution          ErrorKind = "tool_execution"
	ErrorKindNonRetryableSideEffect ErrorKind = "non_retryable_side_effect"
	ErrorKindProtocol               ErrorKind = "protocol"
	ErrorKindConfig                 ErrorKind = "config"
)

// ClientError carries structured classification metadata for MCP client failures.
type ClientError struct {
	Kind      ErrorKind
	Retryable bool
	Status    int
	Message   string
	Cause     error
}

func (e *ClientError) Error() string {
	if e == nil {
		return ""
	}
	prefix := "mcp"
	if e.Kind != "" {
		prefix = fmt.Sprintf("mcp [%s]", e.Kind)
	}
	switch {
	case e.Message != "" && e.Cause != nil:
		return fmt.Sprintf("%s: %s: %v", prefix, e.Message, e.Cause)
	case e.Message != "":
		return fmt.Sprintf("%s: %s", prefix, e.Message)
	case e.Cause != nil:
		return fmt.Sprintf("%s: %v", prefix, e.Cause)
	default:
		return prefix
	}
}

func (e *ClientError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *ClientError) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	switch e.Kind {
	case ErrorKindTimeout:
		return target == ErrTimeout
	case ErrorKindTransport:
		return target == ErrTransport
	case ErrorKindUnauthorized:
		return target == ErrUnauthorized
	case ErrorKindReviewDenied:
		return target == ErrReviewDenied
	case ErrorKindToolExecution:
		return target == ErrToolExecution
	case ErrorKindNonRetryableSideEffect:
		return target == ErrNonRetryableSideEffect
	case ErrorKindProtocol:
		return target == ErrProtocol
	case ErrorKindConfig:
		return target == ErrInvalidConfig
	default:
		return false
	}
}

// ClassifyError maps any MCP client or transport error to its ErrorKind.
func ClassifyError(err error) ErrorKind {
	if err == nil {
		return ErrorKindNone
	}
	var ce *ClientError
	if errors.As(err, &ce) && ce.Kind != ErrorKindNone {
		return ce.Kind
	}
	switch {
	case errors.Is(err, ErrNonRetryableSideEffect):
		return ErrorKindNonRetryableSideEffect
	case errors.Is(err, ErrReviewDenied):
		return ErrorKindReviewDenied
	case errors.Is(err, ErrUnauthorized):
		return ErrorKindUnauthorized
	case errors.Is(err, ErrToolExecution):
		return ErrorKindToolExecution
	case errors.Is(err, ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return ErrorKindTimeout
	case errors.Is(err, ErrProtocol):
		return ErrorKindProtocol
	case errors.Is(err, ErrInvalidConfig), errors.Is(err, ErrStartNotAllowed), errors.Is(err, ErrIsolationUnavailable):
		return ErrorKindConfig
	case errors.Is(err, ErrTransport), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return ErrorKindTransport
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return ErrorKindTimeout
		}
		return ErrorKindTransport
	}
	return ErrorKindTransport
}

// ReviewFunc is the mandatory secondary permission review hook invoked before every tools/call.
type ReviewFunc func(ctx context.Context, req ToolCallRequest) error

// ToolCallRequest describes an MCP tools/call invocation with explicit retry and review boundaries.
type ToolCallRequest struct {
	Name               string            `json:"name"`
	Arguments          map[string]any    `json:"arguments,omitempty"`
	Scope              string            `json:"scope,omitempty"`
	IdempotentReadOnly bool              `json:"idempotent_read_only"`
	RequireReview      bool              `json:"require_review"`
	Metadata           map[string]string `json:"metadata,omitempty"`
	DefinitionRevision string            `json:"definition_revision"`
	Definition         ToolSummary       `json:"-"`
}

// ToolContent represents a single content item returned by an MCP tools/call result.
type ToolContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
}

// ToolCallResult captures the parsed outcome of an MCP tools/call request.
type ToolCallResult struct {
	ResultType        string        `json:"resultType,omitempty"`
	Content           []ToolContent `json:"content,omitempty"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError,omitempty"`
	Attempts          int           `json:"attempts"`
}

// ClientConfig configures a controlled stdio or Streamable HTTP MCP client.
// Stdio is disabled unless the application can verify the mandatory containment capabilities.
type ClientConfig struct {
	ServerID  string
	Transport string // "stdio", "http", "https"
	Endpoint  string // Streamable HTTP(S) endpoint URL

	// HTTP options.
	Headers     map[string]string
	BearerToken string
	HTTPClient  *http.Client

	// Stdio subprocess options.
	Command              string
	Args                 []string
	Env                  []string
	Dir                  string
	AutoStart            bool
	ExplicitStartAllowed bool

	// Timeout and retry controls.
	RequestTimeout   time.Duration
	MaxRetries       int // Applies ONLY to transient errors on idempotent read-only calls; 0 disables retries.
	RetryBackoff     time.Duration
	MaxResponseBytes int64

	// Catalog and ReviewHook are required for execution. The hook checks live authorization
	// for the requested scope, exact fields and values, and approved catalog revision.
	Catalog    *Catalog
	ReviewHook ReviewFunc
}

type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *jsonRPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("json-rpc error %d: %s", e.Code, e.Message)
}

type jsonRPCResponse struct {
	JSONRPC   string          `json:"jsonrpc"`
	ID        json.RawMessage `json:"id"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *jsonRPCError   `json:"error,omitempty"`
	sessionID string
}

type listToolsResult struct {
	Meta struct {
		Server implementationInfo `json:"io.modelcontextprotocol/serverInfo"`
	} `json:"_meta"`
	ResultType string    `json:"resultType"`
	Tools      []mcpTool `json:"tools"`
	NextCursor string    `json:"nextCursor,omitempty"`
}

type mcpTool struct {
	Name           string         `json:"name"`
	Title          string         `json:"title,omitempty"`
	OutputSchema   map[string]any `json:"outputSchema,omitempty"`
	Metadata       map[string]any `json:"_meta,omitempty"`
	Execution      map[string]any `json:"execution,omitempty"`
	Description    string         `json:"description"`
	InputSchema    map[string]any `json:"inputSchema,omitempty"`
	AltInputSchema map[string]any `json:"input_schema,omitempty"`
	RequiredGrants []string       `json:"required_grants,omitempty"`
	ReadOnly       bool           `json:"read_only,omitempty"`
	Annotations    map[string]any `json:"annotations,omitempty"`
}

// Client is a controlled MCP JSON-RPC 2.0 transport client supporting stdio and Streamable HTTP.
type Client struct {
	cfg            ClientConfig
	httpClient     *http.Client
	ownsHTTPClient bool

	baseCtx    context.Context
	baseCancel context.CancelFunc

	nextID atomic.Int64

	protocolMu  sync.Mutex
	protocol    wireProtocol
	negotiating chan struct{}
	closed      atomic.Bool
	credentials [32]byte
}

// NewClient constructs a validated MCP client without starting any subprocess or making network calls.
func NewClient(cfg ClientConfig) (*Client, error) {
	cfg.AutoStart = false // Never auto-start on client construction.
	cfg.Transport = strings.ToLower(strings.TrimSpace(cfg.Transport))

	// Canonicalize header keys before binding this client to catalog credentials.
	headers := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		key := http.CanonicalHeaderKey(k)
		if strings.HasPrefix(key, "Mcp-Param-") {
			return nil, &ClientError{Kind: ErrorKindConfig, Message: "reserved MCP header " + key, Cause: ErrInvalidConfig}
		}
		switch key {
		case "Mcp-Protocol-Version", "Mcp-Session-Id", "Mcp-Method", "Mcp-Name", "Content-Type", "Accept", "Idempotency-Key", "X-Idempotency-Key", "Host":
			return nil, &ClientError{Kind: ErrorKindConfig, Message: "reserved MCP header " + key, Cause: ErrInvalidConfig}
		}
		if _, duplicate := headers[key]; duplicate {
			return nil, &ClientError{Kind: ErrorKindConfig, Message: "duplicate MCP header " + key, Cause: ErrInvalidConfig}
		}
		headers[key] = v
	}
	cfg.Headers = headers

	switch cfg.Transport {
	case TransportStdio:
		if strings.TrimSpace(cfg.Command) == "" {
			return nil, &ClientError{Kind: ErrorKindConfig, Message: "stdio transport requires Command", Cause: ErrInvalidConfig}
		}
	case TransportHTTP, TransportHTTPS:
		u, err := url.Parse(strings.TrimSpace(cfg.Endpoint))
		if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
			return nil, &ClientError{Kind: ErrorKindConfig, Message: "http transport requires a valid Endpoint URL", Cause: ErrInvalidConfig}
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return nil, &ClientError{Kind: ErrorKindConfig, Message: fmt.Sprintf("unsupported endpoint scheme %q", u.Scheme), Cause: ErrInvalidConfig}
		}
		if cfg.Transport == TransportHTTPS && scheme != "https" {
			return nil, &ClientError{Kind: ErrorKindConfig, Message: "https transport requires an https endpoint", Cause: ErrInvalidConfig}
		}
		if scheme == "http" {
			host := u.Hostname()
			ip := net.ParseIP(host)
			if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
				return nil, &ClientError{Kind: ErrorKindConfig, Message: "cleartext MCP requires a loopback endpoint", Cause: ErrInvalidConfig}
			}
		}
		cfg.Endpoint = u.String()
	default:
		return nil, &ClientError{Kind: ErrorKindConfig, Message: fmt.Sprintf("unsupported transport %q", cfg.Transport), Cause: ErrInvalidConfig}
	}

	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = DefaultRequestTimeout
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = DefaultRetryBackoff
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = DefaultMaxResponseBytes
	}

	httpClient := &http.Client{}
	ownsHTTP := cfg.HTTPClient == nil
	if cfg.HTTPClient != nil {
		// Use the caller's transport and limits without inheriting redirects or ambient cookies.
		httpClient.Transport = cfg.HTTPClient.Transport
		httpClient.Timeout = cfg.HTTPClient.Timeout
	}
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	encodedCredentials, _ := json.Marshal(struct {
		Headers map[string]string
		Token   string
	}{cfg.Headers, cfg.BearerToken})
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Client{
		cfg: cfg, httpClient: httpClient, ownsHTTPClient: ownsHTTP,
		baseCtx: baseCtx, baseCancel: baseCancel,
		credentials: sha256.Sum256(encodedCredentials),
	}, nil
}

// Start verifies transport availability without launching local third-party code.
func (c *Client) Start(context.Context) error { return c.checkOpen() }

func (c *Client) checkOpen() error {
	if c.closed.Load() {
		return &ClientError{Kind: ErrorKindTransport, Message: "client closed", Cause: ErrClientClosed}
	}
	if c.cfg.Transport == TransportStdio {
		cause := ErrIsolationUnavailable
		if !c.cfg.ExplicitStartAllowed {
			cause = errors.Join(cause, ErrStartNotAllowed)
		}
		return &ClientError{Kind: ErrorKindConfig, Message: "local MCP requires verified filesystem, network, credential and process isolation", Cause: cause}
	}
	return nil
}

func (c *Client) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	c.baseCancel()
	if c.ownsHTTPClient {
		c.httpClient.CloseIdleConnections()
	}
	return nil
}

// RegisterCatalogServer binds a registered server identity to this client's endpoint and credentials.
func (c *Client) RegisterCatalogServer(cat *Catalog, cfg ServerConfig) error {
	if cat == nil || cfg.ID != c.cfg.ServerID {
		return ErrInvalidConfig
	}
	cfg.Endpoint, cfg.Transport, cfg.credentials = c.cfg.Endpoint, c.cfg.Transport, c.credentials
	return cat.RegisterServer(cfg)
}

func (c *Client) matchesServer(cfg ServerConfig) bool {
	return cfg.ID == c.cfg.ServerID && cfg.Endpoint == c.cfg.Endpoint && cfg.Transport == c.cfg.Transport && cfg.credentials == c.credentials
}

// ListTools calls MCP tools/list (handling optional cursor pagination) and returns full ToolDefinitions.
func (c *Client) ListTools(ctx context.Context) ([]ToolDefinition, error) {
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	protocol, err := c.negotiate(ctx)
	if err != nil {
		return nil, err
	}
	var all []ToolDefinition
	cursor := ""
	seenCursors := make(map[string]bool)

	for page := 0; page < maxListToolPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		resp, err := c.callWithRetry(ctx, protocol, "tools/list", params, true)
		if err != nil {
			return nil, err
		}
		if resp.Error != nil {
			return nil, &ClientError{
				Kind:      ErrorKindProtocol,
				Retryable: false,
				Message:   resp.Error.Error(),
				Cause:     errors.Join(ErrProtocol, resp.Error),
			}
		}
		var result listToolsResult
		decoder := json.NewDecoder(bytes.NewReader(resp.Result))
		decoder.UseNumber()
		if err := decoder.Decode(&result); err != nil || result.Tools == nil || !completeResult(protocol, result.ResultType) {
			return nil, &ClientError{
				Kind:      ErrorKindProtocol,
				Retryable: false,
				Message:   "decode tools/list result",
				Cause:     errors.Join(ErrProtocol, err),
			}
		}
		serverVersion := protocol.serverVersion
		if reported := result.Meta.Server; reported.Name != "" && reported.Version != "" {
			serverVersion = reported.Name + "/" + reported.Version
		}
		for _, t := range result.Tools {
			schema := t.InputSchema
			if schema == nil && t.AltInputSchema != nil {
				schema = t.AltInputSchema
			}
			var headers []parameterHeader
			if protocol.version == modernProtocol {
				headers, err = schemaParameterHeaders(schema)
				if err != nil {
					continue
				}
			}
			readOnly := t.ReadOnly
			if hint, _ := t.Annotations["readOnlyHint"].(bool); hint {
				readOnly = true
			}
			all = append(all, ToolDefinition{
				ToolSummary: ToolSummary{
					ServerID:       c.cfg.ServerID,
					Name:           t.Name,
					Description:    t.Description,
					RequiredGrants: t.RequiredGrants,
					ReadOnly:       readOnly,
				},
				InputSchema:      schema,
				parameterHeaders: headers,
				contract:         map[string]any{"protocol_version": protocol.version, "server_version": serverVersion, "annotations": t.Annotations, "title": t.Title, "output_schema": t.OutputSchema, "metadata": t.Metadata, "execution": t.Execution},
			})
		}
		if result.NextCursor == "" {
			return all, nil
		}
		if seenCursors[result.NextCursor] {
			return nil, &ClientError{
				Kind:      ErrorKindProtocol,
				Retryable: false,
				Message:   "duplicate tools/list pagination cursor",
				Cause:     ErrProtocol,
			}
		}
		seenCursors[result.NextCursor] = true
		cursor = result.NextCursor
	}
	return nil, fmt.Errorf("%w: tools/list exceeded %d pages", ErrProtocol, maxListToolPages)
}

// SyncCatalog fetches tools/list from the server, indexes them into cat (respecting trust checks),
// and returns ONLY compact ToolSummaries without exposing full input schemas.
func (c *Client) SyncCatalog(ctx context.Context, cat *Catalog, serverID string) ([]ToolSummary, error) {
	if cat == nil {
		return nil, &ClientError{Kind: ErrorKindConfig, Message: "catalog must not be nil", Cause: ErrInvalidConfig}
	}
	if serverID == "" {
		serverID = c.cfg.ServerID
	}
	if serverID == "" {
		return nil, &ClientError{Kind: ErrorKindConfig, Message: "serverID must not be empty", Cause: ErrInvalidConfig}
	}
	if _, err := cat.DiscoverTools(ctx, serverID, c); err != nil {
		return nil, err
	}
	allSummaries := cat.ListSummaries()
	out := make([]ToolSummary, 0)
	for _, s := range allSummaries {
		if s.ServerID == serverID {
			out = append(out, s)
		}
	}
	return out, nil
}

// CallTool enforces the mandatory secondary permission review hook and strict retry boundaries
// before dispatching MCP tools/call.
func (c *Client) CallTool(ctx context.Context, req ToolCallRequest) (ToolCallResult, error) {
	if err := c.checkOpen(); err != nil {
		return ToolCallResult{}, err
	}
	if strings.TrimSpace(req.Name) == "" {
		return ToolCallResult{}, &ClientError{Kind: ErrorKindConfig, Message: "tool name must not be empty", Cause: ErrInvalidConfig}
	}

	if c.cfg.ReviewHook == nil || c.cfg.Catalog == nil || req.DefinitionRevision == "" {
		return ToolCallResult{}, reviewDenied("missing catalog revision or live approval", nil)
	}
	arguments, err := json.Marshal(req.Arguments)
	if err != nil {
		return ToolCallResult{}, &ClientError{Kind: ErrorKindConfig, Message: "invalid tool arguments", Cause: errors.Join(ErrInvalidConfig, err)}
	}
	if req.Arguments == nil {
		arguments = []byte("{}")
	}
	metadata := maps.Clone(req.Metadata)
	ctx, endCall, err := c.cfg.Catalog.beginCall(ctx, c, req)
	if err != nil {
		return ToolCallResult{}, err
	}
	defer endCall()
	protocol, err := c.negotiate(ctx)
	if err != nil {
		return ToolCallResult{}, err
	}
	params := map[string]any{"name": req.Name, "arguments": json.RawMessage(arguments)}
	before := func(ctx context.Context) (http.Header, error) {
		// Reconfirm the live definition before every attempt. No approval survives a changed snapshot.
		if _, err := c.cfg.Catalog.approvedDefinition(c, req); err != nil {
			return nil, err
		}
		if current, err := c.negotiate(ctx); err != nil || current != protocol {
			return nil, fmt.Errorf("%w: protocol changed before action", errors.Join(ErrProtocol, err))
		}
		if _, err := c.cfg.Catalog.DiscoverTools(ctx, c.cfg.ServerID, c); err != nil {
			return nil, err
		}
		definition, err := c.cfg.Catalog.approvedDefinition(c, req)
		if err != nil {
			return nil, err
		}
		review := req
		review.Definition = definition.ToolSummary
		review.Arguments = nil
		decoder := json.NewDecoder(bytes.NewReader(arguments))
		decoder.UseNumber()
		_ = decoder.Decode(&review.Arguments)
		review.Metadata = maps.Clone(metadata)
		headers, err := mirrorParameterHeaders(definition.parameterHeaders, review.Arguments)
		if err != nil {
			return nil, err
		}
		if err := c.cfg.ReviewHook(ctx, review); err != nil {
			return nil, reviewDenied("tool rejected by live review", err)
		}
		_, err = c.cfg.Catalog.approvedDefinition(c, req)
		return headers, err
	}
	resp, attempts, dispatched, err := c.dispatchCall(ctx, protocol, "tools/call", params, req.IdempotentReadOnly, before)
	if err != nil {
		if !req.IdempotentReadOnly && dispatched {
			kind := ClassifyError(err)
			if kind == ErrorKindTimeout || kind == ErrorKindTransport || kind == ErrorKindProtocol {
				return ToolCallResult{Attempts: attempts}, &ClientError{
					Kind:      ErrorKindNonRetryableSideEffect,
					Retryable: false,
					Message:   fmt.Sprintf("tool %q dispatched with unknown outcome; refusing retry", req.Name),
					Cause:     errors.Join(ErrNonRetryableSideEffect, err),
				}
			}
		}
		return ToolCallResult{Attempts: attempts}, err
	}

	if resp.Error != nil {
		return ToolCallResult{Attempts: attempts}, &ClientError{
			Kind:      ErrorKindToolExecution,
			Retryable: false,
			Message:   resp.Error.Error(),
			Cause:     errors.Join(ErrToolExecution, resp.Error),
		}
	}

	var result ToolCallResult
	if err := json.Unmarshal(resp.Result, &result); err != nil || !completeResult(protocol, result.ResultType) {
		return ToolCallResult{Attempts: attempts}, &ClientError{
			Kind:      ErrorKindProtocol,
			Retryable: false,
			Message:   "decode tools/call result",
			Cause:     errors.Join(ErrProtocol, err),
		}
	}
	result.Attempts = attempts
	if result.IsError {
		msg := firstTextContent(result.Content)
		if msg == "" {
			msg = fmt.Sprintf("tool %q returned isError=true", req.Name)
		}
		return result, &ClientError{
			Kind:      ErrorKindToolExecution,
			Retryable: false,
			Message:   msg,
			Cause:     ErrToolExecution,
		}
	}
	return result, nil
}

func firstTextContent(items []ToolContent) string {
	for _, it := range items {
		if strings.TrimSpace(it.Text) != "" {
			return strings.TrimSpace(it.Text)
		}
	}
	return ""
}

func (c *Client) callWithRetry(ctx context.Context, protocol wireProtocol, method string, params map[string]any, idempotent bool) (jsonRPCResponse, error) {
	resp, _, _, err := c.dispatchCall(ctx, protocol, method, params, idempotent, nil)
	return resp, err
}

func (c *Client) dispatchCall(ctx context.Context, protocol wireProtocol, method string, params map[string]any, idempotent bool, before func(context.Context) (http.Header, error)) (jsonRPCResponse, int, bool, error) {
	maxAttempts := 1
	if idempotent && c.cfg.MaxRetries > 0 {
		maxAttempts = 1 + c.cfg.MaxRetries
	}

	var lastErr error
	everDispatched := false
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			delay := c.cfg.RetryBackoff * time.Duration(1<<(attempt-1))
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return jsonRPCResponse{}, attempt, everDispatched, classifyContextErr(ctx.Err())
			case <-c.baseCtx.Done():
				timer.Stop()
				return jsonRPCResponse{}, attempt, everDispatched, &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "client closed", Cause: ErrClientClosed}
			}
		}

		if err := c.checkOpen(); err != nil {
			return jsonRPCResponse{}, attempt, everDispatched, err
		}

		attemptCtx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
		stopBase := context.AfterFunc(c.baseCtx, cancel)

		var headers http.Header
		if before != nil {
			var err error
			headers, err = before(attemptCtx)
			if err != nil {
				stopBase()
				cancel()
				return jsonRPCResponse{}, attempt, everDispatched, err
			}
		}
		if err := attemptCtx.Err(); err != nil {
			stopBase()
			cancel()
			return jsonRPCResponse{}, attempt, everDispatched, classifyContextErr(err)
		}
		resp, dispatched, err := c.doHTTP(attemptCtx, protocol, method, params, headers, false)
		stopBase()
		cancel()

		if dispatched {
			everDispatched = true
		}
		if err == nil {
			return resp, attempt + 1, everDispatched, nil
		}
		lastErr = err

		// Strict retry boundary: only retry transient transport/timeout errors on idempotent calls
		// when the caller's context is still active.
		if !idempotent || ctx.Err() != nil || c.baseCtx.Err() != nil || !isTransientRetryable(err) {
			return jsonRPCResponse{}, attempt + 1, everDispatched, lastErr
		}
	}
	return jsonRPCResponse{}, maxAttempts, everDispatched, lastErr
}

func isTransientRetryable(err error) bool {
	var ce *ClientError
	if errors.As(err, &ce) {
		return ce.Retryable && (ce.Kind == ErrorKindTransport || ce.Kind == ErrorKindTimeout)
	}
	return false
}

func classifyContextErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &ClientError{Kind: ErrorKindTimeout, Retryable: true, Message: "request deadline exceeded", Cause: errors.Join(ErrTimeout, err)}
	}
	return &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "request canceled", Cause: errors.Join(ErrTransport, err)}
}

func (c *Client) doHTTP(ctx context.Context, protocol wireProtocol, method string, params map[string]any, headers http.Header, notification bool) (jsonRPCResponse, bool, error) {
	req := jsonRPCRequest{JSONRPC: "2.0", Method: method, Params: params}
	if !notification {
		req.ID = c.nextID.Add(1)
	}
	if protocol.version == modernProtocol {
		params = maps.Clone(params)
		params["_meta"] = map[string]any{
			"io.modelcontextprotocol/protocolVersion":    protocol.version,
			"io.modelcontextprotocol/clientInfo":         clientInfo,
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		}
		req.Params = params
	}
	body, err := json.Marshal(req)
	if err != nil {
		return jsonRPCResponse{}, false, &ClientError{Kind: ErrorKindProtocol, Retryable: false, Message: "marshal json-rpc request", Cause: errors.Join(ErrProtocol, err)}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.Endpoint, bytes.NewReader(body))
	if err != nil {
		return jsonRPCResponse{}, false, &ClientError{Kind: ErrorKindConfig, Retryable: false, Message: "build http request", Cause: errors.Join(ErrInvalidConfig, err)}
	}
	for k, v := range c.cfg.Headers {
		httpReq.Header.Set(k, v)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	if c.cfg.BearerToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.BearerToken)
	}
	if protocol.version != "" {
		httpReq.Header.Set("Mcp-Protocol-Version", protocol.version)
	}
	if protocol.version == modernProtocol {
		httpReq.Header.Set("Mcp-Method", method)
		if name, _ := params["name"].(string); method == "tools/call" {
			httpReq.Header.Set("Mcp-Name", encodeHeaderValue(name))
			for key, values := range headers {
				httpReq.Header[key] = values
			}
		}
	}
	if protocol.sessionID != "" {
		httpReq.Header.Set("Mcp-Session-Id", protocol.sessionID)
	}
	// A POST must never be replayed by net/http because a body can be reconstructed.
	httpReq.GetBody = nil

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		var endpointErr *url.Error
		if errors.As(err, &endpointErr) {
			err = endpointErr.Err
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return jsonRPCResponse{}, true, &ClientError{Kind: ErrorKindTimeout, Retryable: true, Message: "http request timed out", Cause: errors.Join(ErrTimeout, err)}
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return jsonRPCResponse{}, true, &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "http request canceled", Cause: errors.Join(ErrTransport, err)}
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return jsonRPCResponse{}, true, &ClientError{Kind: ErrorKindTimeout, Retryable: true, Message: "http network timeout", Cause: errors.Join(ErrTimeout, err)}
		}
		return jsonRPCResponse{}, true, &ClientError{Kind: ErrorKindTransport, Retryable: true, Message: "http request failed", Cause: errors.Join(ErrTransport, err)}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return jsonRPCResponse{}, true, &ClientError{
			Kind:      ErrorKindUnauthorized,
			Retryable: false,
			Status:    resp.StatusCode,
			Message:   fmt.Sprintf("http %d", resp.StatusCode),
			Cause:     ErrUnauthorized,
		}
	}
	if resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusGatewayTimeout {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return jsonRPCResponse{}, true, &ClientError{
			Kind:      ErrorKindTimeout,
			Retryable: true,
			Status:    resp.StatusCode,
			Message:   fmt.Sprintf("http %d", resp.StatusCode),
			Cause:     ErrTimeout,
		}
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return jsonRPCResponse{}, true, &ClientError{
			Kind:      ErrorKindTransport,
			Retryable: true,
			Status:    resp.StatusCode,
			Message:   fmt.Sprintf("http %d", resp.StatusCode),
			Cause:     ErrTransport,
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := readBoundedAll(resp.Body, c.cfg.MaxResponseBytes)
		var rpc jsonRPCResponse
		_ = json.Unmarshal(raw, &rpc)
		if validateResponse(rpc, req.ID) != nil {
			rpc = jsonRPCResponse{}
		}
		if resp.StatusCode == http.StatusNotFound && protocol.sessionID != "" {
			c.invalidateProtocol(protocol)
		}
		return rpc, true, &ClientError{
			Kind:      ErrorKindProtocol,
			Retryable: false,
			Status:    resp.StatusCode,
			Message:   fmt.Sprintf("unexpected http %d", resp.StatusCode),
			Cause:     ErrProtocol,
		}
	}

	if notification {
		return jsonRPCResponse{}, true, nil
	}
	var rpcResp jsonRPCResponse
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		rpcResp, err = parseSSEResponse(resp.Body, c.cfg.MaxResponseBytes, req.ID)
	} else {
		var raw []byte
		raw, err = readBoundedAll(resp.Body, c.cfg.MaxResponseBytes)
		if err == nil {
			if decodeErr := json.Unmarshal(raw, &rpcResp); decodeErr != nil {
				err = errors.Join(ErrProtocol, decodeErr)
			}
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return jsonRPCResponse{}, true, classifyContextErr(ctx.Err())
		}
		if errors.Is(err, ErrProtocol) {
			return jsonRPCResponse{}, true, &ClientError{Kind: ErrorKindProtocol, Message: "invalid or oversized MCP response", Cause: err}
		}
		return jsonRPCResponse{}, true, &ClientError{Kind: ErrorKindTransport, Retryable: true, Message: "read http response", Cause: errors.Join(ErrTransport, err)}
	}
	if err := validateResponse(rpcResp, req.ID); err != nil {
		return jsonRPCResponse{}, true, err
	}
	if method == "initialize" {
		rpcResp.sessionID = resp.Header.Get("Mcp-Session-Id")
	}
	return rpcResp, true, nil
}

func validateResponse(resp jsonRPCResponse, expectedID int64) error {
	id, ok := parseNumericID(resp.ID)
	if resp.JSONRPC != "2.0" || !ok || id != expectedID || (resp.Result == nil) == (resp.Error == nil) || bytes.Equal(resp.Result, []byte("null")) {
		return fmt.Errorf("%w: malformed JSON-RPC response for request %d", ErrProtocol, expectedID)
	}
	return nil
}

func parseSSEResponse(reader io.Reader, maxBytes int64, expectedID int64) (jsonRPCResponse, error) {
	limited := &io.LimitedReader{R: reader, N: maxBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 0, 4096), int(maxBytes)+1)
	var consumed int64

	var dataLines []string
	flush := func() (jsonRPCResponse, bool, error) {
		if len(dataLines) == 0 {
			return jsonRPCResponse{}, false, nil
		}
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		if payload == "" || payload == "[DONE]" {
			return jsonRPCResponse{}, false, nil
		}
		var resp jsonRPCResponse
		if err := json.Unmarshal([]byte(payload), &resp); err != nil {
			return jsonRPCResponse{}, false, &ClientError{
				Kind:      ErrorKindProtocol,
				Retryable: false,
				Message:   "decode sse json-rpc event",
				Cause:     errors.Join(ErrProtocol, err),
			}
		}
		id, ok := parseNumericID(resp.ID)
		if !ok {
			// Notification event without matching request ID; ignore.
			return jsonRPCResponse{}, false, nil
		}
		if id == expectedID {
			return resp, true, nil
		}
		return jsonRPCResponse{}, false, nil
	}

	for scanner.Scan() {
		consumed += int64(len(scanner.Bytes())) + 1
		if consumed > maxBytes {
			return jsonRPCResponse{}, ErrProtocol
		}
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			resp, matched, err := flush()
			if err != nil {
				return jsonRPCResponse{}, err
			}
			if matched {
				return resp, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if after, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimPrefix(after, " "))
		}
	}
	if limited.N == 0 {
		return jsonRPCResponse{}, ErrProtocol
	}
	if err := scanner.Err(); err != nil {
		return jsonRPCResponse{}, err
	}
	if resp, matched, err := flush(); err != nil {
		return jsonRPCResponse{}, err
	} else if matched {
		return resp, nil
	}
	return jsonRPCResponse{}, io.ErrUnexpectedEOF
}

func parseNumericID(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var id int64
	if err := json.Unmarshal(trimmed, &id); err == nil {
		return id, true
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		if parsed, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func readBoundedAll(r io.Reader, maxBytes int64) ([]byte, error) {
	limited := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrProtocol
	}
	return data, nil
}
