package sect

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
)

func TestHTTPReadOnlyConnectorGuards(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"entitlements":[]}`))
	}))
	defer srv.Close()

	conn := &HTTPReadOnlyConnector{}
	ctx := context.Background()

	// Refuses call when ExplicitlyAuthorized is false.
	if _, err := conn.FetchEntitlements(ctx, ConnectorAuth{
		ExplicitlyAuthorized: false,
		SourceURL:            srv.URL,
	}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("expected ErrNotAuthorized, got %v", err)
	}

	// Refuses call when SourceURL is empty.
	if _, err := conn.FetchEntitlements(ctx, ConnectorAuth{
		ExplicitlyAuthorized: true,
		SourceURL:            "",
	}); !errors.Is(err, ErrMissingSourceURL) {
		t.Fatalf("expected ErrMissingSourceURL, got %v", err)
	}

	// Refuses plain HTTP to non-loopback host.
	if _, err := conn.FetchEntitlements(ctx, ConnectorAuth{
		ExplicitlyAuthorized: true,
		SourceURL:            "http://api.example.com/entitlements",
	}); !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("expected ErrInsecureEndpoint, got %v", err)
	}

	// Refuses spoofed loopback hostname.
	if _, err := conn.FetchEntitlements(ctx, ConnectorAuth{
		ExplicitlyAuthorized: true,
		SourceURL:            "http://127.0.0.1.evil.example/entitlements",
	}); !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("expected ErrInsecureEndpoint for spoofed host, got %v", err)
	}

	// Refuses embedded URL credentials and unsupported schemes.
	if _, err := conn.FetchEntitlements(ctx, ConnectorAuth{
		ExplicitlyAuthorized: true,
		SourceURL:            "https://user:pass@api.example.com/entitlements",
	}); !errors.Is(err, ErrInvalidSourceURL) {
		t.Fatalf("expected ErrInvalidSourceURL for embedded creds, got %v", err)
	}
	if _, err := conn.FetchEntitlements(ctx, ConnectorAuth{
		ExplicitlyAuthorized: true,
		SourceURL:            "file:///etc/passwd",
	}); !errors.Is(err, ErrInvalidSourceURL) {
		t.Fatalf("expected ErrInvalidSourceURL for file scheme, got %v", err)
	}

	if hits.Load() != 0 {
		t.Fatalf("expected zero HTTP requests when guards reject, got %d", hits.Load())
	}
}

func TestHTTPReadOnlyConnectorProvenanceAndUnknownBalance(t *testing.T) {
	fixedNow := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	effective := time.Date(2026, 12, 27, 7, 55, 0, 0, time.UTC)
	exp := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)

	var gotMethod, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-abc-123")
		w.Header().Set("ETag", `"etag-v1"`)
		_, _ = w.Write([]byte(`{
			"effective_at": "` + effective.Format(time.RFC3339) + `",
			"entitlements": [
				{
					"id": "ent-known",
					"provider": "ExampleCloud",
					"product": "Media API",
					"plan_name": "Pro",
					"entry_type": "api",
					"verification_state": "verified_live",
					"billing_entity": "personal",
					"payment_model": "prepaid",
					"prepaid_active": true,
					"quota_pool_id": "pool-1",
					"remaining_units": 450,
					"unit_name": "credits",
					"expires_at": "` + exp.Format(time.RFC3339) + `",
					"evidence_meta": {
						"plan_ref": "inv-2026-12",
						"api_key": "should-never-be-kept"
					}
				},
				{
					"id": "ent-omitted",
					"provider": "ExampleWeb",
					"product": "Studio Web",
					"plan_name": "Plus",
					"entry_type": "web_only",
					"verification_state": "verified_live",
					"billing_entity": "personal",
					"payment_model": "included",
					"quota_pool_id": "pool-2",
					"unit_name": "points"
				},
				{
					"id": "ent-zero",
					"provider": "ExampleCloud",
					"product": "Zero API",
					"plan_name": "Free",
					"entry_type": "api",
					"billing_entity": "personal",
					"payment_model": "included",
					"quota_pool_id": "pool-3",
					"remaining_units": 0,
					"unit_name": "credits"
				}
			]
		}`))
	}))
	defer srv.Close()

	conn := &HTTPReadOnlyConnector{
		Now: func() time.Time { return fixedNow },
	}
	res, err := conn.FetchEntitlements(context.Background(), ConnectorAuth{
		ExplicitlyAuthorized: true,
		SourceURL:            srv.URL + "/v1/entitlements?token=query-secret",
		BearerToken:          "super-secret-bearer",
	})
	if err != nil {
		t.Fatalf("FetchEntitlements failed: %v", err)
	}
	if gotMethod != http.MethodGet {
		t.Fatalf("expected GET method, got %s", gotMethod)
	}
	if gotAuth != "Bearer super-secret-bearer" {
		t.Fatalf("expected bearer header to be forwarded, got %q", gotAuth)
	}

	// Query secret and bearer token must never leak into Source or EvidenceMeta.
	if strings.Contains(res.Source, "query-secret") || strings.Contains(res.Source, "super-secret") {
		t.Fatalf("secret leaked into res.Source: %q", res.Source)
	}
	resJSON, _ := json.Marshal(res)
	if strings.Contains(string(resJSON), "query-secret") || strings.Contains(string(resJSON), "super-secret") || strings.Contains(string(resJSON), "should-never-be-kept") {
		t.Fatalf("secret leaked into ConnectorResult JSON: %s", string(resJSON))
	}

	if !res.FetchedAt.Equal(fixedNow) {
		t.Fatalf("FetchedAt=%v, want %v", res.FetchedAt, fixedNow)
	}
	if !res.EffectiveAt.Equal(effective) {
		t.Fatalf("EffectiveAt=%v, want %v", res.EffectiveAt, effective)
	}
	if len(res.RawSHA256) != 64 {
		t.Fatalf("expected 64-char sha256, got %q", res.RawSHA256)
	}
	if len(res.Entitlements) != 3 {
		t.Fatalf("expected 3 entitlements, got %d", len(res.Entitlements))
	}

	// Entry 0: known balance preserved with full provenance.
	known := res.Entitlements[0]
	if known.RemainingUnits == nil || *known.RemainingUnits != 450 {
		t.Fatalf("expected remaining_units=450, got %v", known.RemainingUnits)
	}
	if known.Source == "" || known.FetchedAt == nil || !known.FetchedAt.Equal(fixedNow) || known.EffectiveAt == nil || !known.EffectiveAt.Equal(effective) {
		t.Fatalf("missing provenance fields on known entry: %+v", known)
	}
	if known.EvidenceMeta["request_id"] != "req-abc-123" || known.EvidenceMeta["plan_ref"] != "inv-2026-12" || known.EvidenceMeta["balance_present"] != "true" {
		t.Fatalf("unexpected evidence_meta: %+v", known.EvidenceMeta)
	}

	// Entry 1: omitted balance MUST remain nil and downgrade from verified_live to unknown.
	omitted := res.Entitlements[1]
	if omitted.RemainingUnits != nil {
		t.Fatalf("omitted remaining_units must stay nil, got %d", *omitted.RemainingUnits)
	}
	if omitted.VerificationState != VerifyUnknown {
		t.Fatalf("omitted balance must not remain verified_live, got %s", omitted.VerificationState)
	}
	if omitted.EvidenceMeta["balance_present"] != "false" {
		t.Fatalf("expected balance_present=false, got %q", omitted.EvidenceMeta["balance_present"])
	}

	// Entry 2: explicit zero is distinct from unknown nil.
	zero := res.Entitlements[2]
	if zero.RemainingUnits == nil || *zero.RemainingUnits != 0 {
		t.Fatalf("explicit remaining_units=0 must be preserved as non-nil 0, got %v", zero.RemainingUnits)
	}
}

func TestHTTPReadOnlyConnectorTLSAndAuthErrors(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/unauth" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"entitlements":[]}`))
	}))
	defer srv.Close()

	conn := &HTTPReadOnlyConnector{Client: srv.Client()}
	if _, err := conn.FetchEntitlements(context.Background(), ConnectorAuth{
		ExplicitlyAuthorized: true,
		SourceURL:            srv.URL + "/ok",
	}); err != nil {
		t.Fatalf("TLS fetch failed: %v", err)
	}

	if _, err := conn.FetchEntitlements(context.Background(), ConnectorAuth{
		ExplicitlyAuthorized: true,
		SourceURL:            srv.URL + "/unauth",
	}); !errors.Is(err, ErrConnectorAuth) {
		t.Fatalf("expected ErrConnectorAuth, got %v", err)
	}
}

