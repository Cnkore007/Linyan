package appliance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/legacy"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestInitFirstBootIdempotentAndHashOnly(t *testing.T) {
	dir := t.TempDir()

	st1, rawCode, err := InitFirstBoot(dir, InitOptions{Version: "0.1.0"})
	if err != nil {
		t.Fatalf("first boot failed: %v", err)
	}
	if !st1.Initialized {
		t.Fatalf("expected Initialized=true")
	}
	if st1.ActiveSlot != SlotA || st1.PreviousSlot != "" {
		t.Fatalf("unexpected initial slots: active=%q prev=%q", st1.ActiveSlot, st1.PreviousSlot)
	}
	if st1.CurrentVersion != "0.1.0" {
		t.Fatalf("expected version 0.1.0, got %q", st1.CurrentVersion)
	}
	if st1.DeviceID == "" {
		t.Fatalf("expected non-empty DeviceID")
	}
	if st1.ListenAddr != DefaultListenAddr {
		t.Fatalf("expected default listen addr %q, got %q", DefaultListenAddr, st1.ListenAddr)
	}
	if !strings.HasPrefix(rawCode, "ly_pair_") {
		t.Fatalf("expected pairing code prefix ly_pair_, got %q", rawCode)
	}
	if st1.PairingCodeHash != HashPairingCode(rawCode) {
		t.Fatalf("stored hash does not match raw pairing code digest")
	}

	// Verify persisted JSON never contains the raw pairing code and uses 0600 perms.
	statePath := filepath.Join(dir, StateFilename)
	rawJSON, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	if strings.Contains(string(rawJSON), rawCode) {
		t.Fatalf("persisted appliance state must NEVER contain raw pairing code")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(statePath)
		if err != nil {
			t.Fatalf("stat state file: %v", err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("expected state file perm 0600, got %o", mode)
		}
	}

	// Second call is strictly idempotent and returns empty pairing code.
	st2, rawCode2, err := InitFirstBoot(dir, InitOptions{Version: "9.9.9"})
	if err != nil {
		t.Fatalf("second init failed: %v", err)
	}
	if rawCode2 != "" {
		t.Fatalf("expected empty pairing code on idempotent call, got %q", rawCode2)
	}
	if st2.DeviceID != st1.DeviceID || st2.PairingCodeHash != st1.PairingCodeHash || !st2.CreatedAt.Equal(st1.CreatedAt) {
		t.Fatalf("idempotent init mutated state: before=%+v after=%+v", st1, st2)
	}
	if st2.CurrentVersion != st1.CurrentVersion {
		t.Fatalf("idempotent init changed version: before=%q after=%q", st1.CurrentVersion, st2.CurrentVersion)
	}

	// Corrupt state file fails closed instead of overwriting.
	corruptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(corruptDir, StateFilename), []byte("{bad-json"), 0o600); err != nil {
		t.Fatalf("write corrupt state: %v", err)
	}
	if _, _, err := InitFirstBoot(corruptDir, InitOptions{}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expected ErrInvalidState on corrupt file, got %v", err)
	}
}

func TestVerifyPairingCodeConstantTime(t *testing.T) {
	dir := t.TempDir()
	st, rawCode, err := InitFirstBoot(dir, InitOptions{})
	if err != nil {
		t.Fatalf("init: %v", err)
	}

	if !VerifyPairingCode(st, rawCode) {
		t.Fatalf("expected valid pairing code to verify")
	}
	if VerifyPairingCode(st, "") {
		t.Fatalf("expected empty pairing code to fail")
	}
	if VerifyPairingCode(st, "ly_pair_wrong") {
		t.Fatalf("expected wrong pairing code to fail")
	}
	if VerifyPairingCode(st, strings.ToUpper(rawCode)) {
		t.Fatalf("expected case-altered pairing code to fail")
	}

	// Stored uppercase SHA-256 hex still verifies cleanly.
	upperHashState := st
	upperHashState.PairingCodeHash = strings.ToUpper(st.PairingCodeHash)
	if !VerifyPairingCode(upperHashState, rawCode) {
		t.Fatalf("expected uppercase hex digest to verify")
	}

	// Empty or malformed stored hash fails closed.
	emptyHashState := st
	emptyHashState.PairingCodeHash = ""
	if VerifyPairingCode(emptyHashState, rawCode) {
		t.Fatalf("expected empty stored hash to fail")
	}
	badHashState := st
	badHashState.PairingCodeHash = "not-valid-hex"
	if VerifyPairingCode(badHashState, rawCode) {
		t.Fatalf("expected malformed stored hash to fail")
	}
}

