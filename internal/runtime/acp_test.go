package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

func TestACPAdapterLocalityBlocksCloudProxyBeforeNetwork(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cases := []struct {
		name string
		cfg  ACPConfig
	}{
		{
			name: "ollama cloud tag",
			cfg: ACPConfig{
				ID:           "acp-cloud-tag",
				Endpoint:     srv.URL,
				Model:        "qwen3:cloud",
				ClaimedLocal: true,
			},
		},
		{
			name: "remote model keyword",
			cfg: ACPConfig{
				ID:           "acp-remote-model",
				Endpoint:     srv.URL,
				Model:        "agent-remote-v1",
				ClaimedLocal: true,
			},
		},
		{
			name: "explicit proxy flag",
			cfg: ACPConfig{
				ID:              "acp-proxy-flag",
				Endpoint:        srv.URL,
				Model:           "local-model",
				ClaimedLocal:    true,
				CloudProxyModel: true,
				Isolation: IsolationCaps{
					CleanSession:        true,
					ControlledNetwork:   true,
					IsolatedCredentials: true,
				},
			},
		},
		{
			name: "non-loopback endpoint",
			cfg: ACPConfig{
				ID:           "acp-non-loopback",
				Endpoint:     "https://acp.example.com/rpc",
				Model:        "local-model",
				ClaimedLocal: true,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := NewACPAdapter(tc.cfg)
			if a.LocalityVerified() {
				t.Fatalf("expected LocalityVerified()=false for %s", tc.name)
			}
			if a.Locality() != "authorized_cloud" {
				t.Fatalf("expected locality authorized_cloud, got %s", a.Locality())
			}
			if a.IsolationCaps().ControlledNetwork {
				t.Fatalf("unverified adapter must not claim ControlledNetwork isolation")
			}
			_, err := a.Execute(context.Background(), core.CapabilityRequest{
				RequestID: "req-local-only",
				Operation: "draft_explanation",
				LocalOnly: true,
			}, core.ContextGrant{})
			if !errors.Is(err, ErrUnverifiedLocality) {
				t.Fatalf("expected ErrUnverifiedLocality, got %v", err)
			}
		})
	}

	if got := hits.Load(); got != 0 {
		t.Fatalf("expected zero network requests when local-only is blocked, got %d", got)
	}
}

func TestACPAdapterBudgetAndUploadGuardrails(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cloud := NewACPAdapter(ACPConfig{
		ID:               "acp-paid-cloud",
		Endpoint:         srv.URL,
		Model:            "model:cloud",
		ClaimedLocal:     false,
		CostPerCallCents: 25,
	})

	_, err := cloud.Execute(context.Background(), core.CapabilityRequest{
		Operation:      "general",
		LocalOnly:      false,
		AllowUpload:    false,
		AllowPaidCall:  true,
		BudgetCapCents: 100,
	}, core.ContextGrant{})
	if !errors.Is(err, ErrUploadNotPermitted) {
		t.Fatalf("expected ErrUploadNotPermitted, got %v", err)
	}

	_, err = cloud.Execute(context.Background(), core.CapabilityRequest{
		Operation:      "general",
		LocalOnly:      false,
		AllowUpload:    true,
		AllowPaidCall:  true,
		BudgetCapCents: 10,
	}, core.ContextGrant{})
	if !errors.Is(err, ErrPaidNotPermitted) {
		t.Fatalf("expected ErrPaidNotPermitted, got %v", err)
	}

	if hits.Load() != 0 {
		t.Fatalf("expected zero network requests on guardrail rejection")
	}
}

