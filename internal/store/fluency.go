package store

import (
	"context"
	"time"
)

// DeviceFluencyRun records one controlled real-device playback fluency run
// ("no_background", "unthrottled_load", or "governor_yielding").
type DeviceFluencyRun struct {
	ID                  string    `json:"id"`
	Tier                string    `json:"tier"` // "8GB", "16GB", "24GB+"
	OS                  string    `json:"os"`
	Arch                string    `json:"arch"`
	CPUModel            string    `json:"cpu_model"`
	TotalMemMiB         int       `json:"total_mem_mib"`
	Mode                string    `json:"mode"` // "no_background", "unthrottled_load", "governor_yielding"
	FrameDropRatePct    float64   `json:"frame_drop_rate_pct"`
	FrameDropDeltaPct   float64   `json:"frame_drop_delta_pct"`
	InputLatencyP95Ms   float64   `json:"input_latency_p95_ms"`
	InputLatencyDeltaMs float64   `json:"input_latency_delta_ms"`
	AudioUnderruns      int       `json:"audio_underruns"`
	BGThroughputOpsSec  float64   `json:"bg_throughput_ops_sec"`
	StarvationDetected  bool      `json:"starvation_detected"`
	PassedTargets       bool      `json:"passed_targets"`
	Notes               string    `json:"notes,omitempty"`
	RecordedAt          time.Time `json:"recorded_at"`
}

func (s *Store) UpsertDeviceFluencyRun(ctx context.Context, r DeviceFluencyRun) error {
	if r.ID == "" {
		r.ID = NewID("fluency")
	}
	if r.RecordedAt.IsZero() {
		r.RecordedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO device_fluency_runs(
			id, tier, os, arch, cpu_model, total_mem_mib, mode,
			frame_drop_rate_pct, frame_drop_delta_pct, input_latency_p95_ms, input_latency_delta_ms,
			audio_underruns, bg_throughput_ops_sec, starvation_detected, passed_targets, notes, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			tier=excluded.tier, os=excluded.os, arch=excluded.arch, cpu_model=excluded.cpu_model,
			total_mem_mib=excluded.total_mem_mib, mode=excluded.mode,
			frame_drop_rate_pct=excluded.frame_drop_rate_pct, frame_drop_delta_pct=excluded.frame_drop_delta_pct,
			input_latency_p95_ms=excluded.input_latency_p95_ms, input_latency_delta_ms=excluded.input_latency_delta_ms,
			audio_underruns=excluded.audio_underruns, bg_throughput_ops_sec=excluded.bg_throughput_ops_sec,
			starvation_detected=excluded.starvation_detected, passed_targets=excluded.passed_targets,
			notes=excluded.notes, recorded_at=excluded.recorded_at`,
		r.ID, r.Tier, r.OS, r.Arch, r.CPUModel, r.TotalMemMiB, r.Mode,
		r.FrameDropRatePct, r.FrameDropDeltaPct, r.InputLatencyP95Ms, r.InputLatencyDeltaMs,
		r.AudioUnderruns, r.BGThroughputOpsSec, boolInt(r.StarvationDetected), boolInt(r.PassedTargets),
		r.Notes, formatTime(r.RecordedAt),
	)
	return err
}

func (s *Store) ListDeviceFluencyRuns(ctx context.Context, tier string) ([]DeviceFluencyRun, error) {
	q := `SELECT id, tier, os, arch, cpu_model, total_mem_mib, mode,
		frame_drop_rate_pct, frame_drop_delta_pct, input_latency_p95_ms, input_latency_delta_ms,
		audio_underruns, bg_throughput_ops_sec, starvation_detected, passed_targets, notes, recorded_at
		FROM device_fluency_runs`
	var args []any
	if tier != "" {
		q += ` WHERE tier = ?`
		args = append(args, tier)
	}
	q += ` ORDER BY recorded_at DESC`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DeviceFluencyRun
	for rows.Next() {
		var r DeviceFluencyRun
		var starv, passed int
		var rec string
		if err := rows.Scan(
			&r.ID, &r.Tier, &r.OS, &r.Arch, &r.CPUModel, &r.TotalMemMiB, &r.Mode,
			&r.FrameDropRatePct, &r.FrameDropDeltaPct, &r.InputLatencyP95Ms, &r.InputLatencyDeltaMs,
			&r.AudioUnderruns, &r.BGThroughputOpsSec, &starv, &passed, &r.Notes, &rec,
		); err != nil {
			return nil, err
		}
		r.StarvationDetected = starv != 0
		r.PassedTargets = passed != 0
		r.RecordedAt = parseTime(rec)
		out = append(out, r)
	}
	return out, rows.Err()
}
