package device

import (
	"fmt"
	"time"

	"github.com/Cnkore007/Linyan/internal/store"
)

const (
	MetricMeasured          = "measured"
	MetricRealDevicePending = "real_device_pending"

	MaxFrameDropDeltaPct = 0.5
	MaxLatencyDeltaMs    = 10.0
)

// MatrixMetric represents a single hardware/experience measurement.
// When Status is MetricRealDevicePending, Value MUST be nil (never fabricated).
type MatrixMetric struct {
	Name   string   `json:"name"`
	Status string   `json:"status"`
	Value  *float64 `json:"value,omitempty"`
	Unit   string   `json:"unit"`
	Note   string   `json:"note,omitempty"`
}

// TierBaselineRow describes conservative resource targets and observed metrics
// for one memory tier ("8GB", "16GB", "24GB+").
type TierBaselineRow struct {
	Tier                  string       `json:"tier"`
	TargetDevice          bool         `json:"target_device"`
	RecommendedReserveMiB int          `json:"recommended_reserve_mib"`
	MaxHeavyConcurrency   int          `json:"max_heavy_concurrency"`
	MeasuredBenchCount    int          `json:"measured_bench_count"`
	PassedBenchCount      int          `json:"passed_bench_count"`
	BestLatencyMs         *int64       `json:"best_latency_ms,omitempty"`
	PeakMemMiB            *int         `json:"peak_mem_mib,omitempty"`
	SyntheticBenchStatus  string       `json:"synthetic_bench_status"`
	FrameDropRate         MatrixMetric `json:"frame_drop_rate"`
	InputLatencyP95Ms     MatrixMetric `json:"input_latency_p95_ms"`
}

// BaselineMatrix compares the local machine tier against Linyan's 8GB / 16GB / 24GB+
// baseline targets without ever fabricating real-device telemetry.
type BaselineMatrix struct {
	DeviceTier                string            `json:"device_tier"`
	OS                        string            `json:"os"`
	Arch                      string            `json:"arch"`
	TotalMemMiB               int               `json:"total_mem_mib"`
	GeneratedAt               string            `json:"generated_at"`
	Rows                      []TierBaselineRow `json:"rows"`
	ContainsFabricatedMetrics bool              `json:"contains_fabricated_metrics"`
}

func normalizeMemoryTier(tier string) string {
	switch tier {
	case "8GB", "16GB", "24GB+":
		return tier
	default:
		return "8GB"
	}
}

func pendingRealDeviceMetric(name, unit, note string) MatrixMetric {
	return MatrixMetric{
		Name:   name,
		Status: MetricRealDevicePending,
		Value:  nil,
		Unit:   unit,
		Note:   note,
	}
}

// EvaluateFluencyTargets checks the Section 13 foreground fluency targets:
// <= +0.5pp frame drop delta, <= +10ms P95 input latency delta, zero new audio
// underruns, and no background starvation.
func EvaluateFluencyTargets(baseline, yielding store.DeviceFluencyRun) (frameDropDelta float64, latencyDelta float64, passed bool) {
	frameDropDelta = yielding.FrameDropRatePct - baseline.FrameDropRatePct
	latencyDelta = yielding.InputLatencyP95Ms - baseline.InputLatencyP95Ms
	passed = frameDropDelta <= MaxFrameDropDeltaPct &&
		latencyDelta <= MaxLatencyDeltaMs &&
		yielding.AudioUnderruns <= baseline.AudioUnderruns &&
		!yielding.StarvationDetected
	return frameDropDelta, latencyDelta, passed
}

// BuildBaselineMatrix constructs the 8GB / 16GB / 24GB+ comparison matrix.
// Synthetic benchmark observations attach ONLY to the current device's tier.
// Frame-drop rate and P95 input latency remain explicitly marked as
// real_device_pending until measured on real hardware.
func BuildBaselineMatrix(profile DeviceProfile, benchmarks []store.DeviceBenchmark) BaselineMatrix {
	return BuildBaselineMatrixWithFluency(profile, benchmarks, nil)
}