func TestInitFirstBootNonLoopbackGuard(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:41930", "192.168.1.20:41930", "[::]:41930"} {
		dir := t.TempDir()
		if _, _, err := InitFirstBoot(dir, InitOptions{ListenAddr: addr}); !errors.Is(err, ErrNonLoopbackRequiresPairing) {
			t.Fatalf("addr %q without LAN pairing: expected ErrNonLoopbackRequiresPairing, got %v", addr, err)
		}
		if _, err := os.Stat(filepath.Join(dir, StateFilename)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rejected init for %q must not write state file", addr)
		}
	}

	// Non-loopback succeeds when LAN pairing is explicitly enabled.
	lanDir := t.TempDir()
	st, code, err := InitFirstBoot(lanDir, InitOptions{
		ListenAddr:       "192.168.1.20:41930",
		EnableLANPairing: true,
	})
	if err != nil {
		t.Fatalf("expected LAN pairing init to succeed, got %v", err)
	}
	if !st.LANPairingEnabled || code == "" {
		t.Fatalf("unexpected LAN pairing state: %+v codeLen=%d", st, len(code))
	}

	// Loopback variants succeed without EnableLANPairing.
	for _, addr := range []string{"127.0.0.1:41930", "localhost:41930", "[::1]:41930"} {
		dir := t.TempDir()
		if _, _, err := InitFirstBoot(dir, InitOptions{ListenAddr: addr}); err != nil {
			t.Fatalf("expected loopback addr %q to succeed, got %v", addr, err)
		}
	}
}

func writeTestArtifact(t *testing.T, dir, name string, payload []byte) (string, string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, payload, 0o600); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	sum := sha256.Sum256(payload)
	return p, hex.EncodeToString(sum[:])
}

