package governor

import (
	"testing"
	"time"
)

func TestGovernorMediaProtectionReserveAndControlAlwaysAdmitted(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	g := New(Config{
		TotalMemMiB:          16384,
		ForegroundReserveMiB: 4096,
		IdleHysteresis:       60 * time.Second,
		ResourceStableWindow: 30 * time.Second,
		MaxHeavyConcurrency:  2,
	})
	g.SetClock(func() time.Time { return now })

	// Movie with no input must block heavy tasks, keep control tasks responsive.
	g.UpdateSignals(Signals{
		Activities:   []Activity{ActivityMovie},
		FreeMemMiB:   11264, // 11 GiB
		OnACPower:    true,
		Thermal:      ThermalNominal,
		NoInputSince: now.Add(-5 * time.Minute),
		StableSince:  now.Add(-5 * time.Minute),
	})
	if dec := g.TryAdmit("heavy-1", 2048, WorkHeavy); dec.Admitted {
		t.Fatalf("heavy task must be blocked during movie playback")
	}
	if dec := g.TryAdmit("ctrl-1", 0, WorkControl); !dec.Admitted {
		t.Fatalf("control task must always be admitted")
	}

	// Music + feed takes strictest combined protection (no heavy, no burst download).
	g.UpdateSignals(Signals{
		Activities:   []Activity{ActivityMusic, ActivityFeed},
		FreeMemMiB:   10240,
		OnACPower:    true,
		Thermal:      ThermalNominal,
		NoInputSince: now.Add(-5 * time.Minute),
		StableSince:  now.Add(-5 * time.Minute),
	})
	st := g.Status()
	if st.HeavyAllowed || st.BurstDownloadAllowed || !st.LightAllowed {
		t.Fatalf("expected combined music+feed protection, got %+v", st)
	}

	// Atomic reserve calculation: 7 GiB free - 4 GiB foreground - 1 GiB in-flight = 2 GiB available.
	g.UpdateSignals(Signals{
		Activities:   []Activity{ActivityIdleStable},
		FreeMemMiB:   7168,
		OnACPower:    true,
		Thermal:      ThermalNominal,
		NoInputSince: now.Add(-2 * time.Minute),
		StableSince:  now.Add(-2 * time.Minute),
	})
	if dec := g.TryAdmit("inflight-1", 1024, WorkLight); !dec.Admitted {
		t.Fatalf("expected 1 GiB reservation admitted, got %+v", dec)
	}
	if dec := g.TryAdmit("heavy-big", 5120, WorkHeavy); dec.Admitted {
		t.Fatalf("5 GiB task must wait when only 2 GiB remains after reserve + in-flight")
	}
	if dec := g.TryAdmit("heavy-small", 1536, WorkHeavy); !dec.Admitted {
		t.Fatalf("1.5 GiB task should fit within 2 GiB available, got %+v", dec)
	}

	// Hysteresis blocks idle transition until 60s elapsed.
	g.UpdateSignals(Signals{
		Activities:   []Activity{ActivityIdleStable},
		FreeMemMiB:   12288,
		OnACPower:    true,
		Thermal:      ThermalNominal,
		NoInputSince: now.Add(-20 * time.Second),
		StableSince:  now.Add(-2 * time.Minute),
	})
	if g.Status().HeavyAllowed {
		t.Fatalf("expected hysteresis to hold heavy tasks before 60s")
	}

	// Fast shrink on thermal serious overrides manual away mode.
	g.SetManualMode(ManualAway)
	g.UpdateSignals(Signals{
		Activities:   []Activity{ActivityIdleStable},
		FreeMemMiB:   12288,
		OnACPower:    true,
		Thermal:      ThermalSerious,
		NoInputSince: now.Add(-5 * time.Minute),
		StableSince:  now.Add(-5 * time.Minute),
	})
	if g.Status().HeavyAllowed || g.Status().ConcurrencyTier != 0 {
		t.Fatalf("thermal serious must override manual away and shrink concurrency")
	}
}
