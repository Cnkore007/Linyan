package learning

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"time"

	"github.com/Cnkore007/Linyan/internal/store"
)

// Attribution separates quality preference signals from infrastructure/permission failures.
type Attribution string

const (
	AttrQualityOverride  Attribution = "quality_override"
	AttrAccepted         Attribution = "accepted"
	AttrVerifiedAdoption Attribution = "verified_adoption"
	AttrNetworkError     Attribution = "network_error"
	AttrPermissionDenied Attribution = "permission_denied"
	AttrQuotaExhausted   Attribution = "quota_exhausted"
)

func isQualityAttribution(attribution Attribution) bool {
	return attribution == AttrQualityOverride || attribution == AttrAccepted || attribution == AttrVerifiedAdoption
}

// Features defines the numeric feature vector scored by the lightweight Go CPU ranker.
type Features struct {
	KeywordMatch   float64 `json:"keyword_match"`
	ScopeMatch     float64 `json:"scope_match"`
	AcceptanceRate float64 `json:"acceptance_rate"`
	ReworkRate     float64 `json:"rework_rate"`
	OverrideBoost  float64 `json:"override_boost"`
	LatencyPenalty float64 `json:"latency_penalty"`
}

// Weights are the linear coefficients for the CPU ranker.
type Weights struct {
	KeywordMatch   float64 `json:"keyword_match"`
	ScopeMatch     float64 `json:"scope_match"`
	AcceptanceRate float64 `json:"acceptance_rate"`
	ReworkRate     float64 `json:"rework_rate"`
	OverrideBoost  float64 `json:"override_boost"`
	LatencyPenalty float64 `json:"latency_penalty"`
}

// DefaultWeights returns safe, conservative baseline linear weights.
func DefaultWeights() Weights {
	return Weights{
		KeywordMatch:   2.0,
		ScopeMatch:     1.5,
		AcceptanceRate: 0.8,
		ReworkRate:     -0.6,
		OverrideBoost:  0.5,
		LatencyPenalty: -0.2,
	}
}

// FeedbackEvent captures a single task outcome or explicit user preference override.
type FeedbackEvent struct {
	ID             string      `json:"id"`
	TaskKind       string      `json:"task_kind"`
	Scope          string      `json:"scope"`
	ChosenID       string      `json:"chosen_id"`
	RejectedID     string      `json:"rejected_id,omitempty"`
	Attribution    Attribution `json:"attribution"`
	Accepted       bool        `json:"accepted"`
	Reworked       bool        `json:"reworked"`
	LatencyMs      int64       `json:"latency_ms"`
	SourceMemoryID string      `json:"source_memory_id,omitempty"`
	Features       Features    `json:"features"`
	NoRecord       bool        `json:"no_record,omitempty"` // "这次不记"
	CreatedAt      time.Time   `json:"created_at"`
}

// RankerVersion tracks a snapshot of the linear weights and its evaluation metrics.
type RankerVersion struct {
	VersionID      string    `json:"version_id"`
	Weights        Weights   `json:"weights"`
	SampleCount    int       `json:"sample_count"`
	HoldoutHitRate float64   `json:"holdout_hit_rate"`
	Active         bool      `json:"active"`
	CreatedAt      time.Time `json:"created_at"`
}

// HoldoutCase evaluates candidate ranking without mutating live selection.
type HoldoutCase struct {
	Name       string              `json:"name"`
	ExpectedID string              `json:"expected_id"`
	Candidates map[string]Features `json:"candidates"`
}

// Stats summarizes the ranker state for UI/CLI inspection.
type Stats struct {
	ActiveVersion  string          `json:"active_version"`
	Weights        Weights         `json:"weights"`
	TotalSamples   int             `json:"total_samples"`
	QualitySamples int             `json:"quality_samples"`
	IgnoredInfra   int             `json:"ignored_infra"`
	Versions       []RankerVersion `json:"versions"`
}

// Ranker is a lightweight, zero-GPU, pure-Go CPU linear ranker.
type Ranker struct {
	store *store.Store
}

func New(st *store.Store) *Ranker {
	return &Ranker{store: st}
}

func (r *Ranker) Score(w Weights, f Features) float64 {
	return w.KeywordMatch*f.KeywordMatch +
		w.ScopeMatch*f.ScopeMatch +
		w.AcceptanceRate*f.AcceptanceRate +
		w.ReworkRate*f.ReworkRate +
		w.OverrideBoost*f.OverrideBoost +
		w.LatencyPenalty*f.LatencyPenalty
}

