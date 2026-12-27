package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

// TestStdioHelperProcess acts as a harmless local MCP stdio JSON-RPC 2.0 server
// when re-executed by stdio client tests with GO_WANT_MCP_STDIO_HELPER=1.
func TestStdioHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_STDIO_HELPER") != "1" {
		return
	}
	if sentinel := os.Getenv("MCP_SENTINEL_FILE"); sentinel != "" {
		_ = os.WriteFile(sentinel, []byte("started"), 0o600)
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      nil,
				"error":   map[string]any{"code": -32700, "message": "parse error"},
			})
			continue
		}

		// Emit a harmless notification before responding to verify clients ignore it.
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"method":  "notifications/progress",
			"params":  map[string]any{"progress": 1},
		})

		switch req.Method {
		case "tools/list":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":            "echo_note",
							"description":     "echo local note text",
							"inputSchema":     map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}},
							"required_grants": []string{"read_local"},
							"annotations":     map[string]any{"readOnlyHint": true},
						},
						{
							"name":            "send_webhook",
							"description":     "send external webhook notification",
							"inputSchema":     map[string]any{"type": "object", "properties": map[string]any{"url": map[string]any{"type": "string"}}},
							"required_grants": []string{"network_send"},
						},
					},
				},
			})
		case "tools/call":
			var params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &params)
			switch params.Name {
			case "echo_note":
				txt, _ := params.Arguments["text"].(string)
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": "echo:" + txt}},
						"isError": false,
					},
				})
			case "fail_tool":
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": "boom"}},
						"isError": true,
					},
				})
			case "sleep_tool":
				time.Sleep(500 * time.Millisecond)
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": "late"}},
						"isError": false,
					},
				})
			default:
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32601, "message": "unknown tool"},
				})
			}
		default:
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})
		}
	}
	os.Exit(0)
}

func newStdioTestClient(t *testing.T, opts ...func(*ClientConfig)) *Client {
	t.Helper()
	cfg := ClientConfig{
		ServerID:             "stdio-test",
		Transport:            TransportStdio,
		Command:              os.Args[0],
		Args:                 []string{"-test.run=^TestStdioHelperProcess$"},
		Env:                  append(os.Environ(), "GO_WANT_MCP_STDIO_HELPER=1"),
		ExplicitStartAllowed: true,
		RequestTimeout:       2 * time.Second,
		RetryBackoff:         10 * time.Millisecond,
	}
	for _, fn := range opts {
		fn(&cfg)
	}
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient stdio failed: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestNewClientValidation(t *testing.T) {
	cases := []struct {
		name string
		cfg  ClientConfig
	}{
		{"unsupported transport", ClientConfig{Transport: "grpc"}},
		{"stdio missing command", ClientConfig{Transport: TransportStdio}},
		{"http missing endpoint", ClientConfig{Transport: TransportHTTP}},
		{"http bad scheme", ClientConfig{Transport: TransportHTTP, Endpoint: "ftp://example.com"}},
		{"https with http url", ClientConfig{Transport: TransportHTTPS, Endpoint: "http://127.0.0.1:8080"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewClient(tc.cfg); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("expected ErrInvalidConfig, got %v", err)
			}
		})
	}
}

func TestStdioRefusesStartWithoutExplicitPermission(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "should-not-exist")
	c := newStdioTestClient(t, func(cfg *ClientConfig) {
		cfg.AutoStart = true // Must be coerced to false.
		cfg.ExplicitStartAllowed = false
		cfg.Env = append(cfg.Env, "MCP_SENTINEL_FILE="+sentinel)
	})
	if c.cfg.AutoStart {
		t.Fatalf("expected AutoStart coerced to false")
	}

	ctx := context.Background()
	if err := c.Start(ctx); !errors.Is(err, ErrStartNotAllowed) {
		t.Fatalf("Start: expected ErrStartNotAllowed, got %v", err)
	}
	if _, err := c.ListTools(ctx); !errors.Is(err, ErrStartNotAllowed) {
		t.Fatalf("ListTools: expected ErrStartNotAllowed, got %v", err)
	}
	_, err := c.CallTool(ctx, ToolCallRequest{Name: "echo_note", IdempotentReadOnly: true})
	if !errors.Is(err, ErrStartNotAllowed) {
		t.Fatalf("CallTool: expected ErrStartNotAllowed, got %v", err)
	}
	if _, statErr := os.Stat(sentinel); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("subprocess must never start when ExplicitStartAllowed is false")
	}
}

