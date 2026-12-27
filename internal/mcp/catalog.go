package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/Cnkore007/Linyan/internal/core"
)

var (
	ErrUntrustedServer = errors.New("mcp: untrusted server cannot auto-discover or run")
	ErrServerNotFound  = errors.New("mcp: server not registered")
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
}

// ToolSummary holds compact metadata exposed prior to actual tool invocation.
type ToolSummary struct {
	ServerID       string   `json:"server_id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	RequiredGrants []string `json:"required_grants,omitempty"`
	ReadOnly       bool     `json:"read_only"`
}

// ToolDefinition stores the full JSON schema on the host, loaded strictly on demand.
type ToolDefinition struct {
	ToolSummary
	InputSchema map[string]any `json:"input_schema,omitempty"`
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
	servers map[string]ServerConfig
	tools   map[string]ToolDefinition // keyed by serverID + ":" + name
}

func NewCatalog() *Catalog {
	return &Catalog{
		servers: make(map[string]ServerConfig),
		tools:   make(map[string]ToolDefinition),
	}
}

// RegisterServer registers an MCP source without launching any program.
func (c *Catalog) RegisterServer(cfg ServerConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg.AutoStart = false // Never auto-start on discovery/registration.
	c.servers[cfg.ID] = cfg
	return nil
}

// DiscoverTools queries tools/list ONLY for explicitly trusted servers.
func (c *Catalog) DiscoverTools(ctx context.Context, serverID string, lister ToolLister) (int, error) {
	c.mu.RLock()
	cfg, ok := c.servers[serverID]
	c.mu.RUnlock()
	if !ok {
		return 0, ErrServerNotFound
	}
	if !cfg.Trusted {
		return 0, ErrUntrustedServer
	}
	defs, err := lister.ListTools(ctx)
	if err != nil {
		return 0, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, d := range defs {
		d.ServerID = serverID
		c.tools[serverID+":"+d.Name] = d
		count++
	}
	return count, nil
}

// ListSummaries returns compact summaries for all indexed tools.
func (c *Catalog) ListSummaries() []ToolSummary {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]ToolSummary, 0, len(c.tools))
	for _, d := range c.tools {
		out = append(out, d.ToolSummary)
	}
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
	for _, d := range c.tools {
		schemaBytes, _ := json.Marshal(d.InputSchema)
		sel.FullSchemaBytes += len(schemaBytes)

		srv := c.servers[d.ServerID]
		if !srv.Trusted {
			sel.Excluded = append(sel.Excluded, d.Name+": 未受信任来源")
			continue
		}
		if len(srv.AllowedScopes) > 0 && !scopeAllowed(srv.AllowedScopes, scope) {
			sel.Excluded = append(sel.Excluded, d.Name+": 超出工具允许作用域")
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
		sel.Summaries = append(sel.Summaries, d.ToolSummary)

		if qLower == "" || strings.Contains(qLower, strings.ToLower(d.Name)) || matchesKeyword(qLower, d.Description) {
			sel.SelectedTools = append(sel.SelectedTools, d)
			sel.LoadedSchemaBytes += len(schemaBytes)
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
