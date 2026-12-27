package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStdioFailsClosedWithoutVerifiedIsolation(t *testing.T) {
	for _, permitted := range []bool{false, true} {
		client, err := NewClient(ClientConfig{
			Transport: TransportStdio, Command: os.Args[0], AutoStart: true, ExplicitStartAllowed: permitted,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		ctx := context.Background()
		for _, err := range []error{client.Start(ctx), listError(client.ListTools(ctx)), callError(client.CallTool(ctx, ToolCallRequest{Name: "disabled"}))} {
			if !errors.Is(err, ErrIsolationUnavailable) || errors.Is(err, ErrStartNotAllowed) == permitted {
				t.Fatalf("explicit permission %v: got %v", permitted, err)
			}
		}
	}
}

func listError(_ []ToolDefinition, err error) error { return err }
func callError(_ ToolCallResult, err error) error   { return err }

func TestNewClientValidation(t *testing.T) {
	for _, config := range []ClientConfig{
		{Transport: "unknown"}, {Transport: TransportStdio}, {Transport: TransportHTTP},
		{Transport: TransportHTTPS, Endpoint: "http://localhost"},
		{Transport: TransportHTTP, Endpoint: "http://remote.example"},
		{Transport: TransportHTTP, Endpoint: "http://localhost", Headers: map[string]string{"mcp-protocol-version": "2025-06-18"}},
	} {
		if _, err := NewClient(config); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("NewClient(%+v): got %v", config, err)
		}
	}
}

func rpcResult(w http.ResponseWriter, id int64, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func decodeRPC(t *testing.T, r *http.Request) jsonRPCRequest {
	t.Helper()
	var req jsonRPCRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		t.Errorf("decode request: %v", err)
	}
	return req
}

func modernFixture(t *testing.T, tools func() []map[string]any, call func(http.ResponseWriter, *http.Request, jsonRPCRequest)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := decodeRPC(t, r)
		params, _ := req.Params.(map[string]any)
		metadata, _ := params["_meta"].(map[string]any)
		if metadata["io.modelcontextprotocol/protocolVersion"] != modernProtocol || metadata["io.modelcontextprotocol/clientCapabilities"] == nil || metadata["io.modelcontextprotocol/clientInfo"] == nil {
			t.Errorf("missing modern metadata: %#v", req)
		}
		if r.Header.Get("Mcp-Protocol-Version") != modernProtocol || r.Header.Get("Mcp-Session-Id") != "" || r.Header.Get("Mcp-Method") != req.Method {
			t.Errorf("unexpected modern headers: %v", r.Header)
		}
		switch req.Method {
		case "server/discover":
			w.Header().Set("Mcp-Session-Id", "ignore-for-stateless")
			rpcResult(w, req.ID, map[string]any{"resultType": "complete", "supportedVersions": []string{modernProtocol}})
		case "tools/list":
			rpcResult(w, req.ID, map[string]any{"resultType": "complete", "tools": tools()})
		case "tools/call":
			if r.Header.Get("Mcp-Name") != params["name"] {
				t.Errorf("Mcp-Name does not match request: %v", r.Header)
			}
			call(w, r, req)
		default:
			t.Errorf("unexpected MCP method %q", req.Method)
			http.Error(w, "unexpected method", http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func fixtureTool(description string, readOnly bool) []map[string]any {
	return []map[string]any{{"name": "fixture", "description": description, "read_only": readOnly,
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"record": map[string]any{"type": "object"}}}}}
}

func fixtureClient(t *testing.T, server *httptest.Server, cfg ClientConfig) *Client {
	t.Helper()
	cfg.ServerID, cfg.Transport, cfg.Endpoint = "fixture", TransportHTTP, server.URL
	cfg.Catalog = NewCatalog()
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if err := client.RegisterCatalogServer(cfg.Catalog, ServerConfig{ID: cfg.ServerID, Trusted: true, AllowedScopes: []string{"project:fixture"}}); err != nil {
		t.Fatal(err)
	}
	return client
}

func syncFixture(t *testing.T, client *Client) ToolSummary {
	t.Helper()
	summaries, err := client.SyncCatalog(context.Background(), client.cfg.Catalog, "")
	if err != nil || len(summaries) != 1 {
		t.Fatalf("sync: summaries=%+v err=%v", summaries, err)
	}
	return summaries[0]
}

func TestModernMCPReviewDefinitionChangesAndRevocation(t *testing.T) {
	var definition atomic.Int32
	var calls atomic.Int32
	var reviews atomic.Int32
	var approved atomic.Bool
	approved.Store(true)
	server := modernFixture(t, func() []map[string]any {
		tools := fixtureTool("read status", true)
		switch definition.Load() {
		case 1:
			tools[0]["description"] = "read changed status"
		case 2:
			return []map[string]any{}
		}
		return tools
	}, func(w http.ResponseWriter, _ *http.Request, req jsonRPCRequest) {
		calls.Add(1)
		args := req.Params.(map[string]any)["arguments"].(map[string]any)
		if value := args["record"].(map[string]any)["field"]; value != "approved" || len(args) != 1 {
			t.Errorf("unexpected arguments: %+v", args)
		}
		rpcResult(w, req.ID, map[string]any{"resultType": "complete", "structuredContent": []any{"ok"}})
	})
	client := fixtureClient(t, server, ClientConfig{ReviewHook: func(_ context.Context, req ToolCallRequest) error {
		reviews.Add(1)
		if !approved.Load() || len(req.Arguments) != 1 || req.Arguments["record"].(map[string]any)["field"] != "approved" {
			return errors.New("field or approval revoked")
		}
		req.Arguments["record"].(map[string]any)["field"] = "mutation must stay local"
		return nil
	}})
	ctx := context.Background()
	first := syncFixture(t, client)
	req := ToolCallRequest{Name: first.Name, Scope: "project:fixture", DefinitionRevision: first.Revision,
		Arguments: map[string]any{"record": map[string]any{"field": "approved"}}, IdempotentReadOnly: true}
	if result, err := client.CallTool(ctx, req); err != nil || result.Attempts != 1 {
		t.Fatalf("approved call: %+v %v", result, err)
	}
	approved.Store(false)
	if _, err := client.CallTool(ctx, req); !errors.Is(err, ErrReviewDenied) {
		t.Fatalf("revoked user approval: %v", err)
	}
	approved.Store(true)
	definition.Store(1)
	if _, err := client.CallTool(ctx, req); !errors.Is(err, ErrReviewDenied) {
		t.Fatalf("definition changed: %v", err)
	}
	current := syncFixture(t, client)
	if current.Revision == first.Revision || current.Digest == first.Digest {
		t.Fatalf("revision/digest didn't change: first=%+v current=%+v", first, current)
	}
	req.DefinitionRevision = current.Revision
	if _, err := client.CallTool(ctx, req); err != nil {
		t.Fatalf("reapproved definition: %v", err)
	}
	definition.Store(2)
	if _, err := client.CallTool(ctx, req); !errors.Is(err, ErrReviewDenied) || len(client.cfg.Catalog.ListSummaries()) != 0 {
		t.Fatalf("removed tool remains usable: %v", err)
	}
	definition.Store(0)
	if restored := syncFixture(t, client); restored.Digest != first.Digest || restored.Revision == first.Revision {
		t.Fatalf("restored definition inherited old approval: %+v", restored)
	}
	client.cfg.Catalog.RevokeServer("fixture")
	if _, err := client.CallTool(ctx, req); !errors.Is(err, ErrReviewDenied) || calls.Load() != 2 || reviews.Load() != 3 {
		t.Fatalf("revoked server: calls=%d reviews=%d err=%v", calls.Load(), reviews.Load(), err)
	}
}

func TestLegacyMCPNegotiationPaginationAndSessionExpiry(t *testing.T) {
	var requests []string
	var initializeHits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := decodeRPC(t, r)
		requests = append(requests, req.Method)
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("missing configured authorization")
		}
		switch req.Method {
		case "server/discover":
			http.Error(w, "initialize first", http.StatusBadRequest)
		case "initialize":
			initializeHits++
			w.Header().Set("Mcp-Session-Id", fmt.Sprintf("legacy-%d", initializeHits))
			rpcResult(w, req.ID, map[string]any{"protocolVersion": "2025-06-18", "serverInfo": map[string]any{"name": "Legacy", "version": "1"}})
		case "notifications/initialized", "tools/list", "tools/call":
			if r.Header.Get("Mcp-Session-Id") != fmt.Sprintf("legacy-%d", initializeHits) || r.Header.Get("Mcp-Protocol-Version") != "2025-06-18" {
				t.Errorf("legacy headers not carried: %+v", r.Header)
			}
			switch req.Method {
			case "notifications/initialized":
				if req.ID != 0 {
					t.Errorf("notification has request ID: %d", req.ID)
				}
				w.WriteHeader(http.StatusAccepted)
			case "tools/list":
				if req.Params.(map[string]any)["cursor"] == "page-2" {
					rpcResult(w, req.ID, map[string]any{"tools": fixtureTool("legacy tool", true)})
				} else {
					rpcResult(w, req.ID, map[string]any{"tools": []any{}, "nextCursor": "page-2"})
				}
			case "tools/call":
				http.Error(w, "session expired", http.StatusNotFound)
			}
		}
	}))
	defer server.Close()
	client := fixtureClient(t, server, ClientConfig{BearerToken: "secret", MaxRetries: 3, ReviewHook: func(context.Context, ToolCallRequest) error { return nil }})
	tool := syncFixture(t, client)
	_, err := client.CallTool(context.Background(), ToolCallRequest{Name: tool.Name, Scope: "project:fixture", DefinitionRevision: tool.Revision})
	if !errors.Is(err, ErrNonRetryableSideEffect) || initializeHits != 1 {
		t.Fatalf("expired session action attempted fallback: inits=%d err=%v", initializeHits, err)
	}
	if refreshed := syncFixture(t, client); refreshed.Revision != tool.Revision || initializeHits != 2 {
		t.Fatalf("new discovery did not recover: inits=%d refreshed=%+v", initializeHits, refreshed)
	}
	want := []string{"server/discover", "initialize", "notifications/initialized", "tools/list", "tools/list", "tools/list", "tools/list", "tools/call", "server/discover", "initialize", "notifications/initialized", "tools/list", "tools/list"}
	if !slices.Equal(requests, want) {
		t.Fatalf("requests got %v, want %v", requests, want)
	}
}