// BuildBaselineMatrixWithFluency merges verified real-device governor_yielding
// fluency measurements into their exact memory tier while keeping unmeasured
// tiers strictly marked real_device_pending with nil Value.
func BuildBaselineMatrixWithFluency(profile DeviceProfile, benchmarks []store.DeviceBenchmark, fluencyRuns []store.DeviceFluencyRun) BaselineMatrix {
	activeTier := normalizeMemoryTier(profile.MemoryTier)

	latestYield := make(map[string]store.DeviceFluencyRun)
	for _, r := range fluencyRuns {
		if r.Mode != "governor_yielding" {
			continue
		}
		if cur, ok := latestYield[r.Tier]; !ok || r.RecordedAt.After(cur.RecordedAt) {
			latestYield[r.Tier] = r
		}
	}

	type tierSpec struct {
		tier       string
		reserveMiB int
		maxHeavy   int
	}
	specs := []tierSpec{
		{tier: "8GB", reserveMiB: 2560, maxHeavy: 1},
		{tier: "16GB", reserveMiB: 4096, maxHeavy: 2},
		{tier: "24GB+", reserveMiB: 6144, maxHeavy: 2},
	}

	rows := make([]TierBaselineRow, 0, len(specs))
	for _, spec := range specs {
		row := TierBaselineRow{
			Tier:                  spec.tier,
			TargetDevice:          spec.tier == activeTier,
			RecommendedReserveMiB: spec.reserveMiB,
			MaxHeavyConcurrency:   spec.maxHeavy,
			SyntheticBenchStatus:  MetricRealDevicePending,
			FrameDropRate: pendingRealDeviceMetric(
				"frame_drop_rate",
				"%",
				"requires real-device foreground playback measurement",
			),
			InputLatencyP95Ms: pendingRealDeviceMetric(
				"input_latency_p95_ms",
				"ms",
				"requires real-device interactive input measurement",
			),
		}

		if run, ok := latestYield[spec.tier]; ok {
			fd := run.FrameDropRatePct
			lat := run.InputLatencyP95Ms
			hw := fmt.Sprintf("%s/%s %s (delta %+.2fpp, underruns=%d)", run.OS, run.Arch, run.CPUModel, run.FrameDropDeltaPct, run.AudioUnderruns)
			latNote := fmt.Sprintf("%s/%s %s (delta %+.2fms, starvation=%t)", run.OS, run.Arch, run.CPUModel, run.InputLatencyDeltaMs, run.StarvationDetected)
			row.FrameDropRate = MatrixMetric{
				Name:   "frame_drop_rate",
				Status: MetricMeasured,
				Value:  &fd,
				Unit:   "%",
				Note:   hw,
			}
			row.InputLatencyP95Ms = MatrixMetric{
				Name:   "input_latency_p95_ms",
				Status: MetricMeasured,
				Value:  &lat,
				Unit:   "ms",
				Note:   latNote,
			}
		}

		if row.TargetDevice && len(benchmarks) > 0 {
			var (
				bestLat int64
				hasLat  bool
				peakMem int
				hasMem  bool
			)
			for _, b := range benchmarks {
				row.MeasuredBenchCount++
				if b.Passed {
					row.PassedBenchCount++
				}
				if b.LatencyMs >= 0 && (!hasLat || b.LatencyMs < bestLat) {
					bestLat = b.LatencyMs
					hasLat = true
				}
				if b.PeakMemMiB > peakMem {
					peakMem = b.PeakMemMiB
					hasMem = true
				}
			}
			if hasLat {
				v := bestLat
				row.BestLatencyMs = &v
			}
			if hasMem {
				m := peakMem
				row.PeakMemMiB = &m
			}
			row.SyntheticBenchStatus = MetricMeasured
		}

		rows = append(rows, row)
	}

	return BaselineMatrix{
		DeviceTier:                activeTier,
		OS:                        profile.OS,
		Arch:                      profile.Arch,
		TotalMemMiB:               profile.TotalMemMiB,
		GeneratedAt:               time.Now().UTC().Format(time.RFC3339),
		Rows:                      rows,
		ContainsFabricatedMetrics: false,
	}
}