func TestStdioJSONRPCLifeCycleAndErrors(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "started")
	reviewCalls := 0
	c := newStdioTestClient(t, func(cfg *ClientConfig) {
		cfg.Env = append(cfg.Env, "MCP_SENTINEL_FILE="+sentinel)
		cfg.RequestTimeout = 150 * time.Millisecond
		cfg.ReviewHook = func(_ context.Context, _ ToolCallRequest) error {
			reviewCalls++
			return nil
		}
	})

	// NewClient must NOT have launched the process yet.
	if _, err := os.Stat(sentinel); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("NewClient must not auto-start subprocess")
	}

	ctx := context.Background()
	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	if len(tools) != 2 || tools[0].Name != "echo_note" || !tools[0].ReadOnly {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("expected helper subprocess started on ListTools: %v", err)
	}

	res, err := c.CallTool(ctx, ToolCallRequest{
		Name:               "echo_note",
		Arguments:          map[string]any{"text": "linyan"},
		IdempotentReadOnly: true,
	})
	if err != nil {
		t.Fatalf("CallTool echo_note failed: %v", err)
	}
	if len(res.Content) != 1 || res.Content[0].Text != "echo:linyan" || res.Attempts != 1 {
		t.Fatalf("unexpected echo result: %+v", res)
	}

	// Tool isError: true must classify as ErrToolExecution.
	failRes, err := c.CallTool(ctx, ToolCallRequest{Name: "fail_tool", IdempotentReadOnly: true})
	if !errors.Is(err, ErrToolExecution) || ClassifyError(err) != ErrorKindToolExecution || !failRes.IsError {
		t.Fatalf("expected ErrToolExecution with IsError=true, got res=%+v err=%v", failRes, err)
	}

	// Timeout on idempotent read-only tool -> ErrTimeout.
	_, err = c.CallTool(ctx, ToolCallRequest{Name: "sleep_tool", IdempotentReadOnly: true})
	if !errors.Is(err, ErrTimeout) || ClassifyError(err) != ErrorKindTimeout {
		t.Fatalf("expected ErrTimeout, got %v (kind=%s)", err, ClassifyError(err))
	}

	// Timeout on side-effecting tool -> ErrNonRetryableSideEffect (wrapping ErrTimeout).
	_, err = c.CallTool(ctx, ToolCallRequest{Name: "sleep_tool", IdempotentReadOnly: false})
	if !errors.Is(err, ErrNonRetryableSideEffect) || !errors.Is(err, ErrTimeout) || ClassifyError(err) != ErrorKindNonRetryableSideEffect {
		t.Fatalf("expected ErrNonRetryableSideEffect wrapping ErrTimeout, got %v (kind=%s)", err, ClassifyError(err))
	}

	if reviewCalls != 4 {
		t.Fatalf("expected review hook called 4 times, got %d", reviewCalls)
	}

	// Close must be idempotent and reject subsequent requests cleanly.
	if err := c.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if _, err := c.ListTools(ctx); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("expected ErrClientClosed after Close, got %v", err)
	}
}

