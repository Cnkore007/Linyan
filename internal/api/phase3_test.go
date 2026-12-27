package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/sect"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

func newTestServer(t *testing.T) (*Server, *httptest.Server, *store.Store, *sect.Ledger) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	mem := memory.New(st)
	ranker := learning.New(st)
	sk := skills.NewRegistry(st, ranker)
	if err := sk.SeedBuiltins(context.Background()); err != nil {
		t.Fatal(err)
	}
	sec := sect.NewLedger(st)
	gov := governor.New(governor.DefaultConfig())
	router := routing.NewRouter(gov, ranker, runtime.NewLocalDeterministicAdapter("local-deterministic"))
	sched := scheduler.New(st, mem, sk, ranker, sec, gov, router)
	srv := NewServer(st, mem, sk, ranker, sec, gov, sched, t.TempDir(), "")
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts, st, sec
}

func TestPhase3RemoteAuthEnforcement(t *testing.T) {
	srv, ts, _, _ := newTestServer(t)
	srv.SetAuthConfig(AuthConfig{AllowRemote: true, PairingCode: "pair-m3-test"})

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/policy/history?scope=project:qinghe", ""},
		{http.MethodPost, "/api/policy/rollback", `{"scope":"project:qinghe","target_version":1}`},
		{http.MethodGet, "/api/sect/expiring", ""},
		{http.MethodGet, "/api/governor/native", ""},
		{http.MethodGet, "/api/device/baseline", ""},
		{http.MethodPost, "/api/device/local-llm/probe", `{"runtime":"ollama","endpoint":"http://127.0.0.1:11434"}`},
	}

	for _, tc := range cases {
		var rd *bytes.Reader
		if tc.body != "" {
			rd = bytes.NewReader([]byte(tc.body))
		} else {
			rd = bytes.NewReader(nil)
		}
		req, err := http.NewRequest(tc.method, ts.URL+tc.path, rd)
		if err != nil {
			t.Fatal(err)
		}
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", tc.method, tc.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s expected 401 without bearer token, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}
}

