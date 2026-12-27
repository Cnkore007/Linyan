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
