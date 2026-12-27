package policy

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

// DefaultSnapshotTTL is the default validity duration for signed policy snapshots.
const DefaultSnapshotTTL = 24 * time.Hour

var (
	ErrNilDB                 = errors.New("policy: database handle is nil")
	ErrEmptyScope            = errors.New("policy: scope must not be empty")
	ErrPolicyVersionNotFound = errors.New("policy: target policy version not found")
	ErrSnapshotTampered      = errors.New("policy: stored policy snapshot digest mismatch")
	ErrInvalidSigner         = errors.New("policy: signer id must not be empty")
	ErrInvalidKeySize        = errors.New("policy: invalid ed25519 key size")
	ErrInvalidSignature      = errors.New("policy: snapshot signature verification failed")
	ErrNonCanonicalPayload   = errors.New("policy: snapshot payload is not canonical JSON")
	ErrSnapshotExpired       = errors.New("policy: signed policy snapshot has expired")
	ErrSnapshotNotYetValid   = errors.New("policy: signed policy snapshot is not yet valid")
	ErrInvalidTTL            = errors.New("policy: snapshot ttl must be positive")
)

const policyHistorySchemaSQL = `
CREATE TABLE IF NOT EXISTS policy_history (
	id TEXT PRIMARY KEY,
	policy_id TEXT NOT NULL,
	scope TEXT NOT NULL,
	version INTEGER NOT NULL,
	snapshot_json TEXT NOT NULL,
	snapshot_sha256 TEXT NOT NULL,
	actor TEXT NOT NULL,
	reason TEXT NOT NULL,
	rollback_from_version INTEGER,
	created_at TEXT NOT NULL,
	UNIQUE(scope, version)
);
CREATE INDEX IF NOT EXISTS idx_policy_history_scope_version ON policy_history(scope, version);

CREATE TRIGGER IF NOT EXISTS trg_policy_history_no_update
BEFORE UPDATE ON policy_history
BEGIN
	SELECT RAISE(ABORT, 'policy_history is append-only');
END;

CREATE TRIGGER IF NOT EXISTS trg_policy_history_no_delete
BEFORE DELETE ON policy_history
BEGIN
	SELECT RAISE(ABORT, 'policy_history is append-only');
END;
`

// PolicyHistoryEntry represents an immutable, versioned policy audit record.
type PolicyHistoryEntry struct {
	ID                  string      `json:"id"`
	PolicyID            string      `json:"policy_id"`
	Scope               string      `json:"scope"`
	Version             int         `json:"version"`
	Policy              core.Policy `json:"policy"`
	SnapshotJSON        string      `json:"snapshot_json"`
	SnapshotSHA256      string      `json:"snapshot_sha256"`
	Actor               string      `json:"actor"`
	Reason              string      `json:"reason"`
	RollbackFromVersion *int        `json:"rollback_from_version,omitempty"`
	CreatedAt           time.Time   `json:"created_at"`
}

// SignedPolicySnapshot carries a canonical JSON policy payload authenticated with Ed25519.
type SignedPolicySnapshot struct {
	Payload   []byte    `json:"payload"`
	SHA256    string    `json:"sha256"`
	SignerID  string    `json:"signer_id"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Signature []byte    `json:"signature"`
}

// canonicalPolicy defines the fixed field ordering and normalized slices used for
// deterministic JSON serialization and cryptographic signing.
type canonicalPolicy struct {
	ID               string   `json:"id"`
	Scope            string   `json:"scope"`
	Version          int      `json:"version"`
	AllowUpload      bool     `json:"allow_upload"`
	AllowPaidCall    bool     `json:"allow_paid_call"`
	AllowDownload    bool     `json:"allow_download"`
	LocalOnly        bool     `json:"local_only"`
	BudgetCapCents   int64    `json:"budget_cap_cents"`
	ForbiddenActions []string `json:"forbidden_actions"`
	ForbiddenTerms   []string `json:"forbidden_terms"`
	PreferOrder      []string `json:"prefer_order"`
	UpdatedAt        string   `json:"updated_at"`
}

type canonicalEnvelope struct {
	SignerID  string `json:"signer_id"`
	IssuedAt  string `json:"issued_at"`
	ExpiresAt string `json:"expires_at"`
	SHA256    string `json:"sha256"`
	Payload   string `json:"payload"`
}

// EnsureHistorySchema idempotently creates the append-only policy_history table
// and its immutability triggers on db.
func EnsureHistorySchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return ErrNilDB
	}
	_, err := db.ExecContext(ctx, policyHistorySchemaSQL)
	return err
}

// RecordPolicyVersion appends a new immutable, incremented version snapshot for p.Scope.
// It never modifies or deletes previous audit records.
func RecordPolicyVersion(ctx context.Context, db *sql.DB, p core.Policy, actor, reason string) (PolicyHistoryEntry, error) {
	if db == nil {
		return PolicyHistoryEntry{}, ErrNilDB
	}
	if p.Scope == "" {
		return PolicyHistoryEntry{}, ErrEmptyScope
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return PolicyHistoryEntry{}, err
	}
	defer tx.Rollback()

	var maxVer int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM policy_history WHERE scope = ?`, p.Scope).Scan(&maxVer); err != nil {
		return PolicyHistoryEntry{}, err
	}

	now := time.Now().UTC()
	stored := clonePolicy(p)
	stored.Version = maxVer + 1
	if stored.ID == "" {
		stored.ID = fmt.Sprintf("policy-%s", stored.Scope)
	}
	if stored.UpdatedAt.IsZero() {
		stored.UpdatedAt = now
	} else {
		stored.UpdatedAt = stored.UpdatedAt.UTC()
	}

	entry, err := insertHistoryRow(ctx, tx, stored, actor, reason, nil, now)
	if err != nil {
		return PolicyHistoryEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return PolicyHistoryEntry{}, err
	}
	return entry, nil
}

