package sect

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/store"
)

func int64Ptr(v int64) *int64 { return &v }

func TestSectDegradationAndBillingEntityGuard(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ledger := NewLedger(st)
	ctx := context.Background()
	now := time.Now().UTC()

	// Web-only Flow entitlement + unknown-balance inferred API credit.
	_ = ledger.UpsertEntitlement(ctx, Entitlement{
		ID:                "flow-web",
		Provider:          "Google",
		Product:           "Flow 网页创作",
		PlanName:          "Google AI Pro",
		EntryType:         EntryWebOnly,
		VerificationState: VerifyUserConfirmed,
		BillingEntity:     "personal",
		PaymentModel:      "included",
		QuotaPoolID:       "pool-flow",
		RemainingUnits:    nil, // Unknown balance
		UnitName:          "points",
		EvidenceAt:        now,
	})
	_ = ledger.UpsertEntitlement(ctx, Entitlement{
		ID:                "dev-credit",
		Provider:          "Google",
		Product:           "Developer Cloud 抵扣",
		PlanName:          "Pro $10 Credit",
		EntryType:         EntryAPI,
		VerificationState: VerifyPlanInferred,
		BillingEntity:     "personal",
		PaymentModel:      "prepaid",
		PrepaidActive:     false,
		QuotaPoolID:       "pool-dev",
		RemainingUnits:    nil,
		UnitName:          "cents",
		EvidenceAt:        now,
	})

	dec, err := ledger.EvaluateRoute(ctx, RouteRequest{
		BillingEntity:    "personal",
		AllowUpload:      true,
		BudgetCapCents:   0,
		RequireZeroSpend: true,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Mode != "manual_handoff" {
		t.Fatalf("expected graceful degradation to manual_handoff, got %+v", dec)
	}
	if len(dec.MissingItems) == 0 {
		t.Fatalf("expected missing items listing unverified credit")
	}

	// Company task must NOT charge personal credit even if verified live.
	_ = ledger.UpsertEntitlement(ctx, Entitlement{
		ID:                "dev-credit",
		Provider:          "Google",
		Product:           "Developer Cloud 抵扣",
		PlanName:          "Pro $10 Credit",
		EntryType:         EntryAPI,
		VerificationState: VerifyVerifiedLive,
		BillingEntity:     "personal",
		PaymentModel:      "postpaid",
		QuotaPoolID:       "pool-dev",
		RemainingUnits:    int64Ptr(1000),
		UnitName:          "cents",
		EvidenceAt:        now,
	})
	decCo, err := ledger.EvaluateRoute(ctx, RouteRequest{
		BillingEntity:    "company",
		AllowUpload:      true,
		BudgetCapCents:   0,
		EstimatedUnits:   200,
		RequireZeroSpend: true,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if decCo.Mode == "authorized_cloud" {
		t.Fatalf("company task must never silently use personal billing entity credit: %+v", decCo)
	}
}

func TestAtomicConcurrentQuotaReservation(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ledger := NewLedger(st)
	ctx := context.Background()

	_ = ledger.UpsertEntitlement(ctx, Entitlement{
		ID:                "api-pool",
		Provider:          "TestProvider",
		Product:           "Video API",
		PlanName:          "Test",
		EntryType:         EntryAPI,
		VerificationState: VerifyVerifiedLive,
		BillingEntity:     "personal",
		PaymentModel:      "included",
		QuotaPoolID:       "pool-race",
		RemainingUnits:    int64Ptr(100),
		UnitName:          "credits",
		EvidenceAt:        time.Now().UTC(),
	})

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs <- ledger.ReserveQuota(ctx, "pool-race", "act-"+string(rune('a'+idx)), 70)
		}(i)
	}
	wg.Wait()
	close(errs)

	successes := 0
	insufficients := 0
	for e := range errs {
		if e == nil {
			successes++
		} else if errors.Is(e, ErrInsufficientQuota) {
			insufficients++
		} else {
			t.Fatalf("unexpected error: %v", e)
		}
	}
	if successes != 1 || insufficients != 1 {
		t.Fatalf("expected exactly 1 success and 1 insufficient, got %d / %d", successes, insufficients)
	}
}

func TestEntitlementProvenancePersistenceAndMigration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "sect-prov.sqlite")

	// 1. Simulate a pre-M3 16-column entitlements table without provenance columns.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	rawDB.SetMaxOpenConns(1)
	if _, err := rawDB.Exec(`
		CREATE TABLE entitlements (
			id TEXT PRIMARY KEY,
			provider TEXT NOT NULL,
			product TEXT NOT NULL,
			plan_name TEXT NOT NULL,
			entry_type TEXT NOT NULL,
			verification_state TEXT NOT NULL,
			billing_entity TEXT NOT NULL,
			payment_model TEXT NOT NULL,
			prepaid_active INTEGER NOT NULL DEFAULT 0,
			quota_pool_id TEXT NOT NULL,
			remaining_units INTEGER,
			unit_name TEXT NOT NULL DEFAULT '',
			expires_at TEXT,
			evidence_at TEXT NOT NULL,
			notes TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		);`); err != nil {
		_ = rawDB.Close()
		t.Fatal(err)
	}
	if _, err := rawDB.Exec(`
		INSERT INTO entitlements(id, provider, product, plan_name, entry_type, verification_state,
			billing_entity, payment_model, prepaid_active, quota_pool_id, remaining_units, unit_name,
			evidence_at, notes, updated_at)
		VALUES ('legacy-1', 'Google', 'Flow', 'Pro', 'web_only', 'user_confirmed',
			'personal', 'included', 0, 'pool-legacy', NULL, 'points',
			'2026-12-01T00:00:00Z', 'pre-m3', '2026-12-01T00:00:00Z')`); err != nil {
		_ = rawDB.Close()
		t.Fatal(err)
	}
	_ = rawDB.Close()

	// 2. Open via store.Open and confirm automatic migration succeeds cleanly.
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open migration failed: %v", err)
	}
	ledger := NewLedger(st)
	fetched := time.Date(2026, 12, 27, 6, 0, 0, 0, time.UTC)
	effective := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	if err := ledger.UpsertEntitlement(ctx, Entitlement{
		ID:                "prov-1",
		Provider:          "Official",
		Product:           "Cloud Credit",
		PlanName:          "Dev",
		EntryType:         EntryAPI,
		VerificationState: VerifyUnknown,
		BillingEntity:     "personal",
		PaymentModel:      "prepaid",
		QuotaPoolID:       "pool-prov",
		RemainingUnits:    nil,
		UnitName:          "cents",
		EvidenceAt:        fetched,
		Source:            "https://example.invalid/entitlements",
		FetchedAt:         &fetched,
		EffectiveAt:       &effective,
		EvidenceMeta:      map[string]string{"plan": "dev", "sha256": "abc"},
	}); err != nil {
		_ = st.Close()
		t.Fatalf("upsert provenance entitlement: %v", err)
	}
	_ = st.Close()

	// 3. Reopen and verify all provenance fields round-trip identically and nil balance remains nil.
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer st2.Close()
	ents, err := NewLedger(st2).ListEntitlements(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 2 {
		t.Fatalf("expected 2 entitlements after migration, got %d", len(ents))
	}
	var got *Entitlement
	for i := range ents {
		if ents[i].ID == "prov-1" {
			got = &ents[i]
		}
	}
	if got == nil {
		t.Fatalf("prov-1 not found after reopen")
	}
	if got.RemainingUnits != nil {
		t.Fatalf("expected nil RemainingUnits, got %v", *got.RemainingUnits)
	}
	if got.Source != "https://example.invalid/entitlements" {
		t.Fatalf("unexpected source: %q", got.Source)
	}
	if got.FetchedAt == nil || !got.FetchedAt.Equal(fetched) {
		t.Fatalf("unexpected fetched_at: %v", got.FetchedAt)
	}
	if got.EffectiveAt == nil || !got.EffectiveAt.Equal(effective) {
		t.Fatalf("unexpected effective_at: %v", got.EffectiveAt)
	}
	if got.EvidenceMeta["plan"] != "dev" || got.EvidenceMeta["sha256"] != "abc" {
		t.Fatalf("unexpected evidence_meta: %+v", got.EvidenceMeta)
	}
}
