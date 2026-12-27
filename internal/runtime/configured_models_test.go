package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

func TestConfiguredExternalRequiresTaskApproval(t *testing.T) {
	const fixtureKey = "fixture-key-for-local-tests"
	var requests, lookups atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+fixtureKey {
			t.Error("external request has an incorrect URL or authorization header")
		}
		var payload struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		} else if payload.Model != "test-model" || len(payload.Messages) != 1 || payload.Messages[0].Content != "draft text" {
			t.Errorf("incorrect external prompt payload: %+v", payload)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": "draft with " + fixtureKey}}}})
	}))
	defer upstream.Close()
	adapter := NewOpenAICompatibleAdapter(OpenAICompatConfig{
		ID: ConfiguredExternalID, SettingsRevision: "fixture-revision", Model: "test-model", Endpoint: upstream.URL + "/v1",
		CostPerCallCents: 3, HTTPClient: upstream.Client(),
		LookupAPIKey: func() (string, error) { lookups.Add(1); return fixtureKey, nil },
	})
	ctx := context.Background()
	req := core.CapabilityRequest{
		Operation: "general", TaskID: "t", TaskRevision: 2, Scope: "personal", Inputs: map[string]any{"prompt": "draft text", "private": "excluded", "external_settings_revision": "fixture-revision"},
		InputRefs: []string{"excluded.md"}, PreferredEngineID: ConfiguredExternalID, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 3,
	}
	expires := time.Now().Add(time.Minute)
	grant := core.ContextGrant{
		Role: "author", TaskID: "t", TaskRevision: 2, AllowedScopes: []string{"personal"},
		AllowedActions: []string{ExternalInferenceAction}, ExpiresAt: &expires,
	}
	for _, tc := range []struct {
		name   string
		modify func(*core.CapabilityRequest, *core.ContextGrant)
		want   error
	}{
		{"local only", func(r *core.CapabilityRequest, _ *core.ContextGrant) { r.LocalOnly = true }, ErrUnverifiedLocality},
		{"no uploading", func(r *core.CapabilityRequest, _ *core.ContextGrant) { r.AllowUpload = false }, ErrUploadNotPermitted},
		{"no payment", func(r *core.CapabilityRequest, _ *core.ContextGrant) { r.AllowPaidCall = false }, ErrPaidNotPermitted},
		{"under budget", func(r *core.CapabilityRequest, _ *core.ContextGrant) { r.BudgetCapCents = 2 }, ErrPaidNotPermitted},
		{"no preferred engine", func(r *core.CapabilityRequest, _ *core.ContextGrant) { r.PreferredEngineID = "" }, ErrInferenceApproval},
		{"settings changed", func(r *core.CapabilityRequest, _ *core.ContextGrant) {
			r.Inputs = map[string]any{"prompt": "draft text", "external_settings_revision": "previous-revision"}
		}, ErrInferenceApproval},
		{"no approval", func(_ *core.CapabilityRequest, g *core.ContextGrant) { g.AllowedActions = nil }, ErrInferenceApproval},
		{"stale approval", func(_ *core.CapabilityRequest, g *core.ContextGrant) { g.TaskRevision = 1 }, ErrInferenceApproval},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, g := req, grant
			tc.modify(&r, &g)
			if _, err := adapter.Execute(ctx, r, g); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	if requests.Load() != 0 || lookups.Load() != 0 {
		t.Fatal("unauthorized attempt contacted fixture or fetched key")
	}
	receipt, err := adapter.Execute(ctx, req, grant)
	if err != nil || receipt.CostCents != 3 || receipt.ArtifactContent != "draft with [redacted]" || requests.Load() != 1 {
		t.Fatalf("invalid approved receipt: %+v, %v", receipt, err)
	}
}

func TestCompatibleModelPreservesLongAndIncompleteResults(t *testing.T) {
	for _, test := range []struct {
		finishReason string
		wantStatus   string
	}{
		{finishReason: "stop", wantStatus: "completed"},
		{finishReason: "length", wantStatus: "incomplete"},
	} {
		t.Run(test.finishReason, func(t *testing.T) {
			text := strings.Repeat("逐条核对资料。\n", 1500) + "最后一项证据"
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				if _, capped := payload["max_tokens"]; capped {
					t.Error("request used a fixed output token limit")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{
					"message": map[string]string{"content": text}, "finish_reason": test.finishReason,
				}}})
			}))
			defer upstream.Close()
			adapter := NewOpenAICompatibleAdapter(OpenAICompatConfig{Endpoint: upstream.URL, ClaimedLocal: true})
			receipt, err := adapter.Execute(context.Background(), core.CapabilityRequest{LocalOnly: true}, core.ContextGrant{})
			if err != nil {
				t.Fatal(err)
			}
			if receipt.Status != test.wantStatus || receipt.ArtifactContent != text {
				t.Fatalf("got status %q and %d bytes, want %q and %d bytes", receipt.Status, len(receipt.ArtifactContent), test.wantStatus, len(text))
			}
		})
	}
}

func TestConfiguredExternalDoesNotFollowRedirect(t *testing.T) {
	var forwarded atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { forwarded.Add(1) }))
	defer target.Close()
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer upstream.Close()
	adapter := NewOpenAICompatibleAdapter(OpenAICompatConfig{
		ID: ConfiguredExternalID, SettingsRevision: "fixture-revision", Model: "fixture", Endpoint: upstream.URL, CostPerCallCents: 1, HTTPClient: upstream.Client(),
		LookupAPIKey: func() (string, error) { return "fixture-key", nil },
	})
	expires := time.Now().Add(time.Minute)
	req := core.CapabilityRequest{Operation: "general", TaskID: "t", TaskRevision: 1, Scope: "personal", PreferredEngineID: ConfiguredExternalID, AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 1, Inputs: map[string]any{"prompt": "test", "external_settings_revision": "fixture-revision"}}
	grant := core.ContextGrant{Role: "author", TaskID: "t", TaskRevision: 1, AllowedScopes: []string{"personal"}, AllowedActions: []string{ExternalInferenceAction}, ExpiresAt: &expires}
	if _, err := adapter.Execute(context.Background(), req, grant); err == nil || !strings.Contains(err.Error(), "HTTP 307") || forwarded.Load() != 0 {
		t.Fatalf("redirect dispatched unexpectedly: error %v, forwarded %d", err, forwarded.Load())
	}
}