// ActiveWeights returns the currently active ranker weights (or defaults).
func (r *Ranker) ActiveWeights(ctx context.Context) (Weights, string, error) {
	var versionID, wJSON string
	err := r.store.DB().QueryRowContext(ctx, `
		SELECT version_id, weights_json FROM ranker_versions WHERE active = 1 ORDER BY created_at DESC LIMIT 1`).
		Scan(&versionID, &wJSON)
	if err == sql.ErrNoRows {
		return DefaultWeights(), "baseline-v1", nil
	}
	if err != nil {
		return DefaultWeights(), "", err
	}
	var w Weights
	if err := json.Unmarshal([]byte(wJSON), &w); err != nil {
		return DefaultWeights(), "", err
	}
	return w, versionID, nil
}

// RecordFeedback stores feedback unless NoRecord ("这次不记") is true.
// Only quality samples influence preference weights. Network,
// permission, and quota failures are logged separately and NEVER penalize weights.
func (r *Ranker) RecordFeedback(ctx context.Context, ev FeedbackEvent) error {
	if ev.NoRecord {
		return nil
	}
	if ev.ID == "" {
		ev.ID = store.NewID("fb")
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	fbJSON, _ := json.Marshal(ev.Features)
	acc := 0
	if ev.Accepted {
		acc = 1
	}
	rew := 0
	if ev.Reworked {
		rew = 1
	}
	_, err := r.store.Queries().ExecContext(ctx, `
		INSERT OR REPLACE INTO routing_feedback(
			id, task_kind, scope, chosen_id, rejected_id, attribution, accepted, reworked,
			latency_ms, source_memory_id, features_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.TaskKind, ev.Scope, ev.ChosenID, ev.RejectedID, string(ev.Attribution),
		acc, rew, ev.LatencyMs, ev.SourceMemoryID, string(fbJSON), ev.CreatedAt.Format(time.RFC3339Nano),
	)
	return err
}

// CandidateOverrideBoost returns the net preference boost earned by a candidate
// from explicit user acceptance / override samples within scope (never infra errors).
func (r *Ranker) CandidateOverrideBoost(ctx context.Context, scope, taskKind, candidateID string) (float64, error) {
	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT chosen_id, rejected_id, attribution, accepted, reworked
		FROM routing_feedback
		WHERE (attribution = ? AND scope = ? AND task_kind = ?)
		   OR (attribution <> ? AND (scope = ? OR scope = 'personal') AND (task_kind = ? OR task_kind = ''))`,
		AttrVerifiedAdoption, scope, taskKind, AttrVerifiedAdoption, scope, taskKind,
	)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var boost float64
	for rows.Next() {
		var chosen, rejected, attr string
		var acc, rew int
		if err := rows.Scan(&chosen, &rejected, &attr, &acc, &rew); err != nil {
			return 0, err
		}
		// Never learn preferences from infra/permission/quota failures.
		if !isQualityAttribution(Attribution(attr)) {
			continue
		}
		if chosen == candidateID && acc != 0 {
			boost += 1.0
			if rew != 0 {
				boost -= 0.4
			}
		}
		if rejected == candidateID && acc != 0 {
			boost -= 0.75
		}
	}
	return math.Max(-3.0, math.Min(5.0, boost)), rows.Err()
}

// FitAndPromote recomputes lightweight linear weights from stored quality samples,
// validates them in shadow mode against holdout cases, and promotes only if hit rate
// does not regress vs the current active version.
func (r *Ranker) FitAndPromote(ctx context.Context, holdout []HoldoutCase) (RankerVersion, bool, error) {
	curW, _, err := r.ActiveWeights(ctx)
	if err != nil {
		return RankerVersion{}, false, err
	}

	rows, err := r.store.DB().QueryContext(ctx, `
		SELECT attribution, accepted, reworked, features_json FROM routing_feedback ORDER BY created_at ASC`)
	if err != nil {
		return RankerVersion{}, false, err
	}
	defer rows.Close()

	newW := DefaultWeights()
	lr := 0.08
	qualityCount := 0
	for rows.Next() {
		var attr, fj string
		var acc, rew int
		if err := rows.Scan(&attr, &acc, &rew, &fj); err != nil {
			return RankerVersion{}, false, err
		}
		if Attribution(attr) != AttrQualityOverride && Attribution(attr) != AttrAccepted {
			continue
		}
		var f Features
		_ = json.Unmarshal([]byte(fj), &f)
		target := 0.0
		if acc != 0 && rew == 0 {
			target = 1.0
		} else if acc != 0 && rew != 0 {
			target = 0.2
		}
		newW.OverrideBoost += lr * target * (1.0 + f.OverrideBoost*0.2)
		newW.AcceptanceRate += lr * target * f.AcceptanceRate
		if rew != 0 {
			newW.ReworkRate -= lr * 0.5
		}
		qualityCount++
	}
	if err := rows.Err(); err != nil {
		return RankerVersion{}, false, err
	}

	curHit := evaluateHitRate(r, curW, holdout)
	newHit := evaluateHitRate(r, newW, holdout)

	promoted := newHit >= curHit
	ver := RankerVersion{
		VersionID:      store.NewID("ranker"),
		Weights:        newW,
		SampleCount:    qualityCount,
		HoldoutHitRate: newHit,
		Active:         promoted,
		CreatedAt:      time.Now().UTC(),
	}

	tx, err := r.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return RankerVersion{}, false, err
	}
	defer tx.Rollback()

	if promoted {
		if _, err := tx.ExecContext(ctx, `UPDATE ranker_versions SET active = 0`); err != nil {
			return RankerVersion{}, false, err
		}
	}
	wBytes, _ := json.Marshal(ver.Weights)
	activeInt := 0
	if promoted {
		activeInt = 1
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO ranker_versions(version_id, weights_json, sample_count, holdout_hit_rate, active, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		ver.VersionID, string(wBytes), ver.SampleCount, ver.HoldoutHitRate, activeInt, ver.CreatedAt.Format(time.RFC3339Nano),
	); err != nil {
		return RankerVersion{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return RankerVersion{}, false, err
	}
	return ver, promoted, nil
}

func evaluateHitRate(r *Ranker, w Weights, cases []HoldoutCase) float64 {
	if len(cases) == 0 {
		return 1.0
	}
	hits := 0
	for _, tc := range cases {
		bestID := ""
		bestScore := math.Inf(-1)
		for id, f := range tc.Candidates {
			sc := r.Score(w, f)
			if sc > bestScore || (sc == bestScore && id < bestID) {
				bestScore = sc
				bestID = id
			}
		}
		if bestID == tc.ExpectedID {
			hits++
		}
	}
	return float64(hits) / float64(len(cases))
}

// Rollback switches the active ranker back to a previously stored versionID.
func (r *Ranker) Rollback(ctx context.Context, versionID string) error {
	tx, err := r.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE ranker_versions SET active = 0`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE ranker_versions SET active = 1 WHERE version_id = ?`, versionID); err != nil {
		return err
	}
	return tx.Commit()
}

// ForgetSample deletes a single feedback sample.
func (r *Ranker) ForgetSample(ctx context.Context, sampleID string) error {
	_, err := r.store.DB().ExecContext(ctx, `DELETE FROM routing_feedback WHERE id = ?`, sampleID)
	return err
}

// ResetAll clears all learning feedback and ranker versions back to the clean baseline.
func (r *Ranker) ResetAll(ctx context.Context) error {
	tx, err := r.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM routing_feedback`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ranker_versions`); err != nil {
		return err
	}
	return tx.Commit()
}

