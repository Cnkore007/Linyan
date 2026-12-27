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
