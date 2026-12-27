package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"sort"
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
	maxStderrBytes   = 4096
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
	ErrStartNotAllowed = errors.New("mcp: subprocess start refused without explicit permission")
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
	case errors.Is(err, ErrInvalidConfig), errors.Is(err, ErrStartNotAllowed):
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
}

func (r ToolCallRequest) clone() ToolCallRequest {
	out := r
	if r.Arguments != nil {
		out.Arguments = maps.Clone(r.Arguments)
	}
	if r.Metadata != nil {
		out.Metadata = maps.Clone(r.Metadata)
	}
	return out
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
	Content           []ToolContent  `json:"content,omitempty"`
	StructuredContent map[string]any `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError,omitempty"`
	Attempts          int            `json:"attempts"`
}

// ClientConfig configures a controlled stdio or Streamable HTTP MCP client.
// AutoStart is always coerced to false; stdio subprocesses require ExplicitStartAllowed: true.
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

	// ReviewHook is invoked before every tools/call. If nil and req.RequireReview or !req.IdempotentReadOnly,
	// the client fails closed with ErrReviewDenied.
	ReviewHook ReviewFunc
}

type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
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
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type listToolsResult struct {
	Tools      []mcpTool `json:"tools"`
	NextCursor string    `json:"nextCursor,omitempty"`
}

type mcpTool struct {
	Name           string         `json:"name"`
	Description    string         `json:"description"`
	InputSchema    map[string]any `json:"inputSchema,omitempty"`
	AltInputSchema map[string]any `json:"input_schema,omitempty"`
	RequiredGrants []string       `json:"required_grants,omitempty"`
	ReadOnly       bool           `json:"read_only,omitempty"`
	Annotations    *struct {
		ReadOnlyHint bool `json:"readOnlyHint"`
	} `json:"annotations,omitempty"`
}

type boundedBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if len(p) >= b.max {
		b.buf = append(b.buf[:0], p[len(p)-b.max:]...)
		return n, nil
	}
	if len(b.buf)+len(p) > b.max {
		drop := len(b.buf) + len(p) - b.max
		b.buf = append(b.buf[drop:], p...)
		return n, nil
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

type rpcOutcome struct {
	resp jsonRPCResponse
	err  error
}

// Client is a controlled MCP JSON-RPC 2.0 transport client supporting stdio and Streamable HTTP.
type Client struct {
	cfg            ClientConfig
	httpClient     *http.Client
	ownsHTTPClient bool

	baseCtx    context.Context
	baseCancel context.CancelFunc

	nextID atomic.Int64

	sessionMu sync.RWMutex
	sessionID string

	stateMu sync.Mutex
	closed  bool

	// Stdio subprocess state guarded by stateMu / writeMu / pendingMu.
	procCancel context.CancelFunc
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stderrBuf  *boundedBuffer
	procDone   chan struct{}
	readerDone chan struct{}
	started    bool
	writeMu    sync.Mutex
	pendingMu  sync.Mutex
	pending    map[int64]chan rpcOutcome
}

// NewClient constructs a validated MCP client without starting any subprocess or making network calls.
func NewClient(cfg ClientConfig) (*Client, error) {
	cfg.AutoStart = false // Never auto-start on client construction.
	cfg.Transport = strings.ToLower(strings.TrimSpace(cfg.Transport))

	if cfg.Headers != nil {
		cfg.Headers = maps.Clone(cfg.Headers)
	}
	if cfg.Args != nil {
		args := make([]string, len(cfg.Args))
		copy(args, cfg.Args)
		cfg.Args = args
	}
	if cfg.Env != nil {
		env := make([]string, len(cfg.Env))
		copy(env, cfg.Env)
		cfg.Env = env
	}

	switch cfg.Transport {
	case TransportStdio:
		if strings.TrimSpace(cfg.Command) == "" {
			return nil, &ClientError{Kind: ErrorKindConfig, Message: "stdio transport requires Command", Cause: ErrInvalidConfig}
		}
	case TransportHTTP, TransportHTTPS:
		u, err := url.Parse(strings.TrimSpace(cfg.Endpoint))
		if err != nil || u.Host == "" {
			return nil, &ClientError{Kind: ErrorKindConfig, Message: "http transport requires a valid Endpoint URL", Cause: ErrInvalidConfig}
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return nil, &ClientError{Kind: ErrorKindConfig, Message: fmt.Sprintf("unsupported endpoint scheme %q", u.Scheme), Cause: ErrInvalidConfig}
		}
		if cfg.Transport == TransportHTTPS && scheme != "https" {
			return nil, &ClientError{Kind: ErrorKindConfig, Message: "https transport requires an https endpoint", Cause: ErrInvalidConfig}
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

	httpClient := cfg.HTTPClient
	ownsHTTP := false
	if httpClient == nil && (cfg.Transport == TransportHTTP || cfg.Transport == TransportHTTPS) {
		httpClient = &http.Client{}
		ownsHTTP = true
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Client{
		cfg:            cfg,
		httpClient:     httpClient,
		ownsHTTPClient: ownsHTTP,
		baseCtx:        baseCtx,
		baseCancel:     baseCancel,
		pending:        make(map[int64]chan rpcOutcome),
	}, nil
}

// Start explicitly starts the stdio subprocess when ExplicitStartAllowed is true.
// For HTTP transports, Start is a no-op unless the client is already closed.
func (c *Client) Start(ctx context.Context) error {
	if err := c.checkOpen(); err != nil {
		return err
	}
	if c.cfg.Transport != TransportStdio {
		return nil
	}
	return c.ensureStdioStarted(ctx)
}

func (c *Client) checkOpen() error {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.closed {
		return &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "client closed", Cause: ErrClientClosed}
	}
	return nil
}

func (c *Client) ensureStdioStarted(ctx context.Context) error {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	if c.closed {
		return &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "client closed", Cause: ErrClientClosed}
	}
	if !c.cfg.ExplicitStartAllowed {
		return &ClientError{
			Kind:      ErrorKindConfig,
			Retryable: false,
			Message:   "stdio subprocess start requires ExplicitStartAllowed: true",
			Cause:     ErrStartNotAllowed,
		}
	}
	if c.started {
		select {
		case <-c.procDone:
			return &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "stdio subprocess has exited", Cause: ErrTransport}
		default:
			return nil
		}
	}
	if ctx != nil && ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return &ClientError{Kind: ErrorKindTimeout, Retryable: true, Message: "canceled before start", Cause: errors.Join(ErrTimeout, ctx.Err())}
		}
		return &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "canceled before start", Cause: errors.Join(ErrTransport, ctx.Err())}
	}

	procCtx, procCancel := context.WithCancel(c.baseCtx)
	cmd := exec.CommandContext(procCtx, c.cfg.Command, c.cfg.Args...)
	cmd.Dir = c.cfg.Dir
	if len(c.cfg.Env) > 0 {
		cmd.Env = c.cfg.Env
	}
	cmd.WaitDelay = 2 * time.Second

	stdin, err := cmd.StdinPipe()
	if err != nil {
		procCancel()
		return &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "open stdin pipe", Cause: errors.Join(ErrTransport, err)}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		procCancel()
		return &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "open stdout pipe", Cause: errors.Join(ErrTransport, err)}
	}
	stderrBuf := &boundedBuffer{max: maxStderrBytes}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		procCancel()
		return &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "start stdio subprocess", Cause: errors.Join(ErrTransport, err)}
	}

	procDone := make(chan struct{})
	readerDone := make(chan struct{})

	c.procCancel = procCancel
	c.cmd = cmd
	c.stdin = stdin
	c.stderrBuf = stderrBuf
	c.procDone = procDone
	c.readerDone = readerDone
	c.started = true

	go c.stdioReadLoop(stdout, stderrBuf, readerDone)
	go func() {
		_ = cmd.Wait()
		close(procDone)
		<-readerDone
		msg := "stdio subprocess exited"
		if s := stderrBuf.String(); s != "" {
			msg = fmt.Sprintf("stdio subprocess exited: %s", s)
		}
		c.failAllPending(&ClientError{Kind: ErrorKindTransport, Retryable: false, Message: msg, Cause: ErrTransport})
	}()

	return nil
}