func TestPhase3PolicyHistoryAndRollback(t *testing.T) {
	_, ts, st, _ := newTestServer(t)
	ctx := context.Background()

	// Empty history returns JSON array [] rather than null.
	resp, err := http.Get(ts.URL + "/api/policy/history")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for empty history, got %d", resp.StatusCode)
	}
	var raw bytes.Buffer
	_, _ = raw.ReadFrom(resp.Body)
	_ = resp.Body.Close()
	if got := bytes.TrimSpace(raw.Bytes()); string(got) != "[]" {
		t.Fatalf("expected [] for empty history, got %s", got)
	}

	// Record two versions.
	if err := policy.EnsureHistorySchema(ctx, st.DB()); err != nil {
		t.Fatal(err)
	}
	v1, err := policy.RecordPolicyVersion(ctx, st.DB(), core.Policy{
		ID:             "pol-qinghe",
		Scope:          "project:qinghe",
		AllowUpload:    false,
		AllowPaidCall:  false,
		LocalOnly:      true,
		BudgetCapCents: 0,
	}, "user", "initial strict")
	if err != nil {
		t.Fatal(err)
	}
	_, err = policy.RecordPolicyVersion(ctx, st.DB(), core.Policy{
		ID:             "pol-qinghe",
		Scope:          "project:qinghe",
		AllowUpload:    true,
		AllowPaidCall:  false,
		LocalOnly:      false,
		BudgetCapCents: 500,
	}, "user", "temporary relaxation")
	if err != nil {
		t.Fatal(err)
	}

	// Invalid rollback input returns 400.
	resp, err = http.Post(ts.URL+"/api/policy/rollback", "application/json", bytes.NewBufferString(`{"scope":"project:qinghe","target_version":0}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid target_version, got %d", resp.StatusCode)
	}

	// Missing target version returns 400.
	resp, err = http.Post(ts.URL+"/api/policy/rollback", "application/json", bytes.NewBufferString(`{"scope":"project:qinghe","target_version":99}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing target_version, got %d", resp.StatusCode)
	}

	// Valid rollback appends v3 and preserves v1 & v2.
	resp, err = http.Post(ts.URL+"/api/policy/rollback", "application/json", bytes.NewBufferString(`{"scope":"project:qinghe","target_version":1,"reason":"restore local-only"}`))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on rollback, got %d", resp.StatusCode)
	}
	var rb struct {
		Policy core.Policy               `json:"policy"`
		Entry  policy.PolicyHistoryEntry `json:"entry"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rb); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	if rb.Entry.Version != 3 || rb.Entry.Actor != "user" || rb.Entry.RollbackFromVersion == nil || *rb.Entry.RollbackFromVersion != v1.Version {
		t.Fatalf("unexpected rollback entry: %+v", rb.Entry)
	}
	if !rb.Policy.LocalOnly || rb.Policy.AllowUpload || rb.Policy.BudgetCapCents != 0 {
		t.Fatalf("rollback did not restore v1 fields: %+v", rb.Policy)
	}

	// History still has all 3 immutable entries.
	resp, err = http.Get(ts.URL + "/api/policy/history?scope=project:qinghe")
	if err != nil {
		t.Fatal(err)
	}
	var hist []policy.PolicyHistoryEntry
	if err := json.NewDecoder(resp.Body).Decode(&hist); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(hist) != 3 {
		t.Fatalf("expected 3 immutable history entries, got %d", len(hist))
	}

	// Live policy store synced to v3.
	pols, err := st.ListPolicies(ctx, "project:qinghe")
	if err != nil || len(pols) != 1 || pols[0].Version != 3 || !pols[0].LocalOnly {
		t.Fatalf("expected live policy synced to v3, got %+v err=%v", pols, err)
	}
}

func TestPhase3SectExpiring(t *testing.T) {
	_, ts, _, sec := newTestServer(t)
	ctx := context.Background()

	// Empty returns [].
	resp, err := http.Get(ts.URL + "/api/sect/expiring")
	if err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	_, _ = raw.ReadFrom(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(bytes.TrimSpace(raw.Bytes())) != "[]" {
		t.Fatalf("expected 200 and [], got %d %s", resp.StatusCode, raw.String())
	}

	// Invalid within_hours returns 400.
	resp, err = http.Get(ts.URL + "/api/sect/expiring?within_hours=0")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for within_hours=0, got %d", resp.StatusCode)
	}

	expSoon := time.Now().UTC().Add(48 * time.Hour)
	expLater := time.Now().UTC().Add(30 * 24 * time.Hour)
	remUnits := int64(250)
	if err := sec.UpsertEntitlement(ctx, sect.Entitlement{
		ID:                "ent-soon",
		Provider:          "provider-a",
		Product:           "plan-a",
		EntryType:         sect.EntryAPI,
		VerificationState: sect.VerifyVerifiedLive,
		BillingEntity:     "personal",
		PaymentModel:      "prepaid",
		PrepaidActive:     true,
		QuotaPoolID:       "pool-soon",
		RemainingUnits:    &remUnits,
		UnitName:          "credits",
		ExpiresAt:         &expSoon,
	}); err != nil {
		t.Fatal(err)
	}
	if err := sec.UpsertEntitlement(ctx, sect.Entitlement{
		ID:                "ent-later",
		Provider:          "provider-b",
		Product:           "plan-b",
		EntryType:         sect.EntryAPI,
		VerificationState: sect.VerifyVerifiedLive,
		BillingEntity:     "personal",
		PaymentModel:      "prepaid",
		PrepaidActive:     true,
		QuotaPoolID:       "pool-later",
		RemainingUnits:    &remUnits,
		UnitName:          "credits",
		ExpiresAt:         &expLater,
	}); err != nil {
		t.Fatal(err)
	}

	resp, err = http.Get(ts.URL + "/api/sect/expiring?within_hours=168")
	if err != nil {
		t.Fatal(err)
	}
	var reminders []sect.ExpiringQuotaReminder
	if err := json.NewDecoder(resp.Body).Decode(&reminders); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(reminders) != 1 || reminders[0].EntitlementID != "ent-soon" {
		t.Fatalf("expected only ent-soon reminder, got %+v", reminders)
	}
	if !reminders[0].NeverAutoConsume {
		t.Fatalf("expected never_auto_consume=true, got %+v", reminders[0])
	}
}

func TestPhase3GovernorNativeAndDeviceBaseline(t *testing.T) {
	_, ts, _, _ := newTestServer(t)

	resp, err := http.Get(ts.URL + "/api/governor/native")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for governor/native, got %d", resp.StatusCode)
	}
	var sig governor.NativeSignals
	if err := json.NewDecoder(resp.Body).Decode(&sig); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if sig.Thermal == "" || sig.Source == "" || sig.ObservedAt.IsZero() {
		t.Fatalf("expected populated NativeSignals, got %+v", sig)
	}

	resp, err = http.Get(ts.URL + "/api/device/baseline")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for device/baseline, got %d", resp.StatusCode)
	}
	var mat device.BaselineMatrix
	if err := json.NewDecoder(resp.Body).Decode(&mat); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if mat.ContainsFabricatedMetrics {
		t.Fatalf("baseline matrix must never contain fabricated metrics")
	}
	if len(mat.Rows) != 3 {
		t.Fatalf("expected 3 baseline rows (8GB/16GB/24GB+), got %d", len(mat.Rows))
	}
	for _, row := range mat.Rows {
		if row.FrameDropRate.Status != device.MetricRealDevicePending || row.FrameDropRate.Value != nil {
			t.Fatalf("expected frame_drop_rate real_device_pending with nil value, got %+v", row.FrameDropRate)
		}
		if row.InputLatencyP95Ms.Status != device.MetricRealDevicePending || row.InputLatencyP95Ms.Value != nil {
			t.Fatalf("expected input_latency_p95_ms real_device_pending with nil value, got %+v", row.InputLatencyP95Ms)
		}
	}
}

func TestPhase3LocalLLMProbe(t *testing.T) {
	_, ts, _, _ := newTestServer(t)

	// Missing runtime or endpoint returns 400.
	for _, body := range []string{`{"runtime":"","endpoint":"http://127.0.0.1:11434"}`, `{"runtime":"ollama","endpoint":""}`} {
		resp, err := http.Post(ts.URL+"/api/device/local-llm/probe", "application/json", bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", body, resp.StatusCode)
		}
	}

	// Non-loopback URL returns 200 with rejected_non_local.
	resp, err := http.Post(ts.URL+"/api/device/local-llm/probe", "application/json",
		bytes.NewBufferString(`{"runtime":"ollama","endpoint":"http://example.com:11434"}`))
	if err != nil {
		t.Fatal(err)
	}
	var nonLocal device.LocalRuntimeProbe
	if err := json.NewDecoder(resp.Body).Decode(&nonLocal); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || nonLocal.Status != device.RuntimeStatusRejectedNonLocal || nonLocal.LocalityVerified {
		t.Fatalf("expected rejected_non_local for remote URL, got code=%d %+v", resp.StatusCode, nonLocal)
	}

	// Cloud model on loopback rejected.
	resp, err = http.Post(ts.URL+"/api/device/local-llm/probe", "application/json",
		bytes.NewBufferString(`{"runtime":"ollama","endpoint":"http://127.0.0.1:11434","model":"llama3:cloud"}`))
	if err != nil {
		t.Fatal(err)
	}
	var cloudModel device.LocalRuntimeProbe
	if err := json.NewDecoder(resp.Body).Decode(&cloudModel); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || cloudModel.Status != device.RuntimeStatusRejectedNonLocal || cloudModel.LocalityVerified {
		t.Fatalf("expected rejected_non_local for :cloud model, got code=%d %+v", resp.StatusCode, cloudModel)
	}

	// Fake local Ollama endpoint returns available with locality_verified=true.
	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"name":"qwen2.5:3b"}]}`))
	}))
	defer fakeOllama.Close()

	payload, _ := json.Marshal(map[string]string{
		"runtime":  "ollama",
		"endpoint": fakeOllama.URL,
	})
	resp, err = http.Post(ts.URL+"/api/device/local-llm/probe", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	var okProbe device.LocalRuntimeProbe
	if err := json.NewDecoder(resp.Body).Decode(&okProbe); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || okProbe.Status != device.RuntimeStatusAvailable || !okProbe.LocalityVerified || okProbe.Model != "qwen2.5:3b" {
		t.Fatalf("expected available local probe, got code=%d %+v", resp.StatusCode, okProbe)
	}
}