// GetStats returns the current ranker overview.
func (r *Ranker) GetStats(ctx context.Context) (Stats, error) {
	w, verID, err := r.ActiveWeights(ctx)
	if err != nil {
		return Stats{}, err
	}
	st := Stats{
		ActiveVersion: verID,
		Weights:       w,
	}
	rows, err := r.store.DB().QueryContext(ctx, `SELECT attribution FROM routing_feedback`)
	if err != nil {
		return Stats{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var attr string
		if err := rows.Scan(&attr); err != nil {
			return Stats{}, err
		}
		st.TotalSamples++
		if isQualityAttribution(Attribution(attr)) {
			st.QualitySamples++
		} else {
			st.IgnoredInfra++
		}
	}

	vRows, err := r.store.DB().QueryContext(ctx, `
		SELECT version_id, weights_json, sample_count, holdout_hit_rate, active, created_at
		FROM ranker_versions ORDER BY created_at DESC LIMIT 10`)
	if err != nil {
		return Stats{}, err
	}
	defer vRows.Close()
	for vRows.Next() {
		var rv RankerVersion
		var wj, created string
		var act int
		if err := vRows.Scan(&rv.VersionID, &wj, &rv.SampleCount, &rv.HoldoutHitRate, &act, &created); err != nil {
			return Stats{}, err
		}
		_ = json.Unmarshal([]byte(wj), &rv.Weights)
		rv.Active = act != 0
		rv.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		st.Versions = append(st.Versions, rv)
	}
	return st, nil
}