func (c *Client) stdioReadLoop(stdout io.Reader, stderrBuf *boundedBuffer, done chan struct{}) {
	defer close(done)
	reader := bufio.NewReader(stdout)
	for {
		line, err := readBoundedLine(reader, c.cfg.MaxResponseBytes)
		if err != nil {
			if errors.Is(err, ErrProtocol) {
				c.failAllPending(&ClientError{Kind: ErrorKindProtocol, Retryable: false, Message: "stdio response exceeds maximum allowed bytes", Cause: err})
				return
			}
			msg := "read stdio response"
			if s := stderrBuf.String(); s != "" {
				msg = fmt.Sprintf("read stdio response (%s)", s)
			}
			c.failAllPending(&ClientError{Kind: ErrorKindTransport, Retryable: false, Message: msg, Cause: errors.Join(ErrTransport, err)})
			return
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var resp jsonRPCResponse
		if err := json.Unmarshal(trimmed, &resp); err != nil {
			// Skip unparseable lines only if we don't know which request they belong to;
			// wait, fail pending? Better surface protocol error only when malformed JSON arrives.
			c.failAllPending(&ClientError{Kind: ErrorKindProtocol, Retryable: false, Message: "invalid json-rpc line on stdio", Cause: errors.Join(ErrProtocol, err)})
			return
		}
		id, ok := parseNumericID(resp.ID)
		if !ok {
			// Ignore JSON-RPC notifications (missing/null id).
			continue
		}
		c.pendingMu.Lock()
		ch, exists := c.pending[id]
		if exists {
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
		if exists {
			ch <- rpcOutcome{resp: resp}
		}
	}
}

func (c *Client) failAllPending(err error) {
	c.pendingMu.Lock()
	pending := c.pending
	c.pending = make(map[int64]chan rpcOutcome)
	c.pendingMu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- rpcOutcome{err: err}:
		default:
		}
	}
}

// Close cleanly cancels active requests, terminates any started stdio subprocess, and releases resources.
func (c *Client) Close() error {
	c.stateMu.Lock()
	if c.closed {
		c.stateMu.Unlock()
		return nil
	}
	c.closed = true
	procCancel := c.procCancel
	stdin := c.stdin
	procDone := c.procDone
	readerDone := c.readerDone
	ownsHTTP := c.ownsHTTPClient
	httpClient := c.httpClient
	c.stateMu.Unlock()

	c.baseCancel()
	c.failAllPending(&ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "client closed", Cause: ErrClientClosed})

	if stdin != nil {
		_ = stdin.Close()
	}
	if procCancel != nil {
		procCancel()
	}
	if procDone != nil {
		<-procDone
	}
	if readerDone != nil {
		<-readerDone
	}
	if ownsHTTP && httpClient != nil {
		httpClient.CloseIdleConnections()
	}
	return nil
}

