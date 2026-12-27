// Package appliance implements Linyan's pure-Go, zero-CGO standalone appliance
// lifecycle core: idempotent first-boot initialization, SHA-256-only pairing
// code verification, atomic state persistence, A/B slot upgrades with automatic
// rollback, and offline .linyan migration readiness checks.
package appliance

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/api"
	"github.com/Cnkore007/Linyan/internal/store"
)

const (
	// StateFilename is the persisted appliance lifecycle state file name.
	StateFilename = "appliance_state.json"

	// DefaultListenAddr is the safe loopback-only default bind address.
	DefaultListenAddr = "127.0.0.1:41930"

	// DefaultVersion is used when InitOptions.Version is not specified.
	DefaultVersion = "0.1.0"

	// SlotA and SlotB identify the two alternating appliance runtime slots.
	SlotA = "a"
	SlotB = "b"

	pairingCodePrefix = "ly_pair_"
	pairingCodeBytes  = 24 // 192 bits of CSPRNG entropy
)

var (
	// ErrNonLoopbackRequiresPairing is returned when a non-loopback listen
	// address is requested without enabling LAN device pairing.
	ErrNonLoopbackRequiresPairing = errors.New("appliance: non-loopback listen address requires LAN pairing enabled")

	// ErrNotInitialized is returned when an operation requires an initialized appliance.
	ErrNotInitialized = errors.New("appliance: appliance is not initialized")

	// ErrInvalidState is returned when persisted appliance state is malformed.
	ErrInvalidState = errors.New("appliance: invalid appliance state")
)

