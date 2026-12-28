// Package modelsettings persists model choices and keeps provider credentials in Keychain.
package modelsettings

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/keychain"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

const (
	ModeOffline  = "offline"
	ModeLocal    = "local"
	ModeExternal = "external"
)

var ErrInvalidSettings = errors.New("invalid model settings")

// Local is the persisted configuration for an already installed runtime.
type Local struct {
	Runtime  string `json:"runtime"`
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
}

func (l Local) RuntimeConfig() device.LocalRuntimeConfig {
	return device.LocalRuntimeConfig{Runtime: l.Runtime, Endpoint: l.Endpoint, Model: l.Model}
}

// External contains non-secret fields for a user-authorized provider.
type External struct {
	Endpoint         string `json:"endpoint"`
	Model            string `json:"model"`
	CostPerCallCents int64  `json:"cost_per_call_cents"`
}

type ExternalUpdate struct {
	External
	APIKey *string `json:"api_key,omitempty"`
}

type ExternalStatus struct {
	External
	SettingsRevision  string `json:"settings_revision"`
	KeyConfigured     bool   `json:"key_configured"`
	KeychainAvailable bool   `json:"keychain_available"`
}

type Update struct {
	Mode     string         `json:"mode"`
	Local    Local          `json:"local"`
	External ExternalUpdate `json:"external"`
}

type Settings struct {
	Mode     string         `json:"mode"`
	Local    Local          `json:"local"`
	External ExternalStatus `json:"external"`
	Rollback *ModelRollback `json:"rollback,omitempty"`
	Quality  []ModelQuality `json:"quality,omitempty"`
}

type persisted struct {
	Mode              string                  `json:"mode"`
	Local             Local                   `json:"local"`
	External          External                `json:"external"`
	KeyAccount        string                  `json:"keychain_account,omitempty"`
	Rollback          *ModelRollback          `json:"rollback,omitempty"`
	ComparisonQuality map[string]ModelQuality `json:"comparison_quality,omitempty"`
}

// Service keeps on-disk settings and router updates ordered across requests.
type Service struct {
	mu                sync.Mutex
	path              string
	keys              keychain.Store
	router            *routing.Router
	state             persisted
	revision          uint64
	comparisonMu      sync.Mutex
	pendingComparison *pendingComparison
}

func Open(dataDir string, keys keychain.Store, router *routing.Router) (*Service, error) {
	s := &Service{
		path: filepath.Join(dataDir, "model-settings.json"), keys: keys, router: router,
		state: persisted{Mode: ModeOffline, Local: Local{Runtime: device.RuntimeOllama, Endpoint: "http://127.0.0.1:11434"}},
	}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg persisted
	if json.Unmarshal(data, &cfg) != nil {
		return nil, errors.New("invalid model settings file")
	}
	cfg, err = normalize(cfg)
	if err != nil {
		return nil, err
	}
	s.state = cfg
	s.applyLocked()
	return s, nil
}

// LocalSnapshot returns only the mode and local settings without accessing Keychain.
func (s *Service) LocalSnapshot() (string, Local) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Mode, s.state.Local
}

func (s *Service) Get() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewLocked()
}

func (s *Service) Save(in Update) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	old := s.state
	next, err := normalize(persisted{Mode: in.Mode, Local: in.Local, External: in.External.External, KeyAccount: old.KeyAccount})
	if err != nil {
		return Settings{}, err
	}
	if old.Local.Model != "" && next.Local != old.Local {
		return Settings{}, fmt.Errorf("%w: %v", ErrInvalidSettings, ErrComparisonGate)
	}
	next.ComparisonQuality = old.ComparisonQuality
	if next.Mode == old.Mode && next.Local == old.Local {
		next.Rollback = old.Rollback
	}
	if old.KeyAccount != "" && old.External.Endpoint != next.External.Endpoint && in.External.APIKey == nil {
		return Settings{}, fmt.Errorf("%w: changing the external endpoint requires replacing or clearing its key", ErrInvalidSettings)
	}
	if in.External.APIKey != nil {
		key := *in.External.APIKey
		next.KeyAccount = ""
		if key != "" {
			if !runtime.ValidAPIKey(key) || next.External.Endpoint == "" {
				return Settings{}, fmt.Errorf("%w: API key or external endpoint is invalid", ErrInvalidSettings)
			}
			if !s.keys.Available() {
				return Settings{}, keychain.ErrUnavailable
			}
			next.KeyAccount, err = newAccount()
			if err != nil {
				return Settings{}, err
			}
			if err := s.keys.Put(next.KeyAccount, key); err != nil {
				return Settings{}, err
			}
		}
	}
	undoNewKey := func() {
		if next.KeyAccount != "" && next.KeyAccount != old.KeyAccount {
			_ = s.keys.Delete(next.KeyAccount)
		}
	}
	if next.Mode == ModeExternal && !s.keyPresent(next.KeyAccount) {
		undoNewKey()
		return Settings{}, fmt.Errorf("%w: external mode requires an accessible Keychain credential", ErrInvalidSettings)
	}
	if err := writeSettings(s.path, next); err != nil {
		undoNewKey()
		return Settings{}, err
	}
	s.state = next
	s.invalidateComparisonLocked()
	s.applyLocked()
	if old.KeyAccount != "" && old.KeyAccount != next.KeyAccount {
		if err := s.keys.Delete(old.KeyAccount); err != nil {
			return Settings{}, fmt.Errorf("%w: settings saved but the previous key could not be removed", keychain.ErrUnavailable)
		}
	}
	return s.viewLocked(), nil
}