func TestFindExpiringQuotas(t *testing.T) {
	now := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	expSoon := now.Add(48 * time.Hour)
	expSooner := now.Add(12 * time.Hour)
	expLater := now.Add(10 * 24 * time.Hour)
	expPast := now.Add(-1 * time.Hour)

	ents := []Entitlement{
		{
			ID:             "soon-known",
			Provider:       "P1",
			Product:        "Prod1",
			QuotaPoolID:    "pool-1",
			RemainingUnits: int64Ptr(300),
			UnitName:       "credits",
			ExpiresAt:      &expSoon,
		},
		{
			ID:             "sooner-unknown",
			Provider:       "P2",
			Product:        "Prod2",
			QuotaPoolID:    "pool-2",
			RemainingUnits: nil,
			UnitName:       "points",
			ExpiresAt:      &expSooner,
		},
		{
			ID:             "soon-zero",
			Provider:       "P3",
			Product:        "Prod3",
			QuotaPoolID:    "pool-3",
			RemainingUnits: int64Ptr(0),
			ExpiresAt:      &expSoon,
		},
		{
			ID:             "later",
			Provider:       "P4",
			Product:        "Prod4",
			QuotaPoolID:    "pool-4",
			RemainingUnits: int64Ptr(100),
			ExpiresAt:      &expLater,
		},
		{
			ID:             "already-expired",
			Provider:       "P5",
			Product:        "Prod5",
			QuotaPoolID:    "pool-5",
			RemainingUnits: int64Ptr(100),
			ExpiresAt:      &expPast,
		},
		{
			ID:             "no-expiry",
			Provider:       "P6",
			Product:        "Prod6",
			QuotaPoolID:    "pool-6",
			RemainingUnits: int64Ptr(100),
			ExpiresAt:      nil,
		},
	}

	got := FindExpiringQuotas(ents, now, 72*time.Hour)
	if len(got) != 2 {
		t.Fatalf("expected 2 reminders, got %d: %+v", len(got), got)
	}
	if got[0].EntitlementID != "sooner-unknown" || got[1].EntitlementID != "soon-known" {
		t.Fatalf("expected sorted by expiry ascending, got %s then %s", got[0].EntitlementID, got[1].EntitlementID)
	}
	for _, r := range got {
		if !r.NeverAutoConsume {
			t.Fatalf("reminder %s must have NeverAutoConsume=true", r.EntitlementID)
		}
		if !strings.Contains(r.Message, "不会自动消耗") {
			t.Fatalf("reminder %s message must state it never auto-consumes: %q", r.EntitlementID, r.Message)
		}
	}
	if got[0].RemainingUnits != nil || !strings.Contains(got[0].Message, "未知") {
		t.Fatalf("unknown-balance reminder must stay honest: %+v", got[0])
	}
	if got[1].RemainingUnits == nil || *got[1].RemainingUnits != 300 || !strings.Contains(got[1].Message, "300 credits") {
		t.Fatalf("known-balance reminder unexpected: %+v", got[1])
	}
}
