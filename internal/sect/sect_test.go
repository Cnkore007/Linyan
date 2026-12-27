package sect

import (
	"context"
	"errors"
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