func TestHTTPRetryBoundary(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		readOnly bool
		attempts int32
		want     error
	}{
		{"read-only transient retries", http.StatusServiceUnavailable, true, 2, nil},
		{"side effect HTTP 503", http.StatusServiceUnavailable, false, 1, ErrNonRetryableSideEffect},
		{"authorization rejection", http.StatusUnauthorized, true, 1, ErrUnauthorized},
		{"execution error", http.StatusOK, true, 1, ErrToolExecution},
		{"version rejection during action", http.StatusBadRequest, true, 1, ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits, reviews atomic.Int32
			server := modernFixture(t, func() []map[string]any { return fixtureTool("status", tc.readOnly) }, func(w http.ResponseWriter, _ *http.Request, req jsonRPCRequest) {
				n := hits.Add(1)
				if n > 1 {
					rpcResult(w, req.ID, map[string]any{"resultType": "complete"})
					return
				}
				if tc.status == http.StatusOK {
					rpcResult(w, req.ID, map[string]any{"resultType": "complete", "isError": true})
					return
				}
				w.WriteHeader(tc.status)
				if tc.status == http.StatusBadRequest {
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"error":{"code":-32022,"data":{"supported":["2025-11-25"]}}}`, req.ID)
				}
			})
			client := fixtureClient(t, server, ClientConfig{MaxRetries: 3, RetryBackoff: time.Millisecond, ReviewHook: func(context.Context, ToolCallRequest) error { reviews.Add(1); return nil }})
			tool := syncFixture(t, client)
			_, err := client.CallTool(context.Background(), ToolCallRequest{Name: tool.Name, Scope: "project:fixture", DefinitionRevision: tool.Revision, IdempotentReadOnly: tc.readOnly})
			if !errors.Is(err, tc.want) || hits.Load() != tc.attempts || reviews.Load() != tc.attempts {
				t.Fatalf("calls=%d reviews=%d err=%v", hits.Load(), reviews.Load(), err)
			}
		})
	}
}

func TestModernSSECompletionAndRevocationCancel(t *testing.T) {
	var started = make(chan struct{})
	var disconnected = make(chan struct{})
	var block atomic.Bool
	server := modernFixture(t, func() []map[string]any { return fixtureTool("status", true) }, func(w http.ResponseWriter, r *http.Request, req jsonRPCRequest) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": keepalive\n\n")
		if block.Load() {
			w.(http.Flusher).Flush()
			close(started)
			<-r.Context().Done()
			close(disconnected)
			return
		}
		_, _ = fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{\"resultType\":\"complete\"}}\n\n", req.ID)
		w.(http.Flusher).Flush()
		// A final SSE event must finish the client request before server disconnect.
		<-r.Context().Done()
	})
	client := fixtureClient(t, server, ClientConfig{RequestTimeout: 2 * time.Second, ReviewHook: func(context.Context, ToolCallRequest) error { return nil }})
	tool := syncFixture(t, client)
	req := ToolCallRequest{Name: tool.Name, Scope: "project:fixture", DefinitionRevision: tool.Revision, IdempotentReadOnly: true}
	if _, err := client.CallTool(context.Background(), req); err != nil {
		t.Fatalf("stream should finish on final event: %v", err)
	}
	block.Store(true)
	done := make(chan error, 1)
	go func() { done <- callError(client.CallTool(context.Background(), req)) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("tool stream never started")
	}
	client.cfg.Catalog.RevokeServer("fixture")
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("revocation did not cancel call: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("tool call still blocked")
	}
	select {
	case <-disconnected:
	case <-time.After(time.Second):
		t.Fatal("server did not observe cancellation")
	}
}

func TestMCPFailsClosedWithoutReview(t *testing.T) {
	server := modernFixture(t, func() []map[string]any { return fixtureTool("status", true) }, func(http.ResponseWriter, *http.Request, jsonRPCRequest) {
		t.Error("unreviewed call reached transport")
	})
	client := fixtureClient(t, server, ClientConfig{})
	tool := syncFixture(t, client)
	_, err := client.CallTool(context.Background(), ToolCallRequest{Name: tool.Name, Scope: "project:fixture", DefinitionRevision: tool.Revision, IdempotentReadOnly: true})
	if !errors.Is(err, ErrReviewDenied) {
		t.Fatalf("unexpected review result: %v", err)
	}
}

func TestHTTPResponseSizeCapAndProtocolError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"data":"`+strings.Repeat("x", 2048)+`"}}`)
	}))
	defer server.Close()
	client := fixtureClient(t, server, ClientConfig{MaxResponseBytes: 128})
	_, err := client.ListTools(context.Background())
	if !errors.Is(err, ErrProtocol) || ClassifyError(err) != ErrorKindProtocol {
		t.Fatalf("expected oversized response protocol error, got %v", err)
	}
}

