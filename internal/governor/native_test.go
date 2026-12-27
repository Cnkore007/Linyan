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

func TestParseDarwinAudioActive(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "engine running",
			out:  "    \"IOAudioEngineState\" = 1\n",
			want: true,
		},
		{
			name: "engine stopped",
			out:  "    \"IOAudioEngineState\" = 0\n",
			want: false,
		},
		{
			name: "running yes flag",
			out:  "    \"Running\" = Yes\n",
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
			if got := parseDarwinAudioActive(tc.out); got != tc.want {
				t.Fatalf("parseDarwinAudioActive() = %v, want %v", got, tc.want)
			}
		})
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