func TestApplyUpgradeValidationAndBackupFailClosed(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if _, _, err := InitFirstBoot(dir, InitOptions{Version: "0.1.0"}); err != nil {
		t.Fatalf("init: %v", err)
	}

	// Missing artifact fails without mutating state.
	if _, err := ApplyUpgrade(ctx, dir, UpgradeRequest{
		TargetVersion: "0.2.0",
		ArtifactPath:  filepath.Join(dir, "does-not-exist"),
	}); err == nil {
		t.Fatalf("expected error for missing artifact")
	}

	artPath, digest := writeTestArtifact(t, dir, "linyan-0.2.0.bin", []byte("fake-binary-v0.2.0"))

	// SHA-256 mismatch rejects before backup/staging/flip.
	backupCalled := false
	_, err := ApplyUpgrade(ctx, dir, UpgradeRequest{
		TargetVersion:  "0.2.0",
		ArtifactPath:   artPath,
		ExpectedSHA256: strings.Repeat("0", 64),
		PreUpgradeBackup: func(context.Context) error {
			backupCalled = true
			return nil
		},
	})
	if !errors.Is(err, ErrSHA256Mismatch) {
		t.Fatalf("expected ErrSHA256Mismatch, got %v", err)
	}
	if backupCalled {
		t.Fatalf("backup must not run when SHA-256 check fails")
	}

	// Backup failure fails closed without staging or invoking health check.
	healthCalled := false
	_, err = ApplyUpgrade(ctx, dir, UpgradeRequest{
		TargetVersion:  "0.2.0",
		ArtifactPath:   artPath,
		ExpectedSHA256: "sha256:" + digest,
		PreUpgradeBackup: func(context.Context) error {
			return errors.New("disk full")
		},
		HealthCheck: func(context.Context) error {
			healthCalled = true
			return nil
		},
	})
	if !errors.Is(err, ErrBackupFailed) {
		t.Fatalf("expected ErrBackupFailed, got %v", err)
	}
	if healthCalled {
		t.Fatalf("health check must not run when backup fails")
	}
	st, err := LoadState(dir)
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	if st.ActiveSlot != SlotA || st.CurrentVersion != "0.1.0" {
		t.Fatalf("state mutated on failed backup: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(slotDir(dir, SlotB), slotMetaFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("slot b metadata must not be staged when backup fails")
	}
}

func TestApplyUpgradeHealthyAndAutoRollbackAndManualRollback(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if _, _, err := InitFirstBoot(dir, InitOptions{Version: "0.1.0"}); err != nil {
		t.Fatalf("init: %v", err)
	}

	// Manual rollback fails cleanly before any upgrade.
	if _, err := Rollback(dir, "too early"); !errors.Is(err, ErrNoPreviousSlot) {
		t.Fatalf("expected ErrNoPreviousSlot, got %v", err)
	}

	artV2, digestV2 := writeTestArtifact(t, dir, "linyan-0.2.0.bin", []byte("binary-v0.2.0"))

	// Healthy A -> B flip.
	backupRan := false
	res, err := ApplyUpgrade(ctx, dir, UpgradeRequest{
		TargetVersion:  "0.2.0",
		ArtifactPath:   artV2,
		ExpectedSHA256: digestV2,
		PreUpgradeBackup: func(context.Context) error {
			backupRan = true
			return nil
		},
		HealthCheck: func(context.Context) error {
			return nil
		},
	})
	if err != nil {
		t.Fatalf("healthy upgrade failed: %v", err)
	}
	if !backupRan || res.RolledBack {
		t.Fatalf("unexpected upgrade flags: backupRan=%v rolledBack=%v", backupRan, res.RolledBack)
	}
	if res.PreviousSlot != SlotA || res.TargetSlot != SlotB || res.State.ActiveSlot != SlotB || res.State.CurrentVersion != "0.2.0" {
		t.Fatalf("unexpected upgrade result: %+v", res)
	}

	// Verify staged slot metadata on disk.
	metaBytes, err := os.ReadFile(filepath.Join(slotDir(dir, SlotB), slotMetaFilename))
	if err != nil {
		t.Fatalf("read slot b metadata: %v", err)
	}
	var meta SlotMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatalf("unmarshal slot b metadata: %v", err)
	}
	if meta.Version != "0.2.0" || meta.ArtifactSHA256 != digestV2 || meta.Slot != SlotB {
		t.Fatalf("unexpected slot b metadata: %+v", meta)
	}

	// Failing health check triggers automatic rollback B -> A? No, back to B!
	artV3, digestV3 := writeTestArtifact(t, dir, "linyan-0.3.0.bin", []byte("binary-v0.3.0"))
	failRes, err := ApplyUpgrade(ctx, dir, UpgradeRequest{
		TargetVersion:  "0.3.0",
		ArtifactPath:   artV3,
		ExpectedSHA256: digestV3,
		HealthCheck: func(context.Context) error {
			return errors.New("health endpoint 503")
		},
	})
	if !errors.Is(err, ErrHealthCheckRollback) {
		t.Fatalf("expected ErrHealthCheckRollback, got %v", err)
	}
	if !failRes.RolledBack || !strings.Contains(failRes.RollbackReason, "503") {
		t.Fatalf("expected rolled back result with reason, got %+v", failRes)
	}
	afterFail, err := LoadState(dir)
	if err != nil {
		t.Fatalf("load state after auto rollback: %v", err)
	}
	if afterFail.ActiveSlot != SlotB || afterFail.CurrentVersion != "0.2.0" {
		t.Fatalf("expected restored slot b v0.2.0, got %+v", afterFail)
	}
	if afterFail.PreviousSlot != SlotA || afterFail.PreviousVersion != "0.1.0" {
		t.Fatalf("expected original previous slot a v0.1.0 preserved, got %+v", afterFail)
	}
	if !strings.Contains(afterFail.LastRollbackReason, "503") {
		t.Fatalf("expected LastRollbackReason persisted, got %q", afterFail.LastRollbackReason)
	}

	// Timed-out health check also triggers automatic rollback.
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	toRes, err := ApplyUpgrade(timeoutCtx, dir, UpgradeRequest{
		TargetVersion:  "0.3.1",
		ArtifactPath:   artV3,
		ExpectedSHA256: digestV3,
		HealthCheck: func(hctx context.Context) error {
			<-hctx.Done()
			return hctx.Err()
		},
	})
	if !errors.Is(err, ErrHealthCheckRollback) || !toRes.RolledBack {
		t.Fatalf("expected rollback on health check timeout, got res=%+v err=%v", toRes, err)
	}

	// Manual rollback B -> A succeeds, and clears PreviousSlot.
	rolled, err := Rollback(dir, "operator requested")
	if err != nil {
		t.Fatalf("manual rollback failed: %v", err)
	}
	if rolled.ActiveSlot != SlotA || rolled.CurrentVersion != "0.1.0" || rolled.PreviousSlot != "" {
		t.Fatalf("unexpected state after manual rollback: %+v", rolled)
	}
	if rolled.LastRollbackReason != "operator requested" {
		t.Fatalf("unexpected rollback reason: %q", rolled.LastRollbackReason)
	}
	if _, err := Rollback(dir, "second attempt"); !errors.Is(err, ErrNoPreviousSlot) {
		t.Fatalf("expected ErrNoPreviousSlot after second rollback, got %v", err)
	}

	// Confirm no leftover temporary files in dir.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file found: %s", e.Name())
		}
	}
}