// State represents the persisted lifecycle state of a standalone Linyan appliance.
// Only the SHA-256 hex digest of the one-time pairing code is ever persisted.
type State struct {
	Initialized         bool      `json:"initialized"`
	DeviceID            string    `json:"device_id"`
	ActiveSlot          string    `json:"active_slot"`
	PreviousSlot        string    `json:"previous_slot,omitempty"`
	CurrentVersion      string    `json:"current_version"`
	PreviousVersion     string    `json:"previous_version,omitempty"`
	PairingCodeHash     string    `json:"pairing_code_hash"`
	DataDir             string    `json:"data_dir"`
	ListenAddr          string    `json:"listen_addr,omitempty"`
	LANPairingEnabled   bool      `json:"lan_pairing_enabled,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
	PendingOfflineCheck bool      `json:"pending_offline_check"`
	LastRollbackReason  string    `json:"last_rollback_reason,omitempty"`
}

// InitOptions configures idempotent first-boot initialization.
type InitOptions struct {
	Version          string
	ListenAddr       string
	EnableLANPairing bool
	DeviceID         string
	DataDir          string
}

// HashPairingCode returns the lowercase SHA-256 hex digest of code.
func HashPairingCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// VerifyPairingCode compares code against state.PairingCodeHash in constant time.
func VerifyPairingCode(state State, code string) bool {
	if state.PairingCodeHash == "" || code == "" {
		return false
	}
	expected, err := hex.DecodeString(strings.TrimSpace(state.PairingCodeHash))
	if err != nil || len(expected) != sha256.Size {
		return false
	}
	got := sha256.Sum256([]byte(code))
	return subtle.ConstantTimeCompare(got[:], expected) == 1
}

// InitFirstBoot initializes a standalone appliance directory idempotently.
// On initial creation it generates a CSPRNG one-time pairing code (ly_pair_<hex>),
// persists only its SHA-256 hash in appliance_state.json, and returns the raw
// pairing code once. On subsequent calls when already initialized it returns
// the existing state and an empty pairing code without modifying state.
//
// Anonymous public access is never permitted: ListenAddr defaults to
// 127.0.0.1:41930 and non-loopback addresses are rejected unless
// opts.EnableLANPairing is true.
func InitFirstBoot(dir string, opts InitOptions) (State, string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return State{}, "", errors.New("appliance: directory path required")
	}

	listenAddr := strings.TrimSpace(opts.ListenAddr)
	if listenAddr == "" {
		listenAddr = DefaultListenAddr
	}
	if !api.IsLoopbackAddr(listenAddr) && !opts.EnableLANPairing {
		return State{}, "", fmt.Errorf("%w: %s", ErrNonLoopbackRequiresPairing, listenAddr)
	}

	existing, err := LoadState(dir)
	if err == nil {
		if existing.Initialized {
			return existing, "", nil
		}
		return State{}, "", fmt.Errorf("%w: existing state file is not marked initialized", ErrInvalidState)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return State{}, "", err
	}

	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = DefaultVersion
	}
	deviceID := strings.TrimSpace(opts.DeviceID)
	if deviceID == "" {
		deviceID = store.NewID("app")
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = dir
	}

	for _, sub := range []string{
		dir,
		slotDir(dir, SlotA),
		slotDir(dir, SlotB),
		filepath.Join(dir, "backups"),
	} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			return State{}, "", fmt.Errorf("appliance: mkdir %s: %w", sub, err)
		}
	}

	rawCode, err := generatePairingCode()
	if err != nil {
		return State{}, "", err
	}

	now := time.Now().UTC()
	st := State{
		Initialized:       true,
		DeviceID:          deviceID,
		ActiveSlot:        SlotA,
		CurrentVersion:    version,
		PairingCodeHash:   HashPairingCode(rawCode),
		DataDir:           dataDir,
		ListenAddr:        listenAddr,
		LANPairingEnabled: opts.EnableLANPairing,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if err := saveSlotMeta(dir, SlotMeta{
		Slot:     SlotA,
		Version:  version,
		StagedAt: now,
	}); err != nil {
		return State{}, "", err
	}

	if err := SaveState(dir, st); err != nil {
		return State{}, "", err
	}
	return st, rawCode, nil
}

// LoadState reads and validates appliance_state.json from dir.
func LoadState(dir string) (State, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return State{}, errors.New("appliance: directory path required")
	}
	path := filepath.Join(dir, StateFilename)
	raw, err := os.ReadFile(path)
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return State{}, fmt.Errorf("%w: %v", ErrInvalidState, err)
	}
	if st.Initialized && !isValidSlot(st.ActiveSlot) {
		return State{}, fmt.Errorf("%w: invalid active slot %q", ErrInvalidState, st.ActiveSlot)
	}
	if st.PreviousSlot != "" && !isValidSlot(st.PreviousSlot) {
		return State{}, fmt.Errorf("%w: invalid previous slot %q", ErrInvalidState, st.PreviousSlot)
	}
	return st, nil
}

// SaveState atomically persists st to appliance_state.json with 0600 permissions
// using a temp file, fsync, and rename.
func SaveState(dir string, st State) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return errors.New("appliance: directory path required")
	}
	if st.Initialized && !isValidSlot(st.ActiveSlot) {
		return fmt.Errorf("%w: invalid active slot %q", ErrInvalidState, st.ActiveSlot)
	}
	if st.PreviousSlot != "" && !isValidSlot(st.PreviousSlot) {
		return fmt.Errorf("%w: invalid previous slot %q", ErrInvalidState, st.PreviousSlot)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("appliance: marshal state: %w", err)
	}
	data = append(data, '\n')
	return atomicWriteFile(filepath.Join(dir, StateFilename), data, 0o600)
}

func generatePairingCode() (string, error) {
	buf := make([]byte, pairingCodeBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("appliance: generate pairing code: %w", err)
	}
	return pairingCodePrefix + hex.EncodeToString(buf), nil
}

func isValidSlot(slot string) bool {
	return slot == SlotA || slot == SlotB
}

func inactiveSlot(active string) string {
	if active == SlotA {
		return SlotB
	}
	return SlotA
}

func slotDir(dir, slot string) string {
	return filepath.Join(dir, "slots", slot)
}

func atomicWriteFile(targetPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("appliance: mkdir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".appliance-*.tmp")
	if err != nil {
		return fmt.Errorf("appliance: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("appliance: chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("appliance: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("appliance: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("appliance: close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("appliance: rename temp file: %w", err)
	}
	cleanup = false

	// Best-effort parent directory fsync; ignored on platforms/filesystems that reject dir sync.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
