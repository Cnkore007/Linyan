package legacy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/keychain"
)

type backupTestKeychain struct {
	available bool
	value     string
}

func (k *backupTestKeychain) Available() bool { return k.available }
func (k *backupTestKeychain) Get(string) (string, error) {
	if k.value == "" {
		return "", keychain.ErrNotFound
	}
	return k.value, nil
}
func (k *backupTestKeychain) Put(_, value string) error { k.value = value; return nil }
func (k *backupTestKeychain) Delete(string) error       { k.value = ""; return nil }

func TestScheduledBackupRestartOverlapAndCredentialFailure(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "linyan.sqlite")
	st := openBackupTestStore(t, path)
	keychain := &backupTestKeychain{available: true}
	manager := NewBackupManager(st, dir, keychain)
	start := time.Date(2025, 1, 1, 13, 0, 0, 0, time.UTC)
	status, err := manager.Status(ctx)
	if err != nil || status.Enabled || status.IntervalMinutes != DefaultBackupInterval {
		t.Fatalf("incorrect default settings: %+v %v", status, err)
	}
	config := BackupConfig{Enabled: true, IntervalMinutes: 1}
	if _, err := manager.Update(ctx, config, nil, start); !errors.Is(err, errBackupCredential) {
		t.Fatalf("enabled scheduling without a credential: %v", err)
	}
	passphrase := "scheduled fixture passphrase"
	status, err = manager.Update(ctx, config, &passphrase, start)
	if err != nil || !status.Enabled || !status.PassphraseConfigured {
		t.Fatalf("could not enable scheduling: %+v %v", status, err)
	}
	var raw string
	if err := st.DB().QueryRowContext(ctx, `SELECT settings_json FROM legacy_backup_settings WHERE id=1`).Scan(&raw); err != nil || strings.Contains(raw, passphrase) {
		t.Fatalf("settings exposed credential or failed to persist: %v", err)
	}

	secondStore := openBackupTestStore(t, path)
	manager = NewBackupManager(secondStore, dir, keychain)
	due := start.Add(time.Minute)
	lock, locked, err := manager.tryLock()
	if err != nil || !locked {
		t.Fatalf("lock: %v %v", locked, err)
	}
	if err := manager.RunDue(ctx, due); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Update(ctx, config, nil, due); !errors.Is(err, ErrBackupBusy) {
		t.Fatalf("settings did not honor active backup lock: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	keychain.available = false
	if err := manager.RunDue(ctx, due); !errors.Is(err, errBackupCredential) {
		t.Fatalf("saved without Keychain: %v", err)
	}
	if files, err := os.ReadDir(status.Directory); err != nil || len(files) != 0 {
		t.Fatalf("created output while disabled or locked: %v %v", files, err)
	}
	if status, err := manager.Status(ctx); err != nil || status.LastError == "" || status.PassphraseConfigured {
		t.Fatalf("credential error not reported: %+v %v", status, err)
	}
	keychain.available = true
	state, err := manager.load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := manager.publish(ctx, state) // simulate termination immediately after successful publication
	if err != nil {
		t.Fatal(err)
	}
	manager = NewBackupManager(st, dir, keychain)
	if err := manager.RunDue(ctx, *state.RetryAt); err != nil {
		t.Fatal(err)
	}
	status, err = manager.Status(ctx)
	if err != nil || status.LastArchivePath != archive || status.LastSuccessAt == "" || status.LastError != "" {
		t.Fatalf("could not reconcile published archive: %+v %v", status, err)
	}
	if files, err := os.ReadDir(status.Directory); err != nil || len(files) != 1 {
		t.Fatalf("worker duplicated publication: %v %v", files, err)
	}
	if _, err := Inspect(ctx, archive, "", nil); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("scheduled backup was not encrypted: %v", err)
	}
	config.Enabled = false
	if status, err := manager.Update(ctx, config, nil, due.Add(time.Minute)); err != nil || status.Enabled || status.NextRunAt != "" {
		t.Fatalf("disable failed: %+v %v", status, err)
	}
}
