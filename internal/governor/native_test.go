package governor

import (
	"context"
	"testing"
	"time"
)

func TestParseDarwinThermal(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want ThermalState
	}{
		{
			name: "nominal default",
			out:  "Note: No thermal warning level has been recorded\nCPU_Speed_Limit = 100\n",
			want: ThermalNominal,
		},
		{
			name: "fair speed limit",
			out:  "CPU_Scheduler_Limit = 100\nCPU_Speed_Limit = 85\n",
			want: ThermalFair,
		},
		{
			name: "serious speed limit",
			out:  "CPU_Speed_Limit = 65\nThermal_Warning_Level = 1\n",
			want: ThermalSerious,
		},
		{
			name: "critical speed limit",
			out:  "CPU_Speed_Limit = 40\n",
			want: ThermalCritical,
		},
		{
			name: "critical text",
			out:  "Performance warning level: Critical\n",
			want: ThermalCritical,
		},
		{
			name: "empty fallback",
			out:  "",
			want: ThermalNominal,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseDarwinThermal(tc.out); got != tc.want {
				t.Fatalf("parseDarwinThermal() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseDarwinPower(t *testing.T) {
	tests := []struct {
		name         string
		out          string
		wantAC       bool
		wantLowPower bool
	}{
		{
			name:         "ac power",
			out:          "Now drawing from 'AC Power'\n -InternalBattery-0\t100%; charged\n",
			wantAC:       true,
			wantLowPower: false,
		},
		{
			name:         "battery power",
			out:          "Now drawing from 'Battery Power'\n -InternalBattery-0\t48%; discharging\n",
			wantAC:       false,
			wantLowPower: false,
		},
		{
			name:         "ac with low power mode",
			out:          "Now drawing from 'AC Power'\n lowpowermode         1\n",
			wantAC:       true,
			wantLowPower: true,
		},
		{
			name:         "unknown conservative",
			out:          "",
			wantAC:       false,
			wantLowPower: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotAC, gotLP := parseDarwinPower(tc.out)
			if gotAC != tc.wantAC || gotLP != tc.wantLowPower {
				t.Fatalf("parseDarwinPower() = (%v, %v), want (%v, %v)", gotAC, gotLP, tc.wantAC, tc.wantLowPower)
			}
		})
	}
}

func TestParseDarwinMemoryPressure(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "healthy free percent",
			out:  "System-wide memory free percentage: 64%\n",
			want: false,
		},
		{
			name: "low free percent",
			out:  "System-wide memory free percentage: 18%\n",
			want: true,
		},
		{
			name: "warn level text",
			out:  "Memory pressure level: warn\n",
			want: true,
		},
		{
			name: "critical level text",
			out:  "memory pressure level: 4\n",
			want: true,
		},
		{
			name: "empty fallback",
			out:  "",
			want: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseDarwinMemoryPressure(tc.out); got != tc.want {
				t.Fatalf("parseDarwinMemoryPressure() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseDarwinForeground(t *testing.T) {
	idle, ok := parseDarwinInputIdle(`      "HIDIdleTime" = 98700000000`)
	if !ok || idle != 98700*time.Millisecond {
		t.Fatalf("unexpected input idle time: %v, %v", idle, ok)
	}
	if _, ok := parseDarwinInputIdle(`"HIDIdleTime" = -1`); ok {
		t.Fatal("negative input idle time was treated as valid")
	}
	free := parseDarwinAvailableMiB(`Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free: 1024.
Pages inactive: 2048.
Pages speculative: 1024.
Pages wired down: 8192.`)
	if free == nil || *free != 64 {
		t.Fatalf("unexpected reclaimable memory: %v", free)
	}
	for _, tc := range []struct {
		output        string
		known, active bool
	}{
		{``, false, false},
		{`Assertion status system-wide:`, true, false},
		{"Assertion status system-wide:\n    owned assertion named: \"com.apple.audio.example:input.context.preventuseridlesleep\"", true, false},
		{"Assertion status system-wide:\n    owned assertion named: \"com.apple.audio.example:output.context.preventuseridlesleep\"", true, true},
	} {
		known, active := parseDarwinAudioAssertions(tc.output)
		if known != tc.known || active != tc.active {
			t.Fatalf("unexpected assertion reading: known=%v active=%v", known, active)
		}
	}
}

func TestNativePlaybackRecoveryWaitsForStableWindow(t *testing.T) {
	g := New(DefaultConfig())
	now := time.Now().UTC()
	g.SetClock(func() time.Time { return now })
	free := 12000
	idle := now.Add(-2 * time.Minute)
	native := NativeSignals{OnACPower: true, Thermal: ThermalNominal, AudioOutputKnown: true,
		NoInputSince: idle, ObservedAt: now, FreeMemMiB: &free}
	g.applyNativeSignals(native)
	now = now.Add(35 * time.Second)
	if st := g.Status(); !st.HeavyAllowed || st.FreeMemMiB != free || st.EffectiveActivity != ActivityIdleStable {
		t.Fatalf("native idle did not establish a usable budget: %+v", st)
	}
	g.StepUpIfStable(100)
	native.AudioOutputActive = true
	native.ObservedAt = now
	g.applyNativeSignals(native)
	if st := g.Status(); st.HeavyAllowed || st.BurstDownloadAllowed || st.ConcurrencyTier != 0 || st.EffectiveActivity != ActivityMusic {
		t.Fatalf("playback did not shrink concurrency and gate new work: %+v", st)
	}
	native.AudioOutputActive = false
	now = now.Add(time.Second)
	native.ObservedAt = now
	g.applyNativeSignals(native)
	if st := g.Status(); st.HeavyAllowed || st.EffectiveActivity != ActivityNewlyStopped {
		t.Fatalf("playback exit skipped recovery observation: %+v", st)
	}
	now = now.Add(31 * time.Second)
	if st := g.Status(); !st.HeavyAllowed || st.EffectiveActivity != ActivityIdleStable {
		t.Fatalf("heavy work stayed denied after stable interval: %+v", st)
	}
	native.ObservedAt = now
	native.NoInputSince = now
	g.applyNativeSignals(native)
	if st := g.Status(); st.HeavyAllowed || st.EffectiveActivity != ActivityActiveWork {
		t.Fatalf("foreground interaction did not block heavy work: %+v", st)
	}
}

func TestCollectNativeSignalsAndEcoQoS(t *testing.T) {
	sig := CollectNativeSignals()
	if sig.Source == "" {
		t.Fatalf("expected non-empty native signal source")
	}
	if sig.ObservedAt.IsZero() {
		t.Fatalf("expected non-zero ObservedAt")
	}

	status, err := ApplyEcoQoS()
	if err != nil {
		t.Fatalf("ApplyEcoQoS returned unexpected error: %v", err)
	}
	if !status.Applied && status.Reason == "" {
		t.Fatalf("expected honest reason when EcoQoS is not applied: %+v", status)
	}

	if err := (JobObjectCPULimit{MaxCPUPercent: 0}).Validate(); err == nil {
		t.Fatalf("expected error for 0%% CPU limit")
	}
	if err := (JobObjectCPULimit{MaxCPUPercent: 101}).Validate(); err == nil {
		t.Fatalf("expected error for 101%% CPU limit")
	}
	if err := (JobObjectCPULimit{MaxCPUPercent: 25, HardCap: true}).Validate(); err != nil {
		t.Fatalf("unexpected error for valid CPU limit: %v", err)
	}
}

func TestApplyNativeSignalsMapping(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	g := New(DefaultConfig())
	g.SetClock(func() time.Time { return now })

	g.UpdateSignals(Signals{
		Activities:   []Activity{ActivityIdleStable},
		FreeMemMiB:   12288,
		OnACPower:    true,
		Thermal:      ThermalNominal,
		NoInputSince: now.Add(-5 * time.Minute),
		StableSince:  now.Add(-5 * time.Minute),
	})
	if !g.Status().HeavyAllowed {
		t.Fatalf("precondition failed: expected heavy allowed")
	}

	// Audio active adds ActivityMusic and blocks heavy.
	g.applyNativeSignals(NativeSignals{
		Thermal:           ThermalNominal,
		OnACPower:         true,
		AudioOutputActive: true,
		ObservedAt:        now,
	})
	st := g.Status()
	if st.HeavyAllowed || !containsAct(st.Activities, ActivityMusic) {
		t.Fatalf("expected audio active to add music protection, got %+v", st)
	}

	// Existing Meeting activity must not be overwritten.
	g.UpdateSignals(Signals{
		Activities:   []Activity{ActivityMeeting},
		FreeMemMiB:   12288,
		OnACPower:    true,
		Thermal:      ThermalNominal,
		NoInputSince: now.Add(-5 * time.Minute),
		StableSince:  now.Add(-5 * time.Minute),
	})
	g.applyNativeSignals(NativeSignals{
		Thermal:           ThermalNominal,
		OnACPower:         true,
		AudioOutputActive: true,
		ObservedAt:        now,
	})
	if g.Status().EffectiveActivity != ActivityMeeting {
		t.Fatalf("expected meeting activity preserved, got %+v", g.Status())
	}

	// Low power mode conservatively disables heavy admission.
	g.UpdateSignals(Signals{
		Activities:   []Activity{ActivityIdleStable},
		FreeMemMiB:   12288,
		OnACPower:    true,
		Thermal:      ThermalNominal,
		NoInputSince: now.Add(-5 * time.Minute),
		StableSince:  now.Add(-5 * time.Minute),
	})
	g.applyNativeSignals(NativeSignals{
		Thermal:      ThermalNominal,
		OnACPower:    true,
		LowPowerMode: true,
		ObservedAt:   now,
	})
	if g.Status().HeavyAllowed {
		t.Fatalf("expected low power mode to block heavy tasks")
	}

	// Cancelled context must not mutate state.
	before := g.Status()
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelledSig := g.ApplyNativeSignals(cctx)
	if cancelledSig.Source != "context_cancelled" {
		t.Fatalf("expected context_cancelled source, got %+v", cancelledSig)
	}
	after := g.Status()
	if after.Thermal != before.Thermal || after.EffectiveActivity != before.EffectiveActivity {
		t.Fatalf("cancelled ctx must not mutate governor state")
	}
}
