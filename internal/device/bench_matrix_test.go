package device

import (
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/store"
)

func TestBuildBaselineMatrixWithBenchmarks(t *testing.T) {
	profile := DeviceProfile{
		OS:          "darwin",
		Arch:        "arm64",
		TotalMemMiB: 16384,
		MemoryTier:  "16GB",
	}
	benchmarks := []store.DeviceBenchmark{
		{
			CacheKey:   "weekly_report|det|v1|darwin/arm64",
			TaskKind:   "weekly_report",
			EngineID:   "det",
			Passed:     true,
			LatencyMs:  42,
			PeakMemMiB: 128,
			RecordedAt: time.Now().UTC(),
		},
		{
			CacheKey:   "weekly_report|local|v1|darwin/arm64",
			TaskKind:   "weekly_report",
			EngineID:   "local",
			Passed:     false,
			LatencyMs:  19,
			PeakMemMiB: 512,
			RecordedAt: time.Now().UTC(),
		},
	}

	matrix := BuildBaselineMatrix(profile, benchmarks)
	if matrix.ContainsFabricatedMetrics {
		t.Fatalf("matrix must never report fabricated metrics")
	}
	if matrix.DeviceTier != "16GB" || len(matrix.Rows) != 3 {
		t.Fatalf("unexpected matrix header: %+v", matrix)
	}

	targetCount := 0
	for _, row := range matrix.Rows {
		if row.FrameDropRate.Status != MetricRealDevicePending || row.FrameDropRate.Value != nil {
			t.Fatalf("frame_drop_rate must remain real_device_pending with nil value: %+v", row)
		}
		if row.InputLatencyP95Ms.Status != MetricRealDevicePending || row.InputLatencyP95Ms.Value != nil {
			t.Fatalf("input_latency_p95_ms must remain real_device_pending with nil value: %+v", row)
		}

		if row.Tier == "16GB" {
			targetCount++
			if !row.TargetDevice || row.SyntheticBenchStatus != MetricMeasured {
				t.Fatalf("expected 16GB target row measured, got %+v", row)
			}
			if row.MeasuredBenchCount != 2 || row.PassedBenchCount != 1 {
				t.Fatalf("unexpected bench counts: %+v", row)
			}
			if row.BestLatencyMs == nil || *row.BestLatencyMs != 19 {
				t.Fatalf("expected best latency 19ms, got %v", row.BestLatencyMs)
			}
			if row.PeakMemMiB == nil || *row.PeakMemMiB != 512 {
				t.Fatalf("expected peak mem 512MiB, got %v", row.PeakMemMiB)
			}
		} else {
			if row.TargetDevice || row.SyntheticBenchStatus != MetricRealDevicePending {
				t.Fatalf("non-target row must remain pending: %+v", row)
			}
			if row.BestLatencyMs != nil || row.PeakMemMiB != nil {
				t.Fatalf("non-target row must not carry fabricated bench stats: %+v", row)
			}
		}
	}
	if targetCount != 1 {
		t.Fatalf("expected exactly 1 target row, got %d", targetCount)
	}
}

func TestBuildBaselineMatrixWithoutBenchmarksAndUnknownTier(t *testing.T) {
	matrix := BuildBaselineMatrix(DeviceProfile{MemoryTier: "unknown"}, nil)
	if matrix.DeviceTier != "8GB" {
		t.Fatalf("expected conservative fallback tier 8GB, got %q", matrix.DeviceTier)
	}
	for _, row := range matrix.Rows {
		if row.SyntheticBenchStatus != MetricRealDevicePending {
			t.Fatalf("expected pending synthetic bench when no benchmarks provided: %+v", row)
		}
		if row.BestLatencyMs != nil || row.PeakMemMiB != nil {
			t.Fatalf("expected nil metrics without benchmarks: %+v", row)
		}
		if row.FrameDropRate.Status != MetricRealDevicePending || row.InputLatencyP95Ms.Status != MetricRealDevicePending {
			t.Fatalf("expected real-device metrics pending: %+v", row)
		}
	}
}

func TestBuildBaselineMatrixWithFluencyAndTargetEvaluation(t *testing.T) {
	now := time.Now().UTC()
	base := store.DeviceFluencyRun{
		Tier:              "16GB",
		Mode:              "no_background",
		FrameDropRatePct:  0.4,
		InputLatencyP95Ms: 12.0,
		AudioUnderruns:    0,
	}
	yieldOK := store.DeviceFluencyRun{
		ID:                 "fl-16-ok",
		Tier:               "16GB",
		OS:                 "darwin",
		Arch:               "arm64",
		CPUModel:           "Apple M4",
		TotalMemMiB:        16384,
		Mode:               "governor_yielding",
		FrameDropRatePct:   0.6,
		InputLatencyP95Ms:  16.5,
		AudioUnderruns:     0,
		StarvationDetected: false,
		RecordedAt:         now,
	}
	fdDelta, latDelta, passed := EvaluateFluencyTargets(base, yieldOK)
	if !passed || fdDelta > MaxFrameDropDeltaPct || latDelta > MaxLatencyDeltaMs {
		t.Fatalf("expected targets passed, got fd=%v lat=%v passed=%v", fdDelta, latDelta, passed)
	}
	yieldOK.FrameDropDeltaPct = fdDelta
	yieldOK.InputLatencyDeltaMs = latDelta

	matrix := BuildBaselineMatrixWithFluency(DeviceProfile{OS: "darwin", Arch: "arm64", MemoryTier: "16GB", TotalMemMiB: 16384}, nil, []store.DeviceFluencyRun{yieldOK})
	for _, row := range matrix.Rows {
		if row.Tier == "16GB" {
			if row.FrameDropRate.Status != MetricMeasured || row.FrameDropRate.Value == nil || *row.FrameDropRate.Value != 0.6 {
				t.Fatalf("expected 16GB frame drop measured=0.6, got %+v", row.FrameDropRate)
			}
			if row.InputLatencyP95Ms.Status != MetricMeasured || row.InputLatencyP95Ms.Value == nil || *row.InputLatencyP95Ms.Value != 16.5 {
				t.Fatalf("expected 16GB input latency measured=16.5, got %+v", row.InputLatencyP95Ms)
			}
		} else {
			if row.FrameDropRate.Status != MetricRealDevicePending || row.FrameDropRate.Value != nil {
				t.Fatalf("tier %s must stay real_device_pending, got %+v", row.Tier, row.FrameDropRate)
			}
		}
	}

	// Regression check: >0.5pp or underrun or starvation must fail targets.
	yieldBad := yieldOK
	yieldBad.FrameDropRatePct = 1.2
	if _, _, ok := EvaluateFluencyTargets(base, yieldBad); ok {
		t.Fatalf("expected >0.5pp frame drop delta to fail targets")
	}
	yieldStarved := yieldOK
	yieldStarved.StarvationDetected = true
	if _, _, ok := EvaluateFluencyTargets(base, yieldStarved); ok {
		t.Fatalf("expected starvation to fail targets")
	}
}
