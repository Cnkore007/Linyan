package policy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	_ "modernc.org/sqlite"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestPolicyHistoryImmutableAndRollback(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	// EnsureHistorySchema must be idempotent.
	if err := EnsureHistorySchema(ctx, db); err != nil {
		t.Fatalf("first EnsureHistorySchema failed: %v", err)
	}
	if err := EnsureHistorySchema(ctx, db); err != nil {
		t.Fatalf("second EnsureHistorySchema failed: %v", err)
	}

	p1 := core.Policy{
		ID:               "pol-personal",
		Scope:            string(core.ScopePersonal),
		AllowUpload:      false,
		AllowPaidCall:    false,
		AllowDownload:    false,
		LocalOnly:        true,
		BudgetCapCents:   0,
		ForbiddenActions: []string{"send_email", "publish"},
		ForbiddenTerms:   []string{"SECRET"},
		PreferOrder:      []string{"local", "manual"},
		UpdatedAt:        time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC),
	}
	e1, err := RecordPolicyVersion(ctx, db, p1, "user:alice", "initial safe baseline")
	if err != nil {
		t.Fatalf("RecordPolicyVersion v1: %v", err)
	}
	if e1.Version != 1 {
		t.Fatalf("expected version 1, got %d", e1.Version)
	}

	p2 := p1
	p2.AllowUpload = true
	p2.LocalOnly = false
	p2.BudgetCapCents = 500
	p2.ForbiddenActions = []string{"publish"}
	p2.UpdatedAt = time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)
	e2, err := RecordPolicyVersion(ctx, db, p2, "user:alice", "temporary upload allowance")
	if err != nil {
		t.Fatalf("RecordPolicyVersion v2: %v", err)
	}
	if e2.Version != 2 {
		t.Fatalf("expected version 2, got %d", e2.Version)
	}

	// Database triggers must prevent UPDATE and DELETE on audit history.
	if _, err := db.ExecContext(ctx, `UPDATE policy_history SET reason = 'tampered' WHERE version = 1`); err == nil {
		t.Fatalf("expected UPDATE on policy_history to fail")
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM policy_history WHERE version = 1`); err == nil {
		t.Fatalf("expected DELETE on policy_history to fail")
	}

	// Rollback restores v1 settings as v3 without erasing v1 or v2.
	e3, err := RollbackPolicy(ctx, db, string(core.ScopePersonal), 1, "user:bob", "revert temporary upload")
	if err != nil {
		t.Fatalf("RollbackPolicy: %v", err)
	}
	if e3.Version != 3 {
		t.Fatalf("expected rollback version 3, got %d", e3.Version)
	}
	if e3.RollbackFromVersion == nil || *e3.RollbackFromVersion != 1 {
		t.Fatalf("expected rollback_from_version=1, got %v", e3.RollbackFromVersion)
	}
	if e3.Reason != "revert temporary upload" {
		t.Fatalf("unexpected rollback reason: %q", e3.Reason)
	}
	if !e3.Policy.LocalOnly || e3.Policy.AllowUpload || e3.Policy.BudgetCapCents != 0 {
		t.Fatalf("rollback did not restore v1 boundaries: %+v", e3.Policy)
	}
	if len(e3.Policy.ForbiddenActions) != 2 || e3.Policy.ForbiddenActions[0] != "publish" || e3.Policy.ForbiddenActions[1] != "send_email" {
		t.Fatalf("unexpected restored ForbiddenActions: %v", e3.Policy.ForbiddenActions)
	}
	// PreferOrder order must be preserved, not sorted.
	if len(e3.Policy.PreferOrder) != 2 || e3.Policy.PreferOrder[0] != "local" || e3.Policy.PreferOrder[1] != "manual" {
		t.Fatalf("unexpected restored PreferOrder: %v", e3.Policy.PreferOrder)
	}

	history, err := ListPolicyHistory(ctx, db, string(core.ScopePersonal))
	if err != nil {
		t.Fatalf("ListPolicyHistory: %v", err)
	}
	if len(history) != 3 {
		t.Fatalf("expected 3 preserved audit records, got %d", len(history))
	}
	for i, want := range []int{1, 2, 3} {
		if history[i].Version != want {
			t.Fatalf("history[%d].Version=%d, want %d", i, history[i].Version, want)
		}
	}

	// Non-existent target version returns ErrPolicyVersionNotFound.
	if _, err := RollbackPolicy(ctx, db, string(core.ScopePersonal), 99, "user:bob", "missing"); !errors.Is(err, ErrPolicyVersionNotFound) {
		t.Fatalf("expected ErrPolicyVersionNotFound, got %v", err)
	}

	// Scope isolation: another scope starts at version 1.
	eOther, err := RecordPolicyVersion(ctx, db, core.Policy{
		Scope:     "project:alpha",
		LocalOnly: true,
	}, "user:alice", "project policy")
	if err != nil {
		t.Fatalf("RecordPolicyVersion project:alpha: %v", err)
	}
	if eOther.Version != 1 {
		t.Fatalf("expected version 1 for project:alpha, got %d", eOther.Version)
	}
	alphaHist, err := ListPolicyHistory(ctx, db, "project:alpha")
	if err != nil {
		t.Fatal(err)
	}
	if len(alphaHist) != 1 {
		t.Fatalf("expected 1 record for project:alpha, got %d", len(alphaHist))
	}
}

func TestSignedPolicySnapshotVerificationAndTampering(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 27, 6, 0, 0, 0, time.UTC)
	pol := core.Policy{
		ID:               "pol-1",
		Scope:            "project:linyan",
		Version:          3,
		AllowUpload:      false,
		AllowPaidCall:    false,
		AllowDownload:    false,
		LocalOnly:        true,
		BudgetCapCents:   0,
		ForbiddenActions: []string{"send_email", "delete"},
		ForbiddenTerms:   []string{"TOKEN", "SECRET"},
		PreferOrder:      []string{"local", "manual"},
		UpdatedAt:        now,
	}

	snap, err := SignPolicySnapshot(pol, priv, "signer-root-1", now)
	if err != nil {
		t.Fatalf("SignPolicySnapshot: %v", err)
	}

	// Valid verification succeeds at issued time and before expiration.
	if err := VerifyPolicySnapshot(snap, pub, now); err != nil {
		t.Fatalf("VerifyPolicySnapshot at now: %v", err)
	}
	if err := VerifyPolicySnapshot(snap, pub, now.Add(DefaultSnapshotTTL-time.Second)); err != nil {
		t.Fatalf("VerifyPolicySnapshot just before expiry: %v", err)
	}

	// Wrong public key rejected.
	if err := VerifyPolicySnapshot(snap, otherPub, now); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong pubkey, got %v", err)
	}

	// Expired snapshot rejected at exact expiry and after.
	if err := VerifyPolicySnapshot(snap, pub, now.Add(DefaultSnapshotTTL)); !errors.Is(err, ErrSnapshotExpired) {
		t.Fatalf("expected ErrSnapshotExpired at expiry, got %v", err)
	}
	if err := VerifyPolicySnapshot(snap, pub, now.Add(DefaultSnapshotTTL+time.Hour)); !errors.Is(err, ErrSnapshotExpired) {
		t.Fatalf("expected ErrSnapshotExpired after expiry, got %v", err)
	}

	// Future issued-at rejected.
	if err := VerifyPolicySnapshot(snap, pub, now.Add(-time.Second)); !errors.Is(err, ErrSnapshotNotYetValid) {
		t.Fatalf("expected ErrSnapshotNotYetValid, got %v", err)
	}

	// 1-byte tampering in payload rejected.
	tamperedPayload := snap
	tamperedPayload.Payload = append([]byte(nil), snap.Payload...)
	tamperedPayload.Payload[0] ^= 0x01
	if err := VerifyPolicySnapshot(tamperedPayload, pub, now); err == nil {
		t.Fatalf("expected 1-byte payload tampering to be rejected")
	}

	// 1-byte tampering in signature rejected.
	tamperedSig := snap
	tamperedSig.Signature = append([]byte(nil), snap.Signature...)
	tamperedSig.Signature[len(tamperedSig.Signature)-1] ^= 0x01
	if err := VerifyPolicySnapshot(tamperedSig, pub, now); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for 1-byte signature tampering, got %v", err)
	}

	// 1-byte tampering in signerID rejected.
	tamperedSigner := snap
	tamperedSigner.SignerID = "signer-root-2"
	if err := VerifyPolicySnapshot(tamperedSigner, pub, now); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for signer tampering, got %v", err)
	}

	// Trailing whitespace (non-canonical JSON) rejected even if digest updated.
	nonCanonical := snap
	nonCanonical.Payload = append(append([]byte(nil), snap.Payload...), ' ')
	nonCanonical.SHA256 = sha256Hex(nonCanonical.Payload)
	if err := VerifyPolicySnapshot(nonCanonical, pub, now); !errors.Is(err, ErrNonCanonicalPayload) {
		t.Fatalf("expected ErrNonCanonicalPayload for whitespace tampering, got %v", err)
	}

	// Metadata tampering (extending ExpiresAt) rejected.
	tamperedExp := snap
	tamperedExp.ExpiresAt = snap.ExpiresAt.Add(time.Hour)
	if err := VerifyPolicySnapshot(tamperedExp, pub, now.Add(DefaultSnapshotTTL+time.Minute)); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for expires_at tampering, got %v", err)
	}

	// Invalid key size rejected.
	if _, err := SignPolicySnapshot(pol, ed25519.PrivateKey("short"), "s1", now); !errors.Is(err, ErrInvalidKeySize) {
		t.Fatalf("expected ErrInvalidKeySize, got %v", err)
	}
	if err := VerifyPolicySnapshot(snap, ed25519.PublicKey("short"), now); !errors.Is(err, ErrInvalidKeySize) {
		t.Fatalf("expected ErrInvalidKeySize, got %v", err)
	}
}