// ListPolicyHistory returns ordered immutable audit records for scope.
// If scope is empty, records for all scopes are returned ordered by scope and version.
func ListPolicyHistory(ctx context.Context, db *sql.DB, scope string) ([]PolicyHistoryEntry, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	return QueryPolicyHistory(ctx, db, scope)
}

// QueryPolicyHistory reads audit records through a database or an existing transaction.
func QueryPolicyHistory(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, scope string) ([]PolicyHistoryEntry, error) {

	var rows *sql.Rows
	var err error
	if scope == "" {
		rows, err = db.QueryContext(ctx, `
			SELECT id, policy_id, scope, version, snapshot_json, snapshot_sha256,
				actor, reason, rollback_from_version, created_at
			FROM policy_history
			ORDER BY scope ASC, version ASC`)
	} else {
		rows, err = db.QueryContext(ctx, `
			SELECT id, policy_id, scope, version, snapshot_json, snapshot_sha256,
				actor, reason, rollback_from_version, created_at
			FROM policy_history
			WHERE scope = ?
			ORDER BY version ASC`, scope)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PolicyHistoryEntry
	for rows.Next() {
		entry, err := scanHistoryRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// RollbackPolicy restores targetVersion's policy settings for scope by appending
// a NEW incremented version record. Prior audit records are never modified or deleted.
func RollbackPolicy(ctx context.Context, db *sql.DB, scope string, targetVersion int, actor, reason string) (PolicyHistoryEntry, error) {
	if db == nil {
		return PolicyHistoryEntry{}, ErrNilDB
	}
	if scope == "" {
		return PolicyHistoryEntry{}, ErrEmptyScope
	}
	if targetVersion <= 0 {
		return PolicyHistoryEntry{}, fmt.Errorf("%w: %d", ErrPolicyVersionNotFound, targetVersion)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return PolicyHistoryEntry{}, err
	}
	defer tx.Rollback()

	var snapJSON, snapSHA string
	err = tx.QueryRowContext(ctx, `
		SELECT snapshot_json, snapshot_sha256
		FROM policy_history
		WHERE scope = ? AND version = ?`, scope, targetVersion).Scan(&snapJSON, &snapSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return PolicyHistoryEntry{}, fmt.Errorf("%w: scope=%s version=%d", ErrPolicyVersionNotFound, scope, targetVersion)
	}
	if err != nil {
		return PolicyHistoryEntry{}, err
	}

	if !verifyHexSHA256([]byte(snapJSON), snapSHA) {
		return PolicyHistoryEntry{}, fmt.Errorf("%w: scope=%s version=%d", ErrSnapshotTampered, scope, targetVersion)
	}

	targetPolicy, err := decodeCanonicalPolicy([]byte(snapJSON))
	if err != nil {
		return PolicyHistoryEntry{}, err
	}

	var maxVer int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM policy_history WHERE scope = ?`, scope).Scan(&maxVer); err != nil {
		return PolicyHistoryEntry{}, err
	}

	now := time.Now().UTC()
	restored := clonePolicy(targetPolicy)
	restored.Scope = scope
	restored.Version = maxVer + 1
	restored.UpdatedAt = now

	if reason == "" {
		reason = fmt.Sprintf("rollback to version %d", targetVersion)
	}

	fromVer := targetVersion
	entry, err := insertHistoryRow(ctx, tx, restored, actor, reason, &fromVer, now)
	if err != nil {
		return PolicyHistoryEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return PolicyHistoryEntry{}, err
	}
	return entry, nil
}

// SignPolicySnapshot serializes p into canonical JSON and signs it along with
// signer and validity metadata using Ed25519 with DefaultSnapshotTTL.
func SignPolicySnapshot(p core.Policy, priv ed25519.PrivateKey, signerID string, now time.Time) (SignedPolicySnapshot, error) {
	return SignPolicySnapshotWithTTL(p, priv, signerID, now, DefaultSnapshotTTL)
}

// SignPolicySnapshotWithTTL serializes p into canonical JSON and signs it with
// an explicit positive validity duration.
func SignPolicySnapshotWithTTL(p core.Policy, priv ed25519.PrivateKey, signerID string, now time.Time, ttl time.Duration) (SignedPolicySnapshot, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return SignedPolicySnapshot{}, ErrInvalidKeySize
	}
	if signerID == "" {
		return SignedPolicySnapshot{}, ErrInvalidSigner
	}
	if ttl <= 0 {
		return SignedPolicySnapshot{}, ErrInvalidTTL
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	payload, err := marshalCanonicalPolicy(p)
	if err != nil {
		return SignedPolicySnapshot{}, err
	}
	digest := sha256Hex(payload)
	issuedAt := now
	expiresAt := now.Add(ttl)

	signingBytes, err := marshalCanonicalEnvelope(signerID, issuedAt, expiresAt, digest, payload)
	if err != nil {
		return SignedPolicySnapshot{}, err
	}
	sig := ed25519.Sign(priv, signingBytes)

	return SignedPolicySnapshot{
		Payload:   payload,
		SHA256:    digest,
		SignerID:  signerID,
		IssuedAt:  issuedAt,
		ExpiresAt: expiresAt,
		Signature: sig,
	}, nil
}

// VerifyPolicySnapshot verifies Ed25519 signature integrity, canonical JSON encoding,
// payload SHA-256 digest, and validity window for snap.
func VerifyPolicySnapshot(snap SignedPolicySnapshot, pub ed25519.PublicKey, now time.Time) error {
	if len(pub) != ed25519.PublicKeySize {
		return ErrInvalidKeySize
	}
	if len(snap.Signature) != ed25519.SignatureSize {
		return ErrInvalidSignature
	}
	if snap.SignerID == "" {
		return ErrInvalidSigner
	}
	if snap.IssuedAt.IsZero() || snap.ExpiresAt.IsZero() || !snap.ExpiresAt.After(snap.IssuedAt) {
		return ErrInvalidSignature
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if now.Before(snap.IssuedAt) {
		return ErrSnapshotNotYetValid
	}
	if !now.Before(snap.ExpiresAt) {
		return ErrSnapshotExpired
	}
	if !verifyHexSHA256(snap.Payload, snap.SHA256) {
		return ErrSnapshotTampered
	}

	if _, err := decodeCanonicalPolicy(snap.Payload); err != nil {
		return err
	}

	signingBytes, err := marshalCanonicalEnvelope(snap.SignerID, snap.IssuedAt.UTC(), snap.ExpiresAt.UTC(), snap.SHA256, snap.Payload)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, signingBytes, snap.Signature) {
		return ErrInvalidSignature
	}
	return nil
}

func insertHistoryRow(ctx context.Context, tx *sql.Tx, p core.Policy, actor, reason string, rollbackFrom *int, now time.Time) (PolicyHistoryEntry, error) {
	payload, err := marshalCanonicalPolicy(p)
	if err != nil {
		return PolicyHistoryEntry{}, err
	}
	digest := sha256Hex(payload)
	id, err := newHistoryID()
	if err != nil {
		return PolicyHistoryEntry{}, err
	}

	var rb sql.NullInt64
	if rollbackFrom != nil {
		rb = sql.NullInt64{Int64: int64(*rollbackFrom), Valid: true}
	}

	createdStr := now.UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO policy_history(id, policy_id, scope, version, snapshot_json, snapshot_sha256,
			actor, reason, rollback_from_version, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, p.ID, p.Scope, p.Version, string(payload), digest, actor, reason, rb, createdStr,
	); err != nil {
		return PolicyHistoryEntry{}, err
	}

	return PolicyHistoryEntry{
		ID:                  id,
		PolicyID:            p.ID,
		Scope:               p.Scope,
		Version:             p.Version,
		Policy:              clonePolicy(p),
		SnapshotJSON:        string(payload),
		SnapshotSHA256:      digest,
		Actor:               actor,
		Reason:              reason,
		RollbackFromVersion: rollbackFrom,
		CreatedAt:           now.UTC(),
	}, nil
}

func scanHistoryRow(rows *sql.Rows) (PolicyHistoryEntry, error) {
	var e PolicyHistoryEntry
	var rb sql.NullInt64
	var createdStr string
	if err := rows.Scan(
		&e.ID, &e.PolicyID, &e.Scope, &e.Version, &e.SnapshotJSON, &e.SnapshotSHA256,
		&e.Actor, &e.Reason, &rb, &createdStr,
	); err != nil {
		return PolicyHistoryEntry{}, err
	}
	if !verifyHexSHA256([]byte(e.SnapshotJSON), e.SnapshotSHA256) {
		return PolicyHistoryEntry{}, fmt.Errorf("%w: scope=%s version=%d", ErrSnapshotTampered, e.Scope, e.Version)
	}
	pol, err := decodeCanonicalPolicy([]byte(e.SnapshotJSON))
	if err != nil {
		return PolicyHistoryEntry{}, err
	}
	e.Policy = pol
	if rb.Valid {
		v := int(rb.Int64)
		e.RollbackFromVersion = &v
	}
	t, err := time.Parse(time.RFC3339Nano, createdStr)
	if err != nil {
		return PolicyHistoryEntry{}, err
	}
	e.CreatedAt = t
	return e, nil
}

func marshalCanonicalPolicy(p core.Policy) ([]byte, error) {
	actions := normalizeSortedSlice(p.ForbiddenActions)
	terms := normalizeSortedSlice(p.ForbiddenTerms)
	prefer := make([]string, len(p.PreferOrder))
	copy(prefer, p.PreferOrder)

	updated := ""
	if !p.UpdatedAt.IsZero() {
		updated = p.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}

	cp := canonicalPolicy{
		ID:               p.ID,
		Scope:            p.Scope,
		Version:          p.Version,
		AllowUpload:      p.AllowUpload,
		AllowPaidCall:    p.AllowPaidCall,
		AllowDownload:    p.AllowDownload,
		LocalOnly:        p.LocalOnly,
		BudgetCapCents:   p.BudgetCapCents,
		ForbiddenActions: actions,
		ForbiddenTerms:   terms,
		PreferOrder:      prefer,
		UpdatedAt:        updated,
	}
	return json.Marshal(cp)
}

func decodeCanonicalPolicy(raw []byte) (core.Policy, error) {
	if len(raw) == 0 {
		return core.Policy{}, ErrNonCanonicalPayload
	}
	var cp canonicalPolicy
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cp); err != nil {
		return core.Policy{}, fmt.Errorf("%w: %v", ErrNonCanonicalPayload, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return core.Policy{}, fmt.Errorf("%w: trailing content", ErrNonCanonicalPayload)
	}

	var updated time.Time
	if cp.UpdatedAt != "" {
		t, err := time.Parse(time.RFC3339Nano, cp.UpdatedAt)
		if err != nil {
			return core.Policy{}, fmt.Errorf("%w: invalid updated_at: %v", ErrNonCanonicalPayload, err)
		}
		updated = t.UTC()
	}

	p := core.Policy{
		ID:               cp.ID,
		Scope:            cp.Scope,
		Version:          cp.Version,
		AllowUpload:      cp.AllowUpload,
		AllowPaidCall:    cp.AllowPaidCall,
		AllowDownload:    cp.AllowDownload,
		LocalOnly:        cp.LocalOnly,
		BudgetCapCents:   cp.BudgetCapCents,
		ForbiddenActions: cp.ForbiddenActions,
		ForbiddenTerms:   cp.ForbiddenTerms,
		PreferOrder:      cp.PreferOrder,
		UpdatedAt:        updated,
	}

	recanonical, err := marshalCanonicalPolicy(p)
	if err != nil {
		return core.Policy{}, err
	}
	if !bytes.Equal(raw, recanonical) {
		return core.Policy{}, ErrNonCanonicalPayload
	}
	return p, nil
}

func marshalCanonicalEnvelope(signerID string, issuedAt, expiresAt time.Time, payloadSHA string, payload []byte) ([]byte, error) {
	env := canonicalEnvelope{
		SignerID:  signerID,
		IssuedAt:  issuedAt.UTC().Format(time.RFC3339Nano),
		ExpiresAt: expiresAt.UTC().Format(time.RFC3339Nano),
		SHA256:    payloadSHA,
		Payload:   string(payload),
	}
	return json.Marshal(env)
}

func normalizeSortedSlice(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	sort.Strings(out)
	return out
}

func clonePolicy(p core.Policy) core.Policy {
	out := p
	if p.ForbiddenActions != nil {
		out.ForbiddenActions = append([]string(nil), p.ForbiddenActions...)
	}
	if p.ForbiddenTerms != nil {
		out.ForbiddenTerms = append([]string(nil), p.ForbiddenTerms...)
	}
	if p.PreferOrder != nil {
		out.PreferOrder = append([]string(nil), p.PreferOrder...)
	}
	return out
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func verifyHexSHA256(data []byte, expectedHex string) bool {
	if len(expectedHex) != sha256.Size*2 {
		return false
	}
	actual := sha256Hex(data)
	return subtle.ConstantTimeCompare([]byte(actual), []byte(expectedHex)) == 1
}

func newHistoryID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "ph-" + hex.EncodeToString(b[:]), nil
}