func TestACPAdapterValidSessionExecution(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		var req acpRPCRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode rpc req: %v", err)
		}
		methods = append(methods, req.Method)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "session/new":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"session_id": "sess-42"},
			})
		case "session/prompt":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"status":           "completed",
					"artifact_title":   "周报草稿",
					"artifact_content": "本周已完成核心指标核对。",
					"observations":     []string{"session=sess-42"},
				},
			})
		default:
			t.Fatalf("unexpected method: %s", req.Method)
		}
	}))
	defer srv.Close()

	a := NewACPAdapter(ACPConfig{
		ID:           "acp-local-ok",
		Endpoint:     srv.URL,
		Model:        "qwen2.5-7b-instruct",
		APIKey:       "test-secret",
		ClaimedLocal: true,
		Isolation: IsolationCaps{
			CleanSession:      true,
			ReadOnlyWorkspace: true,
			ControlledNetwork: true,
		},
	})
	if !a.LocalityVerified() {
		t.Fatalf("expected loopback local model to pass LocalityVerified()")
	}
	if !a.IsolationCaps().ReadOnlyWorkspace || !a.IsolationCaps().ControlledNetwork {
		t.Fatalf("expected declared isolation caps preserved for verified local adapter")
	}

	receipt, err := a.Execute(context.Background(), core.CapabilityRequest{
		RequestID: "req-1",
		TaskID:    "task-1",
		Operation: "weekly_report",
		LocalOnly: true,
		Inputs:    map[string]any{"items": 3},
	}, core.ContextGrant{RunID: "run-1"})
	if err != nil {
		t.Fatalf("execute failed: %v", err)
	}
	if receipt.Status != "completed" || receipt.ArtifactContent != "本周已完成核心指标核对。" || receipt.EngineID != "acp-local-ok" {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	if len(methods) != 2 || methods[0] != "session/new" || methods[1] != "session/prompt" {
		t.Fatalf("expected session/new then session/prompt, got %v", methods)
	}
}

func TestACPAdapterTimeoutReturnsUnknownNonReplayable(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	a := NewACPAdapter(ACPConfig{
		ID:           "acp-timeout",
		Endpoint:     srv.URL,
		Model:        "local-qwen",
		ClaimedLocal: true,
		ProtocolMode: ACPModeExecute,
		Timeout:      60 * time.Millisecond,
	})

	receipt, err := a.Execute(context.Background(), core.CapabilityRequest{
		RequestID: "req-timeout-1",
		TaskID:    "task-timeout",
		Operation: "acp_execute",
		LocalOnly: true,
	}, core.ContextGrant{RunID: "run-to"})
	if !errors.Is(err, ErrACPTimeout) {
		t.Fatalf("expected ErrACPTimeout, got %v", err)
	}
	if receipt.Status != "unknown" {
		t.Fatalf("expected unknown status on timeout, got %s", receipt.Status)
	}
	if len(receipt.CommittedActions) != 1 {
		t.Fatalf("expected 1 recorded unknown action, got %+v", receipt.CommittedActions)
	}
	act := receipt.CommittedActions[0]
	if act.State != core.ActionUnknown || act.Replayable {
		t.Fatalf("expected ActionUnknown with Replayable=false, got %+v", act)
	}
}

func TestACPAdapterCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	a := NewACPAdapter(ACPConfig{
		ID:           "acp-cancel",
		Endpoint:     srv.URL,
		Model:        "local-qwen",
		ClaimedLocal: true,
		ProtocolMode: ACPModeExecute,
		Timeout:      5 * time.Second,
	})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()

	receipt, err := a.Execute(ctx, core.CapabilityRequest{
		RequestID: "req-cancel-1",
		TaskID:    "task-cancel",
		Operation: "acp_execute",
		LocalOnly: true,
	}, core.ContextGrant{RunID: "run-c"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if receipt.Status != "unknown" || len(receipt.CommittedActions) != 1 || receipt.CommittedActions[0].Replayable {
		t.Fatalf("in-flight cancel must return unknown non-replayable receipt, got %+v", receipt)
	}

	// Pre-canceled context must NOT hit the server.
	var hits atomic.Int64
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer srv2.Close()
	a2 := NewACPAdapter(ACPConfig{
		ID:           "acp-precancel",
		Endpoint:     srv2.URL,
		Model:        "local-qwen",
		ClaimedLocal: true,
	})
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	if _, err := a2.Execute(preCtx, core.CapabilityRequest{Operation: "general", LocalOnly: true}, core.ContextGrant{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for pre-canceled ctx, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 requests for pre-canceled context, got %d", hits.Load())
	}
}