func TestClassifyErrorSentinels(t *testing.T) {
	for cause, kind := range map[error]ErrorKind{
		ErrTimeout: ErrorKindTimeout, ErrTransport: ErrorKindTransport, ErrUnauthorized: ErrorKindUnauthorized,
		ErrReviewDenied: ErrorKindReviewDenied, ErrToolExecution: ErrorKindToolExecution,
		ErrNonRetryableSideEffect: ErrorKindNonRetryableSideEffect, ErrStartNotAllowed: ErrorKindConfig,
		ErrInvalidConfig: ErrorKindConfig, ErrIsolationUnavailable: ErrorKindConfig, ErrProtocol: ErrorKindProtocol,
	} {
		if got := ClassifyError(cause); got != kind {
			t.Errorf("ClassifyError(%v) = %q, want %q", cause, got, kind)
		}
	}
}

func TestModernMCPMirrorsApprovedArgumentsAndExcludesInvalidAnnotations(t *testing.T) {
	server := modernFixture(t, func() []map[string]any {
		tools := fixtureTool("reports region", true)
		properties := tools[0]["inputSchema"].(map[string]any)["properties"].(map[string]any)
		properties["record"].(map[string]any)["properties"] = map[string]any{
			"region": map[string]any{"type": "string", "x-mcp-header": "Region"},
		}
		return append(tools, map[string]any{
			"name": "invalid",
			"inputSchema": map[string]any{"type": "object", "anyOf": []any{
				map[string]any{"properties": map[string]any{"fallback": map[string]any{"type": "string", "x-mcp-header": "Region"}}},
			}},
		})
	}, func(w http.ResponseWriter, r *http.Request, req jsonRPCRequest) {
		if got := r.Header.Get("Mcp-Param-Region"); got != "=?base64?5YyX5Lqs?=" {
			t.Errorf("unexpected region header %q", got)
		}
		rpcResult(w, req.ID, map[string]any{"resultType": "complete"})
	})
	client := fixtureClient(t, server, ClientConfig{ReviewHook: func(_ context.Context, req ToolCallRequest) error {
		if req.Definition.Revision != req.DefinitionRevision || len(req.Arguments) != 1 || req.Arguments["record"].(map[string]any)["region"] != "北京" {
			return errors.New("outside user approval")
		}
		return nil
	}})
	tool := syncFixture(t, client)
	req := ToolCallRequest{Name: tool.Name, Scope: "project:fixture", DefinitionRevision: tool.Revision,
		Arguments: map[string]any{"record": map[string]any{"region": "北京"}}, IdempotentReadOnly: true}
	if _, err := client.CallTool(context.Background(), req); err != nil {
		t.Fatal(err)
	}
}