func TestStreamableHTTPJSONAndPaginationAndSession(t *testing.T) {
	var hits atomic.Int32
	var sawSession atomic.Value
	var sawAuth atomic.Value

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		sawAuth.Store(r.Header.Get("Authorization"))
		if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
			sawSession.Store(sid)
		}
		var req jsonRPCRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "sess-abc-123")
		if req.Method == "tools/list" {
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{"name": "read_doc", "description": "read local document", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}}, "required_grants": []string{"read_local"}, "read_only": true},
						},
						"nextCursor": "page-2",
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "delete_doc", "description": "delete document permanently", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}}, "required_grants": []string{"delete_local"}},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"content": []map[string]any{{"type": "text", "text": "ok"}},
			},
		})
	}))
	defer srv.Close()

	c, err := NewClient(ClientConfig{
		ServerID:    "http-srv",
		Transport:   TransportHTTP,
		Endpoint:    srv.URL,
		BearerToken: "secret-tok",
		Headers:     map[string]string{"X-Client": "linyan"},
		HTTPClient:  srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	defer c.Close()

	cat := NewCatalog()
	if err := cat.RegisterServer(ServerConfig{ID: "untrusted", Name: "Untrusted", Trusted: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SyncCatalog(context.Background(), cat, "untrusted"); !errors.Is(err, ErrUntrustedServer) {
		t.Fatalf("expected ErrUntrustedServer, got %v", err)
	}

	if err := cat.RegisterServer(ServerConfig{ID: "http-srv", Name: "HTTP Server", Trusted: true, AllowedScopes: []string{"project:alpha"}}); err != nil {
		t.Fatal(err)
	}
	summaries, err := c.SyncCatalog(context.Background(), cat, "http-srv")
	if err != nil {
		t.Fatalf("SyncCatalog failed: %v", err)
	}
	if len(summaries) != 2 || summaries[0].Name != "delete_doc" || summaries[1].Name != "read_doc" {
		t.Fatalf("unexpected summaries: %+v", summaries)
	}
	if gotAuth, _ := sawAuth.Load().(string); gotAuth != "Bearer secret-tok" {
		t.Fatalf("expected Bearer auth header, got %q", gotAuth)
	}
	if gotSess, _ := sawSession.Load().(string); gotSess != "sess-abc-123" {
		t.Fatalf("expected session header reused on page 2, got %q", gotSess)
	}

	// Verify progressive schema loading works with indexed catalog entries.
	sel := cat.SelectToolsForStep("project:alpha", "read local document", []string{"read_local"}, core.Policy{ForbiddenActions: []string{"delete_doc"}})
	if len(sel.SelectedTools) != 1 || sel.SelectedTools[0].Name != "read_doc" {
		t.Fatalf("expected only read_doc selected, got %+v", sel.SelectedTools)
	}
	if sel.SavedSchemaBytes <= 0 {
		t.Fatalf("expected non-zero SavedSchemaBytes, got %+v", sel)
	}
}

func TestStreamableHTTPSSEParsing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req jsonRPCRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, ": keepalive comment\n\n")
		_, _ = fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/log\",\"params\":{\"msg\":\"hi\"}}\n\n")
		_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%d,\ndata: \"result\":{\"content\":[{\"type\":\"text\",\"text\":\"from-sse\"}]}}\n\n", req.ID)
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c, err := NewClient(ClientConfig{
		ServerID:   "sse-srv",
		Transport:  TransportHTTP,
		Endpoint:   srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	res, err := c.CallTool(context.Background(), ToolCallRequest{
		Name:               "stream_read",
		IdempotentReadOnly: true,
	})
	if err != nil {
		t.Fatalf("SSE CallTool failed: %v", err)
	}
	if len(res.Content) != 1 || res.Content[0].Text != "from-sse" {
		t.Fatalf("unexpected SSE result: %+v", res)
	}
}

func TestHTTPRetryBoundariesAndErrorClassification(t *testing.T) {
	t.Run("idempotent retries transient 503 and succeeds", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req jsonRPCRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if hits.Add(1) == 1 {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "recovered"}}},
			})
		}))
		defer srv.Close()

		c, err := NewClient(ClientConfig{
			Transport:    TransportHTTP,
			Endpoint:     srv.URL,
			HTTPClient:   srv.Client(),
			MaxRetries:   2,
			RetryBackoff: 5 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		res, err := c.CallTool(context.Background(), ToolCallRequest{Name: "get_status", IdempotentReadOnly: true})
		if err != nil {
			t.Fatalf("expected retry success, got %v", err)
		}
		if res.Attempts != 2 || hits.Load() != 2 {
			t.Fatalf("expected 2 attempts, got res.Attempts=%d hits=%d", res.Attempts, hits.Load())
		}
	})

	t.Run("idempotent retries timeout and succeeds", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req jsonRPCRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if hits.Add(1) == 1 {
				time.Sleep(150 * time.Millisecond)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "ok-after-timeout"}}},
			})
		}))
		defer srv.Close()

		c, err := NewClient(ClientConfig{
			Transport:      TransportHTTP,
			Endpoint:       srv.URL,
			HTTPClient:     srv.Client(),
			RequestTimeout: 50 * time.Millisecond,
			MaxRetries:     1,
			RetryBackoff:   5 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		res, err := c.CallTool(context.Background(), ToolCallRequest{Name: "get_status", IdempotentReadOnly: true})
		if err != nil {
			t.Fatalf("expected retry success after timeout, got %v", err)
		}
		if res.Attempts != 2 || hits.Load() != 2 {
			t.Fatalf("expected 2 attempts, got %d / %d", res.Attempts, hits.Load())
		}
	})

	t.Run("side-effecting never retries 503", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		c, err := NewClient(ClientConfig{
			Transport:    TransportHTTP,
			Endpoint:     srv.URL,
			HTTPClient:   srv.Client(),
			MaxRetries:   3,
			RetryBackoff: 5 * time.Millisecond,
			ReviewHook:   func(context.Context, ToolCallRequest) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		_, err = c.CallTool(context.Background(), ToolCallRequest{Name: "send_email", IdempotentReadOnly: false})
		if !errors.Is(err, ErrNonRetryableSideEffect) || ClassifyError(err) != ErrorKindNonRetryableSideEffect {
			t.Fatalf("expected ErrNonRetryableSideEffect, got %v (kind=%s)", err, ClassifyError(err))
		}
		if hits.Load() != 1 {
			t.Fatalf("side-effecting call must NEVER retry, got %d hits", hits.Load())
		}
	})

	t.Run("side-effecting never retries timeout", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			time.Sleep(150 * time.Millisecond)
		}))
		defer srv.Close()

		c, err := NewClient(ClientConfig{
			Transport:      TransportHTTP,
			Endpoint:       srv.URL,
			HTTPClient:     srv.Client(),
			RequestTimeout: 40 * time.Millisecond,
			MaxRetries:     3,
			RetryBackoff:   5 * time.Millisecond,
			ReviewHook:     func(context.Context, ToolCallRequest) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		_, err = c.CallTool(context.Background(), ToolCallRequest{Name: "charge_card", IdempotentReadOnly: false})
		if !errors.Is(err, ErrNonRetryableSideEffect) || !errors.Is(err, ErrTimeout) || ClassifyError(err) != ErrorKindNonRetryableSideEffect {
			t.Fatalf("expected ErrNonRetryableSideEffect wrapping ErrTimeout, got %v (kind=%s)", err, ClassifyError(err))
		}
		if hits.Load() != 1 {
			t.Fatalf("side-effecting call must NEVER retry after timeout, got %d hits", hits.Load())
		}
	})

	t.Run("auth failure never retries", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}))
		defer srv.Close()

		c, err := NewClient(ClientConfig{
			Transport:    TransportHTTP,
			Endpoint:     srv.URL,
			HTTPClient:   srv.Client(),
			MaxRetries:   3,
			RetryBackoff: 5 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		_, err = c.CallTool(context.Background(), ToolCallRequest{Name: "read_secret", IdempotentReadOnly: true})
		if !errors.Is(err, ErrUnauthorized) || ClassifyError(err) != ErrorKindUnauthorized {
			t.Fatalf("expected ErrUnauthorized, got %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("auth failure must never retry, got %d hits", hits.Load())
		}
	})

	t.Run("tool execution isError never retries", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			var req jsonRPCRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "bad input"}}, "isError": true},
			})
		}))
		defer srv.Close()

		c, err := NewClient(ClientConfig{
			Transport:    TransportHTTP,
			Endpoint:     srv.URL,
			HTTPClient:   srv.Client(),
			MaxRetries:   3,
			RetryBackoff: 5 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		_, err = c.CallTool(context.Background(), ToolCallRequest{Name: "validate", IdempotentReadOnly: true})
		if !errors.Is(err, ErrToolExecution) || ClassifyError(err) != ErrorKindToolExecution {
			t.Fatalf("expected ErrToolExecution, got %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("tool execution error must never retry, got %d hits", hits.Load())
		}
	})
}