func (s *Service) keyPresent(account string) bool {
	if account == "" || !s.keys.Available() {
		return false
	}
	key, err := s.keys.Get(account)
	return err == nil && runtime.ValidAPIKey(key)
}

func (s *Service) viewLocked() Settings {
	cfg := s.state
	quality := make([]ModelQuality, 0, len(cfg.ComparisonQuality))
	for _, model := range cfg.ComparisonQuality {
		quality = append(quality, model)
	}
	slices.SortFunc(quality, func(a, b ModelQuality) int {
		if a.Model.Runtime != b.Model.Runtime {
			return strings.Compare(a.Model.Runtime, b.Model.Runtime)
		}
		if a.Model.Model != b.Model.Model {
			return strings.Compare(a.Model.Model, b.Model.Model)
		}
		return strings.Compare(a.Model.Endpoint, b.Model.Endpoint)
	})
	var rollback *ModelRollback
	if cfg.Rollback != nil {
		copy := *cfg.Rollback
		rollback = &copy
	}
	return Settings{
		Mode: cfg.Mode, Local: cfg.Local, Rollback: rollback, Quality: quality,
		External: ExternalStatus{
			External: cfg.External, SettingsRevision: cfg.externalRevision(),
			KeychainAvailable: s.keys.Available(), KeyConfigured: s.keyPresent(cfg.KeyAccount),
		},
	}
}

func (s *Service) applyLocked() {
	if s.router == nil {
		return
	}
	cfg := s.state
	var adapter runtime.ExecutorAdapter
	switch cfg.Mode {
	case ModeLocal:
		adapter = device.NewLocalModelAdapter(cfg.Local.RuntimeConfig())
	case ModeExternal:
		if cfg.KeyAccount != "" && s.keys.Available() {
			adapter = runtime.NewOpenAICompatibleAdapter(runtime.OpenAICompatConfig{
				ID: runtime.ConfiguredExternalID, Endpoint: cfg.External.Endpoint, SettingsRevision: cfg.externalRevision(),
				Model: cfg.External.Model, CostPerCallCents: cfg.External.CostPerCallCents,
				LookupAPIKey: func() (string, error) {
					s.mu.Lock()
					defer s.mu.Unlock()
					if s.state.Mode != ModeExternal || s.state.External != cfg.External || s.state.KeyAccount != cfg.KeyAccount {
						return "", errors.New("external model settings changed")
					}
					return s.keys.Get(cfg.KeyAccount)
				},
			})
		}
	}
	s.router.SetConfiguredModel(adapter)
}

func normalize(cfg persisted) (persisted, error) {
	switch cfg.Mode {
	case ModeOffline, ModeLocal, ModeExternal:
	default:
		return cfg, fmt.Errorf("%w: choose offline, local, or external mode", ErrInvalidSettings)
	}
	local, err := device.ValidateLocalRuntime(cfg.Local.RuntimeConfig())
	if err != nil || local.Runtime != device.RuntimeOllama && local.Runtime != device.RuntimeMLX {
		return cfg, fmt.Errorf("%w: local settings require an Ollama or MLX loopback endpoint and a local model", ErrInvalidSettings)
	}
	cfg.Local = Local{Runtime: local.Runtime, Endpoint: local.Endpoint, Model: local.Model}
	if cfg.Rollback != nil {
		previous, err := device.ValidateLocalRuntime(cfg.Rollback.Previous.RuntimeConfig())
		if err != nil || cfg.Mode != ModeLocal || cfg.Rollback.SwitchID == "" || previous.Model == "" ||
			(previous.Runtime != device.RuntimeOllama && previous.Runtime != device.RuntimeMLX) {
			return cfg, fmt.Errorf("%w: invalid local model rollback", ErrInvalidSettings)
		}
		cfg.Rollback.Previous = Local{Runtime: previous.Runtime, Endpoint: previous.Endpoint, Model: previous.Model}
	}
	cfg.External.Endpoint = strings.TrimSpace(cfg.External.Endpoint)
	cfg.External.Model = strings.TrimSpace(cfg.External.Model)
	if cfg.External.CostPerCallCents < 0 {
		return cfg, fmt.Errorf("%w: cost must be a nonnegative integer", ErrInvalidSettings)
	}
	if cfg.External.Endpoint != "" {
		cfg.External.Endpoint, err = runtime.ValidateExternalEndpoint(cfg.External.Endpoint)
		if err != nil {
			return cfg, fmt.Errorf("%w: %v", ErrInvalidSettings, err)
		}
	}
	if cfg.Mode == ModeExternal && (cfg.External.Endpoint == "" || cfg.External.Model == "" || cfg.External.CostPerCallCents <= 0) {
		return cfg, fmt.Errorf("%w: external mode requires an HTTPS endpoint, model, and positive cost per call", ErrInvalidSettings)
	}
	return cfg, nil
}

func (cfg persisted) externalRevision() string {
	if cfg.Mode != ModeExternal || cfg.KeyAccount == "" {
		return ""
	}
	data, _ := json.Marshal([]any{cfg.External, cfg.KeyAccount})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func newAccount() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return "model-" + hex.EncodeToString(id[:]), nil
}

func writeSettings(path string, cfg persisted) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".model-settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := json.NewEncoder(file).Encode(cfg); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
