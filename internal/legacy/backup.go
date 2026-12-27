package legacy

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/Cnkore007/Linyan/internal/keychain"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/gofrs/flock"
)

const (
	DefaultBackupInterval = 1440
	MaxBackupInterval     = 525600
)

var scheduleIDPattern = regexp.MustCompile(`^schedule-[0-9]+-[a-f0-9]{12}$`)

var ErrBackupBusy = errors.New("legacy: a scheduled backup is currently running")

var errBackupCredential = errors.New("legacy: scheduled backup passphrase is unavailable in Keychain")

type BackupConfig struct {
	Enabled         bool   `json:"enabled"`
	Directory       string `json:"directory"`
	IntervalMinutes int    `json:"interval_minutes"`
}

type BackupStatus struct {
	BackupConfig
	LastSuccessAt        string `json:"last_success_at,omitempty"`
	LastArchivePath      string `json:"last_archive_path,omitempty"`
	LastError            string `json:"last_error,omitempty"`
	NextRunAt            string `json:"next_run_at,omitempty"`
	PassphraseConfigured bool   `json:"passphrase_configured"`
	KeychainAvailable    bool   `json:"keychain_available"`
}

type backupState struct {
	BackupConfig
	LastSuccessAt   *time.Time `json:"last_success_at,omitempty"`
	LastArchivePath string     `json:"last_archive_path,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	NextRunAt       *time.Time `json:"next_run_at,omitempty"`
	RetryAt         *time.Time `json:"retry_at,omitempty"`
	ScheduleID      string     `json:"schedule_id,omitempty"`
}

type BackupManager struct {
	store      *store.Store
	keys       keychain.Store
	account    string
	lockPath   string
	defaultDir string
}

func NewBackupManager(st *store.Store, dataDir string, keys keychain.Store) *BackupManager {
	defaultDir, _ := filepath.Abs(filepath.Join(dataDir, "backups"))
	profile := st.Path()
	if profile == "" || profile == ":memory:" {
		profile = filepath.Join(dataDir, "linyan.sqlite")
	}
	profile, _ = filepath.Abs(profile)
	digest := sha256.Sum256([]byte(profile))
	return &BackupManager{
		store: st, keys: keys, defaultDir: defaultDir,
		account:  "schedule-" + hex.EncodeToString(digest[:]),
		lockPath: profile + ".backup.lock",
	}
}

func (m *BackupManager) load(ctx context.Context) (backupState, error) {
	state := backupState{BackupConfig: BackupConfig{Directory: m.defaultDir, IntervalMinutes: DefaultBackupInterval}}
	var stored string
	err := m.store.DB().QueryRowContext(ctx, `SELECT settings_json FROM legacy_backup_settings WHERE id = 1`).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return backupState{}, err
	}
	if err := json.Unmarshal([]byte(stored), &state); err != nil {
		return backupState{}, err
	}
	return state, nil
}

func (m *BackupManager) save(ctx context.Context, state backupState) error {
	value, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = m.store.DB().ExecContext(ctx, `INSERT INTO legacy_backup_settings(id, settings_json) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET settings_json=excluded.settings_json`, string(value))
	return err
}

func (m *BackupManager) passphrase() (string, error) {
	if !m.keys.Available() {
		return "", errBackupCredential
	}
	passphrase, err := m.keys.Get(m.account)
	if err != nil || passphrase == "" {
		return "", errBackupCredential
	}
	return passphrase, nil
}

func (m *BackupManager) status(state backupState) BackupStatus {
	_, keyErr := m.passphrase()
	status := BackupStatus{
		BackupConfig: state.BackupConfig, LastArchivePath: state.LastArchivePath, LastError: state.LastError,
		KeychainAvailable: m.keys.Available(), PassphraseConfigured: keyErr == nil,
	}
	if state.LastSuccessAt != nil {
		status.LastSuccessAt = state.LastSuccessAt.Format(time.RFC3339Nano)
	}
	if state.RetryAt != nil {
		status.NextRunAt = state.RetryAt.Format(time.RFC3339Nano)
	} else if state.NextRunAt != nil {
		status.NextRunAt = state.NextRunAt.Format(time.RFC3339Nano)
	}
	return status
}

func (m *BackupManager) Status(ctx context.Context) (BackupStatus, error) {
	state, err := m.load(ctx)
	if err != nil {
		return BackupStatus{}, err
	}
	return m.status(state), nil
}

func (m *BackupManager) Update(ctx context.Context, cfg BackupConfig, passphrase *string, now time.Time) (BackupStatus, error) {
	if cfg.IntervalMinutes < 1 || cfg.IntervalMinutes > MaxBackupInterval {
		return BackupStatus{}, fmt.Errorf("legacy: interval must be between 1 and %d minutes", MaxBackupInterval)
	}
	if cfg.Directory == "" {
		cfg.Directory = m.defaultDir
	}
	if !filepath.IsAbs(cfg.Directory) {
		return BackupStatus{}, errors.New("legacy: scheduled backup requires an absolute directory")
	}
	cfg.Directory = filepath.Clean(cfg.Directory)
	lock, locked, err := m.tryLock()
	if err != nil {
		return BackupStatus{}, err
	}
	if !locked {
		return BackupStatus{}, ErrBackupBusy
	}
	defer lock.Close()

	state, err := m.load(ctx)
	if err != nil {
		return BackupStatus{}, err
	}
	if cfg.Enabled {
		if !m.keys.Available() {
			return BackupStatus{}, errBackupCredential
		}
		if cfg.Directory == m.defaultDir {
			if err := os.MkdirAll(cfg.Directory, 0o700); err != nil {
				return BackupStatus{}, err
			}
		}
		resolved, err := backupDirectory(cfg.Directory)
		if err != nil {
			return BackupStatus{}, err
		}
		cfg.Directory = resolved
		if passphrase == nil {
			if _, err := m.passphrase(); err != nil {
				return BackupStatus{}, err
			}
		} else if *passphrase == "" {
			return BackupStatus{}, errBackupCredential
		}
	}
	if passphrase != nil && len(*passphrase) > 4096 {
		return BackupStatus{}, errors.New("legacy: backup passphrase exceeds size limit")
	}
	var previous string
	var keyChanged bool
	if passphrase != nil {
		if !m.keys.Available() {
			return BackupStatus{}, errBackupCredential
		}
		previous, err = m.keys.Get(m.account)
		if err != nil && !errors.Is(err, keychain.ErrNotFound) {
			return BackupStatus{}, errBackupCredential
		}
		if *passphrase != previous {
			if err := m.setPassphrase(*passphrase); err != nil {
				return BackupStatus{}, errBackupCredential
			}
			keyChanged = true
		}
	}
	if state.BackupConfig != cfg || keyChanged {
		state.BackupConfig = cfg
		state.LastError, state.RetryAt = "", nil
		state.NextRunAt, state.ScheduleID = nil, ""
		if cfg.Enabled {
			next := now.UTC().Add(time.Duration(cfg.IntervalMinutes) * time.Minute)
			state.NextRunAt = &next
			state.ScheduleID = store.NewID("schedule")
		}
	}
	if err := m.save(ctx, state); err != nil {
		if keyChanged {
			return BackupStatus{}, errors.Join(err, m.setPassphrase(previous))
		}
		return BackupStatus{}, err
	}
	return m.status(state), nil
}

func (m *BackupManager) setPassphrase(passphrase string) error {
	if passphrase == "" {
		err := m.keys.Delete(m.account)
		if errors.Is(err, keychain.ErrNotFound) {
			return nil
		}
		return err
	}
	return m.keys.Put(m.account, passphrase)
}

func (m *BackupManager) tryLock() (*flock.Flock, bool, error) {
	lock := flock.New(m.lockPath)
	locked, err := lock.TryLock()
	if !locked || err != nil {
		lock.Close()
	}
	return lock, locked, err
}

func backupDirectory(name string) (string, error) {
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("legacy: scheduled backup destination is not a directory")
	}
	return resolved, nil
}

func (m *BackupManager) RunDue(ctx context.Context, now time.Time) error {
	state, err := m.load(ctx)
	if err != nil || !backupDue(state, now) {
		return err
	}
	lock, locked, err := m.tryLock()
	if err != nil || !locked {
		return err
	}
	defer lock.Close()

	state, err = m.load(ctx)
	if err != nil || !backupDue(state, now) {
		return err
	}
	started := time.Now()
	archive, err := m.publish(ctx, state)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	interval := time.Duration(state.IntervalMinutes) * time.Minute
	now = now.UTC().Add(time.Since(started))
	if err != nil {
		state.LastError = err.Error()
		retry := now.Add(min(interval, 5*time.Minute))
		state.RetryAt = &retry
		return errors.Join(err, m.save(ctx, state))
	}
	state.LastArchivePath = archive
	state.LastSuccessAt = &now
	state.LastError, state.RetryAt = "", nil
	next := now.Add(interval)
	state.NextRunAt = &next
	return m.save(ctx, state)
}

func backupDue(state backupState, now time.Time) bool {
	return state.Enabled && state.NextRunAt != nil && !now.Before(*state.NextRunAt) &&
		(state.RetryAt == nil || !now.Before(*state.RetryAt))
}

func (m *BackupManager) publish(ctx context.Context, state backupState) (string, error) {
	passphrase, err := m.passphrase()
	if err != nil {
		return "", err
	}
	realDir, err := backupDirectory(state.Directory)
	if err != nil {
		return "", err
	}
	if realDir != state.Directory {
		return "", errors.New("legacy: scheduled backup destination changed")
	}
	if !scheduleIDPattern.MatchString(state.ScheduleID) {
		return "", errors.New("legacy: scheduled backup configuration is incomplete")
	}
	id := fmt.Sprintf("%s-%d", state.ScheduleID, state.NextRunAt.UnixNano())
	archive := filepath.Join(state.Directory, "linyan-"+id+".linyan")
	if _, err := os.Lstat(archive); err == nil {
		// A daemon can exit after publication and before recording success.
		report, err := Inspect(ctx, archive, passphrase, nil)
		if err != nil {
			return "", err
		}
		if !report.Encrypted || report.SnapshotID != id {
			return "", errors.New("legacy: scheduled backup destination is occupied")
		}
		pending := filepath.Join(state.Directory, "."+filepath.Base(archive)+".pending")
		if err := os.Remove(pending); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return archive, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	_, err = Export(ctx, m.store, ExportOptions{OutputPath: archive, Passphrase: passphrase, SnapshotID: id, noReplace: true})
	return archive, err
}