func TestCheckOfflineMigrationReadiness(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer st.Close()

	if err := st.UpsertMemoryNode(ctx, core.MemoryNode{
		ID:        "node-1",
		Version:   1,
		Kind:      core.MemorySemantic,
		Scope:     "project:demo",
		Title:     "离线校验",
		Text:      "切换独立设备前先做离线校验。",
		Confirmed: true,
	}); err != nil {
		t.Fatalf("upsert memory: %v", err)
	}
	if err := st.UpsertTask(ctx, core.Task{
		ID:     "task-1",
		Scope:  "project:demo",
		Title:  "每日汇总",
		Goal:   "生成摘要",
		Kind:   core.TaskKindGeneral,
		Status: core.TaskStatusRunning,
	}); err != nil {
		t.Fatalf("upsert task: %v", err)
	}

	dir := t.TempDir()
	archivePath := filepath.Join(dir, "migrate.linyan")
	passphrase := "offline-readiness-test-passphrase"

	if _, err := legacy.Export(ctx, st, legacy.ExportOptions{
		OutputPath: archivePath,
		Passphrase: passphrase,
		SnapshotID: "snap-appliance-001",
	}); err != nil {
		t.Fatalf("legacy export: %v", err)
	}

	if _, err := CheckOfflineMigrationReadiness(ctx, "", passphrase); err == nil {
		t.Fatalf("expected error for empty archive path")
	}

	if _, err := CheckOfflineMigrationReadiness(ctx, archivePath, "wrong-passphrase"); !errors.Is(err, legacy.ErrWrongPassphrase) {
		t.Fatalf("expected ErrWrongPassphrase, got %v", err)
	}

	rep, err := CheckOfflineMigrationReadiness(ctx, archivePath, passphrase)
	if err != nil {
		t.Fatalf("offline readiness check failed: %v", err)
	}
	if rep == nil || rep.SnapshotID != "snap-appliance-001" {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if !rep.Encrypted || rep.NodeCount != 1 || rep.TaskCount != 1 || len(rep.ReauthItems) == 0 {
		t.Fatalf("unexpected report fields: %+v", rep)
	}

	// Tampered archive is rejected cleanly.
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("read archive: %v", err)
	}
	raw[len(raw)-5] ^= 0xFF
	tampered := filepath.Join(dir, "tampered.linyan")
	if err := os.WriteFile(tampered, raw, 0o600); err != nil {
		t.Fatalf("write tampered archive: %v", err)
	}
	if _, err := CheckOfflineMigrationReadiness(ctx, tampered, passphrase); err == nil {
		t.Fatalf("expected tampered archive to fail readiness check")
	}
}