func TestPhase3PolicyUpsertSectSyncMCPSyncAndClusterMount(t *testing.T) {
	srv, ts, st, sec := newTestServer(t)
	ctx := context.Background()

	// 1. POST /api/policy -> GET /api/policy/history -> POST /api/policy/rollback
	p1, _ := json.Marshal(map[string]any{
		"policy": map[string]any{
			"id":               "pol-wire",
			"scope":            "project:wire",
			"allow_upload":     false,
			"allow_paid_call":  false,
			"local_only":       true,
			"budget_cap_cents": 0,
		},
		"reason": "initial baseline",
	})
	resp, err := http.Post(ts.URL+"/api/policy", "application/json", bytes.NewReader(p1))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/policy v1 failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	p2, _ := json.Marshal(map[string]any{
		"policy": map[string]any{
			"id":               "pol-wire",
			"scope":            "project:wire",
			"allow_upload":     true,
			"allow_paid_call":  false,
			"local_only":       false,
			"budget_cap_cents": 500,
		},
		"reason": "temp change",
	})
	resp, err = http.Post(ts.URL+"/api/policy", "application/json", bytes.NewReader(p2))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/policy v2 failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	rb, _ := json.Marshal(map[string]any{
		"scope":          "project:wire",
		"target_version": 1,
		"reason":         "restore strict baseline",
	})
	resp, err = http.Post(ts.URL+"/api/policy/rollback", "application/json", bytes.NewReader(rb))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/policy/rollback failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	hist, err := policy.ListPolicyHistory(ctx, st.DB(), "project:wire")
	if err != nil || len(hist) != 3 || !hist[2].Policy.LocalOnly {
		t.Fatalf("expected 3 immutable history entries with v3 rolled back to LocalOnly=true, got %+v err=%v", hist, err)
	}

	// 2. POST /api/sect/sync rejects unauthorized, succeeds on authorized loopback & persists provenance.
	resp, err = http.Post(ts.URL+"/api/sect/sync", "application/json",
		bytes.NewBufferString(`{"explicitly_authorized":false,"source_url":"http://127.0.0.1:9999/ent"}`))
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when explicitly_authorized=false, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	fakeSect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"source":"official-mock",
			"effective_at":"2026-12-27T00:00:00Z",
			"entitlements":[{
				"id":"synced-ent-1",
				"provider":"MockCloud",
				"product":"Credits",
				"plan_name":"Pro",
				"entry_type":"api",
				"verification_state":"verified_live",
				"billing_entity":"personal",
				"payment_model":"prepaid",
				"prepaid_active":true,
				"quota_pool_id":"pool-synced",
				"remaining_units":null,
				"unit_name":"cents",
				"evidence_meta":{"tier":"pro"}
			}]
		}`))
	}))
	defer fakeSect.Close()

	syncBody, _ := json.Marshal(map[string]any{
		"explicitly_authorized": true,
		"source_url":            fakeSect.URL,
		"source_name":           "official-mock",
	})
	resp, err = http.Post(ts.URL+"/api/sect/sync", "application/json", bytes.NewReader(syncBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on authorized sect sync, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	ents, err := sec.ListEntitlements(ctx)
	if err != nil || len(ents) != 1 {
		t.Fatalf("expected 1 persisted entitlement, got %+v err=%v", ents, err)
	}
	if ents[0].Source != "official-mock" || ents[0].RemainingUnits != nil || ents[0].EvidenceMeta["tier"] != "pro" {
		t.Fatalf("expected provenance persisted and nil balance preserved, got %+v", ents[0])
	}

	// 3. POST /api/mcp/sync rejects untrusted, succeeds on trusted Streamable HTTP tools/list.
	resp, err = http.Post(ts.URL+"/api/mcp/sync", "application/json",
		bytes.NewBufferString(`{"server_id":"bad","endpoint":"http://127.0.0.1:9999","trusted":false}`))
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted MCP sync, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	fakeMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"echo_ro","description":"read only echo","read_only":true,"inputSchema":{"type":"object"}}]}}`))
	}))
	defer fakeMCP.Close()

	mcpBody, _ := json.Marshal(map[string]any{
		"server_id": "mock-mcp",
		"endpoint":  fakeMCP.URL,
		"trusted":   true,
	})
	resp, err = http.Post(ts.URL+"/api/mcp/sync", "application/json", bytes.NewReader(mcpBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on trusted MCP sync, got %v err=%v", resp, err)
	}
	var mcpRes struct {
		Count int `json:"count"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&mcpRes)
	_ = resp.Body.Close()
	if mcpRes.Count != 1 {
		t.Fatalf("expected 1 synced MCP tool, got %d", mcpRes.Count)
	}

	// 4. Mounted ClusterLeaseHandler enforces Bearer token and epoch fencing.
	srv.SetClusterHandler(scheduler.NewClusterLeaseHandler(srv.sched.MultiNode(), "ly_cluster_test_token"))
	reqNoAuth, _ := http.NewRequest(http.MethodPost, ts.URL+"/cluster/leases/acquire",
		bytes.NewBufferString(`{"task_id":"t1","node_id":"n1","epoch":2}`))
	resp, err = http.DefaultClient.Do(reqNoAuth)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without cluster token, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	reqOK, _ := http.NewRequest(http.MethodPost, ts.URL+"/cluster/leases/acquire",
		bytes.NewBufferString(`{"task_id":"t1","node_id":"n1","epoch":2}`))
	reqOK.Header.Set("Authorization", "Bearer ly_cluster_test_token")
	resp, err = http.DefaultClient.Do(reqOK)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid cluster token, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	reqStale, _ := http.NewRequest(http.MethodPost, ts.URL+"/cluster/leases/acquire",
		bytes.NewBufferString(`{"task_id":"t1","node_id":"n1","epoch":1}`))
	reqStale.Header.Set("Authorization", "Bearer ly_cluster_test_token")
	resp, err = http.DefaultClient.Do(reqStale)
	if err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on stale epoch, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// 5. POST /api/device/fluency updates only measured tier in GET /api/device/baseline.
	flPayload, _ := json.Marshal(map[string]any{
		"id":                     "fl-api-16",
		"tier":                   "16GB",
		"os":                     "darwin",
		"arch":                   "arm64",
		"cpu_model":              "Apple M4",
		"total_mem_mib":          16384,
		"mode":                   "governor_yielding",
		"frame_drop_rate_pct":    0.3,
		"frame_drop_delta_pct":   0.1,
		"input_latency_p95_ms":   15.2,
		"input_latency_delta_ms": 2.4,
		"audio_underruns":        0,
		"starvation_detected":    false,
		"passed_targets":         true,
	})
	resp, err = http.Post(ts.URL+"/api/device/fluency", "application/json", bytes.NewReader(flPayload))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/device/fluency failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	resp, err = http.Get(ts.URL + "/api/device/baseline")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/device/baseline failed: resp=%v err=%v", resp, err)
	}
	var matrix device.BaselineMatrix
	_ = json.NewDecoder(resp.Body).Decode(&matrix)
	_ = resp.Body.Close()
	for _, row := range matrix.Rows {
		if row.Tier == "16GB" {
			if row.FrameDropRate.Status != device.MetricMeasured || row.FrameDropRate.Value == nil || *row.FrameDropRate.Value != 0.3 {
				t.Fatalf("expected 16GB measured=0.3, got %+v", row.FrameDropRate)
			}
		} else if row.FrameDropRate.Status != device.MetricRealDevicePending || row.FrameDropRate.Value != nil {
			t.Fatalf("expected %s still real_device_pending, got %+v", row.Tier, row.FrameDropRate)
		}
	}
}
