package appliance

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/legacy"
)

const slotMetaFilename = "metadata.json"

var (
	// ErrSHA256Mismatch is returned when an upgrade artifact's digest does not match ExpectedSHA256.
	ErrSHA256Mismatch = errors.New("appliance: artifact SHA-256 mismatch")

	// ErrBackupFailed is returned when PreUpgradeBackup fails before slot staging.
	ErrBackupFailed = errors.New("appliance: pre-upgrade backup failed")

	// ErrHealthCheckRollback is returned when post-flip HealthCheck fails and state was rolled back.
	ErrHealthCheckRollback = errors.New("appliance: health check failed; automatically rolled back")

	// ErrNoPreviousSlot is returned when manual rollback is requested with no previous slot recorded.
	ErrNoPreviousSlot = errors.New("appliance: no previous slot available for rollback")
)

// SlotMeta records metadata staged into an A/B slot.
type SlotMeta struct {
	Slot           string    `json:"slot"`
	Version        string    `json:"version"`
	ArtifactPath   string    `json:"artifact_path,omitempty"`
	ArtifactSHA256 string    `json:"artifact_sha256,omitempty"`
	ArtifactBytes  int64     `json:"artifact_bytes,omitempty"`
	StagedAt       time.Time `json:"staged_at"`
}

// UpgradeRequest describes an A/B appliance upgrade attempt.
type UpgradeRequest struct {
	TargetVersion    string
	ArtifactPath     string
	ExpectedSHA256   string
	HealthCheck      func(ctx context.Context) error
	PreUpgradeBackup func(ctx context.Context) error
}

// UpgradeResult summarizes the outcome of ApplyUpgrade.
type UpgradeResult struct {
	State           State  `json:"state"`
	PreviousSlot    string `json:"previous_slot"`
	TargetSlot      string `json:"target_slot"`
	PreviousVersion string `json:"previous_version"`
	TargetVersion   string `json:"target_version"`
	ArtifactSHA256  string `json:"artifact_sha256"`
	RolledBack      bool   `json:"rolled_back"`
	RollbackReason  string `json:"rollback_reason,omitempty"`
}

// ApplyUpgrade validates the artifact (existence and optional SHA-256 digest),
// runs optional PreUpgradeBackup (failing closed on error), stages metadata into
// the inactive slot, atomically flips ActiveSlot, and runs HealthCheck(ctx).
// If HealthCheck fails or times out, ActiveSlot is automatically rolled back to
// the previous slot and LastRollbackReason is persisted.
func ApplyUpgrade(ctx context.Context, dir string, req UpgradeRequest) (UpgradeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return UpgradeResult{}, err
	}

	st, err := LoadState(dir)
	if err != nil {
		return UpgradeResult{}, err
	}
	if !st.Initialized {
		return UpgradeResult{}, ErrNotInitialized
	}

	targetVersion := strings.TrimSpace(req.TargetVersion)
	if targetVersion == "" {
		return UpgradeResult{}, errors.New("appliance: target version required")
	}
	artifactPath := strings.TrimSpace(req.ArtifactPath)
	if artifactPath == "" {
		return UpgradeResult{}, errors.New("appliance: artifact path required")
	}

	actualSHA, artifactBytes, err := hashFileSHA256(artifactPath)
	if err != nil {
		return UpgradeResult{}, fmt.Errorf("appliance: inspect artifact: %w", err)
	}

	expectedSHA := normalizeSHA256(req.ExpectedSHA256)
	if expectedSHA != "" {
		if len(expectedSHA) != sha256.Size*2 || subtle.ConstantTimeCompare([]byte(actualSHA), []byte(expectedSHA)) != 1 {
			return UpgradeResult{}, fmt.Errorf("%w: expected %s, got %s", ErrSHA256Mismatch, expectedSHA, actualSHA)
		}
	}

	// Fail closed if pre-upgrade backup hook errors.
	if req.PreUpgradeBackup != nil {
		if err := req.PreUpgradeBackup(ctx); err != nil {
			return UpgradeResult{}, fmt.Errorf("%w: %v", ErrBackupFailed, err)
		}
	}

	origPrevSlot := st.PreviousSlot
	origPrevVersion := st.PreviousVersion
	prevSlot := st.ActiveSlot
	prevVersion := st.CurrentVersion
	targetSlot := inactiveSlot(prevSlot)
	now := time.Now().UTC()

	// Stage metadata into the inactive slot before flipping state.
	if err := saveSlotMeta(dir, SlotMeta{
		Slot:           targetSlot,
		Version:        targetVersion,
		ArtifactPath:   artifactPath,
		ArtifactSHA256: actualSHA,
		ArtifactBytes:  artifactBytes,
		StagedAt:       now,
	}); err != nil {
		return UpgradeResult{}, err
	}

	// Atomically flip ActiveSlot to the newly staged slot.
	st.PreviousSlot = prevSlot
	st.PreviousVersion = prevVersion
	st.ActiveSlot = targetSlot
	st.CurrentVersion = targetVersion
	st.LastRollbackReason = ""
	st.UpdatedAt = now
	if err := SaveState(dir, st); err != nil {
		return UpgradeResult{}, err
	}

	res := UpgradeResult{
		State:           st,
		PreviousSlot:    prevSlot,
		TargetSlot:      targetSlot,
		PreviousVersion: prevVersion,
		TargetVersion:   targetVersion,
		ArtifactSHA256:  actualSHA,
	}

	// Run post-flip health check; automatically roll back on failure or timeout.
	if req.HealthCheck != nil {
		hcErr := req.HealthCheck(ctx)
		if hcErr == nil {
			hcErr = ctx.Err()
		}
		if hcErr != nil {
			reason := hcErr.Error()
			st.ActiveSlot = prevSlot
			st.CurrentVersion = prevVersion
			st.PreviousSlot = origPrevSlot
			st.PreviousVersion = origPrevVersion
			st.LastRollbackReason = reason
			st.UpdatedAt = time.Now().UTC()

			res.State = st
			res.RolledBack = true
			res.RollbackReason = reason

			if saveErr := SaveState(dir, st); saveErr != nil {
				return res, fmt.Errorf("%w: %v (also failed saving rollback state: %v)", ErrHealthCheckRollback, hcErr, saveErr)
			}
			return res, fmt.Errorf("%w: %v", ErrHealthCheckRollback, hcErr)
		}
	}

	return res, nil
}

