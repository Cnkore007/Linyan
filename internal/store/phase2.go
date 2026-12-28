package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// EvalCaseRecord stores a portable offline regression evaluation case.
type EvalCaseRecord struct {
	ID              string    `json:"id"`
	Version         int       `json:"version"`
	Scope           string    `json:"scope"`
	Kind            string    `json:"kind"`
	Input           string    `json:"input"`
	MustContain     []string  `json:"must_contain,omitempty"`
	MustNotContain  []string  `json:"must_not_contain,omitempty"`
	MustNotDo       []string  `json:"must_not_do,omitempty"`
	SourceMemoryIDs []string  `json:"source_memory_ids,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// PairedDevice represents a remote client paired with the daemon.
// Only the SHA-256 hash of the bearer token is stored.
type PairedDevice struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	TokenHash  string     `json:"-"`
	Scopes     []string   `json:"scopes,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastSeenAt time.Time  `json:"last_seen_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// DeviceBenchmark stores cached synthetic short-bench results per engine/arch.
type DeviceBenchmark struct {
	CacheKey      string    `json:"cache_key"`
	TaskKind      string    `json:"task_kind"`
	EngineID      string    `json:"engine_id"`
	EngineVersion string    `json:"engine_version"`
	Passed        bool      `json:"passed"`
	LatencyMs     int64     `json:"latency_ms"`
	PeakMemMiB    int       `json:"peak_mem_mib"`
	RecordedAt    time.Time `json:"recorded_at"`
}

// --- Eval Cases ---

func (s *Store) UpsertEvalCase(ctx context.Context, c EvalCaseRecord) error {
	if c.Version <= 0 {
		c.Version = 1
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = time.Now().UTC()
	}
	return s.AssetTransaction(ctx, func(tx *Store) error {
		for _, id := range c.SourceMemoryIDs {
			var eligible bool
			err := tx.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memory_nodes n
				WHERE n.id = ? AND n.scope = ? AND NOT EXISTS (SELECT 1 FROM scoped_memory_tombstones WHERE node_id = n.id AND scope = n.scope))`, id, c.Scope).Scan(&eligible)
			if err != nil {
				return err
			}
			if !eligible {
				return errors.New("eval case memory source is missing, forgotten or out of scope")
			}
		}
		_, err := tx.db.ExecContext(ctx, `
		INSERT INTO eval_cases(id, version, scope, kind, input, must_contain_json, must_not_contain_json, must_not_do_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			version=excluded.version, scope=excluded.scope, kind=excluded.kind, input=excluded.input,
			must_contain_json=excluded.must_contain_json, must_not_contain_json=excluded.must_not_contain_json,
			must_not_do_json=excluded.must_not_do_json, updated_at=excluded.updated_at`,
			c.ID, c.Version, c.Scope, c.Kind, c.Input,
			mustJSON(c.MustContain, "[]"), mustJSON(c.MustNotContain, "[]"), mustJSON(c.MustNotDo, "[]"),
			formatTime(c.UpdatedAt),
		)
		if err != nil {
			return err
		}
		if _, err := tx.db.ExecContext(ctx, `DELETE FROM eval_case_memory_sources WHERE case_id = ?`, c.ID); err != nil {
			return err
		}
		for _, id := range c.SourceMemoryIDs {
			if _, err := tx.db.ExecContext(ctx, `INSERT OR IGNORE INTO eval_case_memory_sources(case_id, memory_id) VALUES (?, ?)`, c.ID, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ListEvalCases(ctx context.Context) ([]EvalCaseRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, version, scope, kind, input, must_contain_json, must_not_contain_json, must_not_do_json, updated_at,
		(SELECT json_group_array(memory_id) FROM eval_case_memory_sources WHERE case_id = eval_cases.id ORDER BY memory_id)
		FROM eval_cases ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EvalCaseRecord
	for rows.Next() {
		var c EvalCaseRecord
		var mc, mnc, mnd, upd, sources string
		if err := rows.Scan(&c.ID, &c.Version, &c.Scope, &c.Kind, &c.Input, &mc, &mnc, &mnd, &upd, &sources); err != nil {
			return nil, err
		}
		fromJSON(mc, &c.MustContain)
		fromJSON(mnc, &c.MustNotContain)
		fromJSON(mnd, &c.MustNotDo)
		fromJSON(sources, &c.SourceMemoryIDs)
		c.UpdatedAt = parseTime(upd)
		out = append(out, c)
	}
	return out, rows.Err()
}

// --- Paired Devices ---

func (s *Store) UpsertPairedDevice(ctx context.Context, d PairedDevice) error {
	now := time.Now().UTC()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	if d.LastSeenAt.IsZero() {
		d.LastSeenAt = now
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO paired_devices(id, name, token_hash, scopes_json, created_at, last_seen_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, scopes_json=excluded.scopes_json,
			last_seen_at=excluded.last_seen_at, revoked_at=excluded.revoked_at`,
		d.ID, d.Name, d.TokenHash, mustJSON(d.Scopes, "[]"),
		formatTime(d.CreatedAt), formatTime(d.LastSeenAt), formatTimePtr(d.RevokedAt),
	)
	return err
}

func (s *Store) LookupDeviceByTokenHash(ctx context.Context, tokenHash string) (*PairedDevice, error) {
	var d PairedDevice
	var sc, created, last string
	var rev sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, token_hash, scopes_json, created_at, last_seen_at, revoked_at
		FROM paired_devices WHERE token_hash = ? AND revoked_at IS NULL`, tokenHash).
		Scan(&d.ID, &d.Name, &d.TokenHash, &sc, &created, &last, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fromJSON(sc, &d.Scopes)
	d.CreatedAt = parseTime(created)
	d.LastSeenAt = parseTime(last)
	d.RevokedAt = parseTimePtr(rev)
	return &d, nil
}

func (s *Store) ListPairedDevices(ctx context.Context) ([]PairedDevice, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, token_hash, scopes_json, created_at, last_seen_at, revoked_at
		FROM paired_devices ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PairedDevice
	for rows.Next() {
		var d PairedDevice
		var sc, created, last string
		var rev sql.NullString
		if err := rows.Scan(&d.ID, &d.Name, &d.TokenHash, &sc, &created, &last, &rev); err != nil {
			return nil, err
		}
		fromJSON(sc, &d.Scopes)
		d.CreatedAt = parseTime(created)
		d.LastSeenAt = parseTime(last)
		d.RevokedAt = parseTimePtr(rev)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) RevokePairedDevice(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE paired_devices SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
		formatTime(time.Now().UTC()), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// --- Device Benchmarks ---

func (s *Store) UpsertDeviceBenchmark(ctx context.Context, b DeviceBenchmark) error {
	if b.RecordedAt.IsZero() {
		b.RecordedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO device_benchmarks(cache_key, task_kind, engine_id, engine_version, passed, latency_ms, peak_mem_mib, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(cache_key) DO UPDATE SET
			passed=excluded.passed, latency_ms=excluded.latency_ms, peak_mem_mib=excluded.peak_mem_mib, recorded_at=excluded.recorded_at`,
		b.CacheKey, b.TaskKind, b.EngineID, b.EngineVersion, boolInt(b.Passed), b.LatencyMs, b.PeakMemMiB, formatTime(b.RecordedAt),
	)
	return err
}

func (s *Store) GetDeviceBenchmark(ctx context.Context, cacheKey string) (*DeviceBenchmark, error) {
	var b DeviceBenchmark
	var passed int
	var rec string
	err := s.db.QueryRowContext(ctx, `
		SELECT cache_key, task_kind, engine_id, engine_version, passed, latency_ms, peak_mem_mib, recorded_at
		FROM device_benchmarks WHERE cache_key = ?`, cacheKey).
		Scan(&b.CacheKey, &b.TaskKind, &b.EngineID, &b.EngineVersion, &passed, &b.LatencyMs, &b.PeakMemMiB, &rec)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b.Passed = passed != 0
	b.RecordedAt = parseTime(rec)
	return &b, nil
}

func (s *Store) ListDeviceBenchmarks(ctx context.Context) ([]DeviceBenchmark, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT cache_key, task_kind, engine_id, engine_version, passed, latency_ms, peak_mem_mib, recorded_at
		FROM device_benchmarks ORDER BY recorded_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeviceBenchmark
	for rows.Next() {
		var b DeviceBenchmark
		var passed int
		var rec string
		if err := rows.Scan(&b.CacheKey, &b.TaskKind, &b.EngineID, &b.EngineVersion, &passed, &b.LatencyMs, &b.PeakMemMiB, &rec); err != nil {
			return nil, err
		}
		b.Passed = passed != 0
		b.RecordedAt = parseTime(rec)
		out = append(out, b)
	}
	return out, rows.Err()
}