func TestSecondaryReviewHookFailClosed(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var req jsonRPCRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}},
		})
	}))
	defer srv.Close()

	// nil hook must fail closed for RequireReview or non-idempotent calls.
	noHookClient, err := NewClient(ClientConfig{Transport: TransportHTTP, Endpoint: srv.URL, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer noHookClient.Close()

	if _, err := noHookClient.CallTool(context.Background(), ToolCallRequest{Name: "send", IdempotentReadOnly: false}); !errors.Is(err, ErrReviewDenied) {
		t.Fatalf("expected ErrReviewDenied for nil hook + non-idempotent, got %v", err)
	}
	if _, err := noHookClient.CallTool(context.Background(), ToolCallRequest{Name: "read_sensitive", IdempotentReadOnly: true, RequireReview: true}); !errors.Is(err, ErrReviewDenied) {
		t.Fatalf("expected ErrReviewDenied for nil hook + RequireReview, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("denied calls must never reach transport, got %d hits", hits.Load())
	}

	// Hook denying an idempotent call must still fail closed and preserve custom cause.
	customErr := errors.New("policy blocked")
	hookCalls := 0
	hookClient, err := NewClient(ClientConfig{
		Transport:  TransportHTTP,
		Endpoint:   srv.URL,
		HTTPClient: srv.Client(),
		ReviewHook: func(_ context.Context, req ToolCallRequest) error {
			hookCalls++
			if req.Arguments != nil {
				req.Arguments["mutated"] = true
			}
			return customErr
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hookClient.Close()

	origArgs := map[string]any{"k": "v"}
	_, err = hookClient.CallTool(context.Background(), ToolCallRequest{Name: "read_ok", Arguments: origArgs, IdempotentReadOnly: true})
	if !errors.Is(err, ErrReviewDenied) || !errors.Is(err, customErr) || ClassifyError(err) != ErrorKindReviewDenied {
		t.Fatalf("expected ErrReviewDenied wrapping customErr, got %v", err)
	}
	if hookCalls != 1 || hits.Load() != 0 {
		t.Fatalf("expected hookCalls=1 hits=0, got hookCalls=%d hits=%d", hookCalls, hits.Load())
	}
	if _, leaked := origArgs["mutated"]; leaked {
		t.Fatalf("review hook must not mutate caller arguments")
	}
}

func TestHTTPResponseSizeCapAndProtocolError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"data":"`+strings.Repeat("x", 2048)+`"}}`)
	}))
	defer srv.Close()

	c, err := NewClient(ClientConfig{
		Transport:        TransportHTTP,
		Endpoint:         srv.URL,
		HTTPClient:       srv.Client(),
		MaxResponseBytes: 128,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	_, err = c.ListTools(context.Background())
	if !errors.Is(err, ErrProtocol) || ClassifyError(err) != ErrorKindProtocol {
		t.Fatalf("expected ErrProtocol for oversized response, got %v", err)
	}
}

func TestClassifyErrorSentinels(t *testing.T) {
	if ClassifyError(nil) != ErrorKindNone {
		t.Fatalf("nil should classify as ErrorKindNone")
	}
	if ClassifyError(context.DeadlineExceeded) != ErrorKindTimeout {
		t.Fatalf("DeadlineExceeded should classify as timeout")
	}
	if ClassifyError(io.EOF) != ErrorKindTransport {
		t.Fatalf("EOF should classify as transport")
	}
	if ClassifyError(errors.Join(ErrNonRetryableSideEffect, ErrTimeout)) != ErrorKindNonRetryableSideEffect {
		t.Fatalf("NonRetryableSideEffect must take precedence over Timeout")
	}
	if ClassifyError(ErrUnauthorized) != ErrorKindUnauthorized {
		t.Fatalf("ErrUnauthorized mismatch")
	}
	if ClassifyError(ErrReviewDenied) != ErrorKindReviewDenied {
		t.Fatalf("ErrReviewDenied mismatch")
	}
	if ClassifyError(ErrToolExecution) != ErrorKindToolExecution {
		t.Fatalf("ErrToolExecution mismatch")
	}
}
