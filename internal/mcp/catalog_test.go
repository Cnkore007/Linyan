package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
)

type fakeLister struct {
	tools []ToolDefinition
}

func (f fakeLister) ListTools(_ context.Context) ([]ToolDefinition, error) {
	return f.tools, nil
}

func TestCatalogTrustFilterAndProgressiveSchemaLoading(t *testing.T) {
	cat := NewCatalog()
	ctx := context.Background()

	// Untrusted server must be rejected from auto-discovery.
	_ = cat.RegisterServer(ServerConfig{ID: "untrusted", Name: "Unknown", Trusted: false, AutoStart: true})
	if _, err := cat.DiscoverTools(ctx, "untrusted", fakeLister{}); !errors.Is(err, ErrUntrustedServer) {
		t.Fatalf("expected ErrUntrustedServer, got %v", err)
	}

	// Trusted server indexes tools without auto-start.
	_ = cat.RegisterServer(ServerConfig{ID: "local-fs", Name: "本地文档工具", Trusted: true, AllowedScopes: []string{"project:qinghe"}})
	n, err := cat.DiscoverTools(ctx, "local-fs", fakeLister{
		tools: []ToolDefinition{
			{
				ToolSummary: ToolSummary{Name: "read_commits", Description: "read weekly commits", RequiredGrants: []string{"read_local"}, ReadOnly: true},
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{"since": map[string]any{"type": "string"}, "repo": map[string]any{"type": "string"}}},
			},
			{
				ToolSummary: ToolSummary{Name: "send_email", Description: "send email externally", RequiredGrants: []string{"send_email"}, ReadOnly: false},
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{"to": map[string]any{"type": "string"}, "body": map[string]any{"type": "string"}, "cc": map[string]any{"type": "string"}}},
			},
			{
				ToolSummary: ToolSummary{Name: "render_video", Description: "render video clip", RequiredGrants: []string{"render_video"}, ReadOnly: false},
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{"prompt": map[string]any{"type": "string"}, "resolution": map[string]any{"type": "string"}}},
			},
		},
	})
	if err != nil || n != 3 {
		t.Fatalf("expected 3 indexed tools, got n=%d err=%v", n, err)
	}

	eff := core.Policy{ForbiddenActions: []string{"send_email"}}
	sel := cat.SelectToolsForStep("project:qinghe", "read weekly commits", []string{"read_local"}, eff)
	if len(sel.SelectedTools) != 1 || sel.SelectedTools[0].Name != "read_commits" {
		t.Fatalf("expected only read_commits selected, got %+v", sel.SelectedTools)
	}
	if sel.SavedSchemaBytes <= 0 {
		t.Fatalf("expected progressive tool schema loading to save bytes, got %+v", sel)
	}
	for _, st := range sel.SelectedTools {
		if st.Name == "send_email" {
			t.Fatalf("forbidden send_email tool must never be loaded")
		}
	}
}