// ListTools calls MCP tools/list (handling optional cursor pagination) and returns full ToolDefinitions.
func (c *Client) ListTools(ctx context.Context) ([]ToolDefinition, error) {
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	var all []ToolDefinition
	cursor := ""
	seenCursors := make(map[string]bool)

	for page := 0; page < maxListToolPages; page++ {
		var params any = map[string]any{}
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		resp, err := c.callWithRetry(ctx, "tools/list", params, true)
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
		if err := json.Unmarshal(resp.Result, &result); err != nil {
			return nil, &ClientError{
				Kind:      ErrorKindProtocol,
				Retryable: false,
				Message:   "decode tools/list result",
				Cause:     errors.Join(ErrProtocol, err),
			}
		}
		for _, t := range result.Tools {
			schema := t.InputSchema
			if schema == nil && t.AltInputSchema != nil {
				schema = t.AltInputSchema
			}
			readOnly := t.ReadOnly
			if t.Annotations != nil && t.Annotations.ReadOnlyHint {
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
				InputSchema: schema,
			})
		}
		if result.NextCursor == "" {
			break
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
	return all, nil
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
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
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

	// Mandatory secondary permission review hook BEFORE every tools/call.
	if c.cfg.ReviewHook == nil {
		if req.RequireReview || !req.IdempotentReadOnly {
			return ToolCallResult{}, &ClientError{
				Kind:      ErrorKindReviewDenied,
				Retryable: false,
				Message:   "missing ReviewHook for review-required or non-idempotent tool call",
				Cause:     ErrReviewDenied,
			}
		}
	} else {
		if err := c.cfg.ReviewHook(ctx, req.clone()); err != nil {
			return ToolCallResult{}, &ClientError{
				Kind:      ErrorKindReviewDenied,
				Retryable: false,
				Message:   fmt.Sprintf("tool %q denied by review hook", req.Name),
				Cause:     errors.Join(ErrReviewDenied, err),
			}
		}
	}

	params := map[string]any{
		"name": req.Name,
	}
	if req.Arguments != nil {
		params["arguments"] = req.Arguments
	} else {
		params["arguments"] = map[string]any{}
	}

	resp, attempts, dispatched, err := c.dispatchCall(ctx, "tools/call", params, req.IdempotentReadOnly)
	if err != nil {
		if !req.IdempotentReadOnly && dispatched {
			kind := ClassifyError(err)
			if kind == ErrorKindTimeout || kind == ErrorKindTransport {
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
	if err := json.Unmarshal(resp.Result, &result); err != nil {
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

func (c *Client) callWithRetry(ctx context.Context, method string, params any, idempotent bool) (jsonRPCResponse, error) {
	resp, _, _, err := c.dispatchCall(ctx, method, params, idempotent)
	return resp, err
}

func (c *Client) dispatchCall(ctx context.Context, method string, params any, idempotent bool) (jsonRPCResponse, int, bool, error) {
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

		var (
			resp       jsonRPCResponse
			dispatched bool
			err        error
		)
		id := c.nextID.Add(1)
		reqPayload := jsonRPCRequest{
			JSONRPC: "2.0",
			ID:      id,
			Method:  method,
			Params:  params,
		}
		if c.cfg.Transport == TransportStdio {
			resp, dispatched, err = c.doStdio(attemptCtx, reqPayload)
		} else {
			resp, dispatched, err = c.doHTTP(attemptCtx, reqPayload)
		}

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

func (c *Client) doStdio(ctx context.Context, req jsonRPCRequest) (jsonRPCResponse, bool, error) {
	if err := c.ensureStdioStarted(ctx); err != nil {
		return jsonRPCResponse{}, false, err
	}
	data, err := json.Marshal(req)
	if err != nil {
		return jsonRPCResponse{}, false, &ClientError{Kind: ErrorKindProtocol, Retryable: false, Message: "marshal json-rpc request", Cause: errors.Join(ErrProtocol, err)}
	}
	data = append(data, '\n')

	ch := make(chan rpcOutcome, 1)
	c.pendingMu.Lock()
	c.pending[req.ID] = ch
	c.pendingMu.Unlock()

	c.writeMu.Lock()
	c.stateMu.Lock()
	stdin := c.stdin
	procDone := c.procDone
	closed := c.closed
	c.stateMu.Unlock()
	if closed || stdin == nil {
		c.writeMu.Unlock()
		c.removePending(req.ID)
		return jsonRPCResponse{}, false, &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "stdio stdin unavailable", Cause: ErrClientClosed}
	}
	_, writeErr := stdin.Write(data)
	c.writeMu.Unlock()
	if writeErr != nil {
		c.removePending(req.ID)
		return jsonRPCResponse{}, false, &ClientError{Kind: ErrorKindTransport, Retryable: true, Message: "write stdio request", Cause: errors.Join(ErrTransport, writeErr)}
	}

	select {
	case outcome := <-ch:
		if outcome.err != nil {
			return jsonRPCResponse{}, true, outcome.err
		}
		return outcome.resp, true, nil
	case <-ctx.Done():
		c.removePending(req.ID)
		return jsonRPCResponse{}, true, classifyContextErr(ctx.Err())
	case <-procDone:
		c.removePending(req.ID)
		return jsonRPCResponse{}, true, &ClientError{Kind: ErrorKindTransport, Retryable: false, Message: "stdio subprocess exited before reply", Cause: ErrTransport}
	}
}

func (c *Client) removePending(id int64) {
	c.pendingMu.Lock()
	delete(c.pending, id)
	c.pendingMu.Unlock()
}

func (c *Client) doHTTP(ctx context.Context, req jsonRPCRequest) (jsonRPCResponse, bool, error) {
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
	c.sessionMu.RLock()
	sid := c.sessionID
	c.sessionMu.RUnlock()
	if sid != "" {
		httpReq.Header.Set("Mcp-Session-Id", sid)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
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

	if newSID := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); newSID != "" {
		c.sessionMu.Lock()
		c.sessionID = newSID
		c.sessionMu.Unlock()
	}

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
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return jsonRPCResponse{}, true, &ClientError{
			Kind:      ErrorKindProtocol,
			Retryable: false,
			Status:    resp.StatusCode,
			Message:   fmt.Sprintf("unexpected http %d", resp.StatusCode),
			Cause:     ErrProtocol,
		}
	}

	rawBody, err := readBoundedAll(resp.Body, c.cfg.MaxResponseBytes)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return jsonRPCResponse{}, true, &ClientError{Kind: ErrorKindTimeout, Retryable: true, Message: "read http response timed out", Cause: errors.Join(ErrTimeout, err)}
		}
		if errors.Is(err, ErrProtocol) {
			return jsonRPCResponse{}, true, &ClientError{Kind: ErrorKindProtocol, Retryable: false, Message: "http response too large", Cause: err}
		}
		return jsonRPCResponse{}, true, &ClientError{Kind: ErrorKindTransport, Retryable: true, Message: "read http response", Cause: errors.Join(ErrTransport, err)}
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		rpcResp, err := parseSSEResponse(rawBody, req.ID)
		if err != nil {
			return jsonRPCResponse{}, true, err
		}
		return rpcResp, true, nil
	}

	var rpcResp jsonRPCResponse
	if err := json.Unmarshal(rawBody, &rpcResp); err != nil {
		return jsonRPCResponse{}, true, &ClientError{
			Kind:      ErrorKindProtocol,
			Retryable: false,
			Message:   "decode json-rpc http response",
			Cause:     errors.Join(ErrProtocol, err),
		}
	}
	if id, ok := parseNumericID(rpcResp.ID); ok && id != req.ID {
		return jsonRPCResponse{}, true, &ClientError{
			Kind:      ErrorKindProtocol,
			Retryable: false,
			Message:   fmt.Sprintf("json-rpc response id mismatch: got %d want %d", id, req.ID),
			Cause:     ErrProtocol,
		}
	}
	return rpcResp, true, nil
}

func parseSSEResponse(raw []byte, expectedID int64) (jsonRPCResponse, error) {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 16*1024), len(raw)+1024)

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
	if err := scanner.Err(); err != nil {
		return jsonRPCResponse{}, &ClientError{
			Kind:      ErrorKindProtocol,
			Retryable: false,
			Message:   "scan sse response",
			Cause:     errors.Join(ErrProtocol, err),
		}
	}
	if resp, matched, err := flush(); err != nil {
		return jsonRPCResponse{}, err
	} else if matched {
		return resp, nil
	}
	return jsonRPCResponse{}, &ClientError{
		Kind:      ErrorKindProtocol,
		Retryable: false,
		Message:   fmt.Sprintf("sse stream ended without matching json-rpc id %d", expectedID),
		Cause:     ErrProtocol,
	}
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

func readBoundedLine(r *bufio.Reader, maxBytes int64) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if int64(len(buf)) > maxBytes {
			return nil, ErrProtocol
		}
		if err == nil {
			return buf, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(buf) > 0 {
			return buf, nil
		}
		return nil, err
	}
}
