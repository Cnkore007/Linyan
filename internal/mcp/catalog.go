package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/Cnkore007/Linyan/internal/core"
)

var (
	ErrUntrustedServer = errors.New("mcp: untrusted server cannot auto-discover or run")
	ErrServerNotFound  = errors.New("mcp: server not registered")
	ErrCatalogChanged  = errors.New("mcp: server configuration or catalog changed during discovery")
)

// ServerConfig describes a local or remote MCP tool server.
// AutoStart is always coerced to false on discovery so registering a plugin never launches arbitrary processes.
type ServerConfig struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	Transport     string   `json:"transport"` // "stdio", "http", "inmemory"
	Endpoint      string   `json:"endpoint,omitempty"`
	Trusted       bool     `json:"trusted"`
	AllowedScopes []string `json:"allowed_scopes,omitempty"`
	AutoStart     bool     `json:"auto_start"`
	credentials   [32]byte
}

// ServerSummary exposes registered sources without connection credentials or endpoints.
type ServerSummary struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	AllowedScopes []string `json:"allowed_scopes,omitempty"`
}

// ToolSummary holds compact metadata exposed prior to actual tool invocation.
type ToolSummary struct {
	ServerID       string   `json:"server_id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	RequiredGrants []string `json:"required_grants,omitempty"`
	ReadOnly       bool     `json:"read_only"`
	Digest         string   `json:"definition_digest"`
	Revision       string   `json:"definition_revision"`
}

// ToolDefinition stores the full JSON schema on the host, loaded strictly on demand.
type ToolDefinition struct {
	ToolSummary
	InputSchema      map[string]any `json:"input_schema,omitempty"`
	contract         map[string]any
	parameterHeaders []parameterHeader
}

// ToolLister mirrors MCP's JSON-RPC 2.0 tools/list method.
type ToolLister interface {
	ListTools(ctx context.Context) ([]ToolDefinition, error)
}

// StepSelection reports selected tools and exact schema byte savings.
type StepSelection struct {
	Summaries         []ToolSummary    `json:"summaries"`
	SelectedTools     []ToolDefinition `json:"selected_tools"`
	Excluded          []string         `json:"excluded,omitempty"`
	FullSchemaBytes   int              `json:"full_schema_bytes"`
	SummaryBytes      int              `json:"summary_bytes"`
	LoadedSchemaBytes int              `json:"loaded_schema_bytes"`
	SavedSchemaBytes  int              `json:"saved_schema_bytes"`
}

// Catalog indexes trusted MCP tools separately from SKILL.md instructions.
type Catalog struct {
	mu      sync.RWMutex
	servers map[string]*catalogServer
}

type catalogServer struct {
	config         ServerConfig
	tools          map[string]ToolDefinition
	discovery      uint64
	discoverCancel context.CancelFunc
	active         map[*activeToolCall]struct{}
}

func NewCatalog() *Catalog {
	return &Catalog{servers: make(map[string]*catalogServer)}
}

// RegisterServer registers an MCP source without launching any program.
func (c *Catalog) RegisterServer(cfg ServerConfig) error {
	if strings.TrimSpace(cfg.ID) == "" {
		return ErrInvalidConfig
	}
	cfg.AutoStart = false
	cfg.AllowedScopes = normalizedStrings(cfg.AllowedScopes)
	c.mu.Lock()
	defer c.mu.Unlock()
	if previous := c.servers[cfg.ID]; previous != nil {
		if reflect.DeepEqual(previous.config, cfg) {
			return nil
		}
		previous.cancelAll()
	}
	c.servers[cfg.ID] = &catalogServer{config: cfg}
	return nil
}

func normalizedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := slices.Clone(values)
	slices.Sort(out)
	return slices.Compact(out)
}

// DiscoverTools replaces a trusted server's entire snapshot after complete discovery.
func (c *Catalog) DiscoverTools(ctx context.Context, serverID string, lister ToolLister) (int, error) {
	c.mu.Lock()
	srv := c.servers[serverID]
	if srv == nil {
		c.mu.Unlock()
		return 0, ErrServerNotFound
	}
	if !srv.config.Trusted {
		c.mu.Unlock()
		return 0, ErrUntrustedServer
	}
	if client, ok := lister.(*Client); ok && !client.matchesServer(srv.config) {
		c.mu.Unlock()
		return 0, ErrCatalogChanged
	}
	srv.discovery++
	discovery := srv.discovery
	if srv.discoverCancel != nil {
		srv.discoverCancel()
	}
	discoveryCtx, cancel := context.WithCancel(ctx)
	srv.discoverCancel = cancel
	c.mu.Unlock()
	defer func() {
		cancel()
		c.mu.Lock()
		defer c.mu.Unlock()
		if srv.discovery == discovery {
			srv.discoverCancel = nil
		}
	}()

	defs, err := lister.ListTools(discoveryCtx)
	if err != nil {
		return 0, err
	}
	next := make(map[string]ToolDefinition, len(defs))
	for _, d := range defs {
		if _, duplicate := next[d.Name]; d.Name == "" || duplicate {
			return 0, fmt.Errorf("%w: empty or duplicate tool name %q", ErrProtocol, d.Name)
		}
		d.ServerID = serverID
		d.RequiredGrants = normalizedStrings(d.RequiredGrants)
		d.Digest, d.Revision = "", ""
		raw, err := json.Marshal(struct {
			Definition ToolDefinition
			Contract   map[string]any
		}{d, d.contract})
		if err != nil {
			return 0, fmt.Errorf("%w: serialize tool definition: %v", ErrProtocol, err)
		}
		d.Digest = fmt.Sprintf("%x", sha256.Sum256(raw))
		next[d.Name] = cloneDefinition(d)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if c.servers[serverID] != srv || srv.discovery != discovery {
		return 0, ErrCatalogChanged
	}
	for name, d := range next {
		if previous := srv.tools[name]; previous.Digest == d.Digest {
			d.Revision = previous.Revision
		} else {
			d.Revision = rand.Text()
		}
		next[name] = d
	}
	srv.cancelChanged(next)
	srv.tools = next
	return len(next), nil
}

func cloneDefinition(d ToolDefinition) ToolDefinition {
	d.RequiredGrants = slices.Clone(d.RequiredGrants)
	if d.InputSchema != nil {
		raw, _ := json.Marshal(d.InputSchema) // Validated when indexing.
		// Decode into a fresh map so no nested caller-owned values remain.
		d.InputSchema = nil
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.UseNumber()
		_ = decoder.Decode(&d.InputSchema)
	}
	d.contract = nil
	return d
}

func (c *Catalog) ListServers() []ServerSummary {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]ServerSummary, 0, len(c.servers))
	for _, srv := range c.servers {
		if srv.config.Trusted {
			out = append(out, ServerSummary{ID: srv.config.ID, Name: srv.config.Name, AllowedScopes: slices.Clone(srv.config.AllowedScopes)})
		}
	}
	slices.SortFunc(out, func(a, b ServerSummary) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// ListSummaries returns compact summaries for all indexed tools.
func (c *Catalog) ListSummaries() []ToolSummary {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]ToolSummary, 0)
	for _, srv := range c.servers {
		for _, d := range srv.tools {
			d.RequiredGrants = slices.Clone(d.RequiredGrants)
			out = append(out, d.ToolSummary)
		}
	}
	slices.SortFunc(out, func(a, b ToolSummary) int {
		if byServer := strings.Compare(a.ServerID, b.ServerID); byServer != 0 {
			return byServer
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// SelectToolsForStep enforces scope, effective policy forbidden actions, and ContextGrant,
// loading full InputSchema ONLY for authorized tools matching the current step query.
func (c *Catalog) SelectToolsForStep(scope, query string, grantedActions []string, effPolicy core.Policy) StepSelection {
	c.mu.RLock()
	defer c.mu.RUnlock()

	grantSet := make(map[string]bool, len(grantedActions))
	for _, g := range grantedActions {
		grantSet[g] = true
	}
	forbidSet := make(map[string]bool, len(effPolicy.ForbiddenActions))
	for _, f := range effPolicy.ForbiddenActions {
		forbidSet[f] = true
	}
	qLower := strings.ToLower(query)

	var sel StepSelection
	for _, srv := range c.servers {
		for _, d := range srv.tools {
			schemaBytes, _ := json.Marshal(d.InputSchema)
			sel.FullSchemaBytes += len(schemaBytes)

			if srv.config.Transport == TransportStdio {
				sel.Excluded = append(sel.Excluded, d.Name+": 本地执行隔离不可用")
				continue
			}
			if !srv.config.Trusted {
				sel.Excluded = append(sel.Excluded, d.Name+": 未受信任来源")
				continue
			}
			if len(srv.config.AllowedScopes) > 0 && !scopeAllowed(srv.config.AllowedScopes, scope) {
				sel.Excluded = append(sel.Excluded, d.Name+": 超出工具允许作用域")
				continue
			}
			if effPolicy.LocalOnly && (srv.config.Transport == TransportHTTP || srv.config.Transport == TransportHTTPS) {
				sel.Excluded = append(sel.Excluded, d.Name+": 策略仅允许本地执行")
				continue
			}
			if forbidSet[d.Name] {
				sel.Excluded = append(sel.Excluded, d.Name+": 策略禁止该操作")
				continue
			}
			missingGrant := ""
			for _, g := range d.RequiredGrants {
				if forbidSet[g] {
					missingGrant = g + "（策略禁止）"
					break
				}
				if !grantSet[g] {
					missingGrant = g
					break
				}
			}
			if missingGrant != "" {
				sel.Excluded = append(sel.Excluded, d.Name+": 缺少授权 "+missingGrant)
				continue
			}

			sumBytes, _ := json.Marshal(d.ToolSummary)
			sel.SummaryBytes += len(sumBytes)
			summary := d.ToolSummary
			summary.RequiredGrants = slices.Clone(summary.RequiredGrants)
			sel.Summaries = append(sel.Summaries, summary)

			if qLower == "" || strings.Contains(qLower, strings.ToLower(d.Name)) || matchesKeyword(qLower, d.Description) {
				sel.SelectedTools = append(sel.SelectedTools, cloneDefinition(d))
				sel.LoadedSchemaBytes += len(schemaBytes)
			}
		}
	}

	sel.SavedSchemaBytes = sel.FullSchemaBytes - sel.LoadedSchemaBytes
	if sel.SavedSchemaBytes < 0 {
		sel.SavedSchemaBytes = 0
	}
	return sel
}

func scopeAllowed(allowed []string, target string) bool {
	for _, a := range allowed {
		if core.MatchesScope(a, target) || a == target {
			return true
		}
	}
	return false
}

func matchesKeyword(qLower, desc string) bool {
	for _, tok := range strings.Fields(strings.ToLower(desc)) {
		if len(tok) >= 2 && strings.Contains(qLower, tok) {
			return true
		}
	}
	return false
}

func reviewDenied(message string, cause error) error {
	return &ClientError{Kind: ErrorKindReviewDenied, Message: message, Cause: errors.Join(ErrReviewDenied, cause)}
}

type activeToolCall struct {
	name     string
	revision string
	cancel   context.CancelFunc
}

func (srv *catalogServer) cancelAll() {
	if srv.discoverCancel != nil {
		srv.discoverCancel()
	}
	srv.cancelChanged(nil)
}

func (srv *catalogServer) cancelChanged(next map[string]ToolDefinition) {
	for call := range srv.active {
		if next[call.name].Revision != call.revision {
			call.cancel()
			delete(srv.active, call)
		}
	}
}

func (c *Catalog) beginCall(ctx context.Context, client *Client, req ToolCallRequest) (context.Context, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	srv := c.servers[client.cfg.ServerID]
	if err := srv.checkApproval(client, req); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	call := &activeToolCall{name: req.Name, revision: req.DefinitionRevision, cancel: cancel}
	if srv.active == nil {
		srv.active = make(map[*activeToolCall]struct{})
	}
	srv.active[call] = struct{}{}
	return ctx, func() {
		cancel()
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(srv.active, call)
	}, nil
}

func (c *Catalog) approvedDefinition(client *Client, req ToolCallRequest) (ToolDefinition, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	srv := c.servers[client.cfg.ServerID]
	if err := srv.checkApproval(client, req); err != nil {
		return ToolDefinition{}, err
	}
	definition := srv.tools[req.Name]
	definition.RequiredGrants = slices.Clone(definition.RequiredGrants)
	return definition, nil
}

func (srv *catalogServer) checkApproval(client *Client, req ToolCallRequest) error {
	if srv == nil || !srv.config.Trusted || !client.matchesServer(srv.config) {
		return reviewDenied("server trust or identity changed", nil)
	}
	if req.Scope == "" || (len(srv.config.AllowedScopes) > 0 && !scopeAllowed(srv.config.AllowedScopes, req.Scope)) {
		return reviewDenied("tool call scope is not authorized", nil)
	}
	tool, ok := srv.tools[req.Name]
	if !ok || tool.Revision != req.DefinitionRevision {
		return reviewDenied("tool definition changed or was removed; review the current catalog revision", nil)
	}
	if req.IdempotentReadOnly && !tool.ReadOnly {
		return reviewDenied("catalog definition does not permit read-only retries", nil)
	}
	return nil
}

// RevokeServer removes trust, indexed definitions and all previous approvals for the server.
func (c *Catalog) RevokeServer(serverID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if srv := c.servers[serverID]; srv != nil {
		srv.cancelAll()
		delete(c.servers, serverID)
	}
}