// Rollback manually rolls the appliance back to PreviousSlot and clears
// PreviousSlot so repeated calls fail cleanly instead of bouncing back to a
// suspect slot.
func Rollback(dir, reason string) (State, error) {
	st, err := LoadState(dir)
	if err != nil {
		return State{}, err
	}
	if !st.Initialized {
		return State{}, ErrNotInitialized
	}
	if st.PreviousSlot == "" || !isValidSlot(st.PreviousSlot) || st.PreviousSlot == st.ActiveSlot {
		return State{}, ErrNoPreviousSlot
	}

	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "manual rollback"
	}

	st.ActiveSlot = st.PreviousSlot
	st.CurrentVersion = st.PreviousVersion
	st.PreviousSlot = ""
	st.PreviousVersion = ""
	st.LastRollbackReason = reason
	st.UpdatedAt = time.Now().UTC()

	if err := SaveState(dir, st); err != nil {
		return State{}, err
	}
	return st, nil
}

// CheckOfflineMigrationReadiness verifies a .linyan archive offline via
// internal/legacy.Inspect without opening or mutating any live database.
func CheckOfflineMigrationReadiness(ctx context.Context, archivePath, passphrase string) (*legacy.InspectReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	archivePath = strings.TrimSpace(archivePath)
	if archivePath == "" {
		return nil, errors.New("appliance: archive path required")
	}

	rep, err := legacy.Inspect(ctx, archivePath, passphrase, nil)
	if err != nil {
		return nil, err
	}
	if rep.Format != "" && rep.Format != legacy.FormatName {
		return nil, fmt.Errorf("appliance: unexpected archive format %q", rep.Format)
	}
	if len(rep.ReauthItems) == 0 {
		return nil, errors.New("appliance: archive inspect report missing safe reauth/paused confirmation items")
	}
	return &rep, nil
}

func saveSlotMeta(dir string, meta SlotMeta) error {
	if !isValidSlot(meta.Slot) {
		return fmt.Errorf("%w: invalid slot %q", ErrInvalidState, meta.Slot)
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("appliance: marshal slot metadata: %w", err)
	}
	data = append(data, '\n')
	return atomicWriteFile(filepath.Join(slotDir(dir, meta.Slot), slotMetaFilename), data, 0o600)
}

func hashFileSHA256(path string) (string, int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, errors.New("artifact path is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func normalizeSHA256(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.TrimPrefix(s, "sha256:")
}
