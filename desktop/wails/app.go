//go:build wails

package wailshell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// TrayAdapter receives derived TrayStatus updates from the Wails host or OS tray library.
type TrayAdapter interface {
	ApplyTrayStatus(status TrayStatus) error
}

// DaemonConfig configures how the desktop shell starts and connects to linyan-daemon.
// LoopbackAddr is strictly validated to forbid anonymous LAN exposure.
type DaemonConfig struct {
	BinaryPath   string
	LoopbackAddr string
	DataDir      string
	StaticDir    string
	PollInterval time.Duration
	HTTPTimeout  time.Duration
}

// DefaultDaemonConfig returns conservative loopback-only defaults.
func DefaultDaemonConfig() DaemonConfig {
	home, _ := os.UserHomeDir()
	return DaemonConfig{
		BinaryPath:   "linyan-daemon",
		LoopbackAddr: DefaultLoopbackAddr,
		DataDir:      filepath.Join(home, ".linyan"),
		PollInterval: 3 * time.Second,
		HTTPTimeout:  2 * time.Second,
	}
}

// App is the Wails desktop shell lifecycle wrapper.
// It keeps all Wails/OS bindings behind interfaces so the repository builds cleanly
// without Wails dependencies in go.mod.
type App struct {
	cfg       DaemonConfig
	tray      TrayAdapter
	shortcuts ShortcutRegistrar
	onAction  func(action string)
	client    *http.Client

	mu                  sync.Mutex
	cmd                 *exec.Cmd
	cancel              context.CancelFunc
	lastTray            TrayStatus
	baseURL             string
	started             bool
	shortcutsRegistered bool
}

// NewApp constructs a desktop shell wrapper using validated loopback configuration.
func NewApp(cfg DaemonConfig, tray TrayAdapter, shortcuts ShortcutRegistrar, onAction func(action string)) (*App, error) {
	if err := ValidateLoopbackAddr(cfg.LoopbackAddr); err != nil {
		return nil, err
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 3 * time.Second
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 2 * time.Second
	}
	return &App{
		cfg:       cfg,
		tray:      tray,
		shortcuts: shortcuts,
		onAction:  onAction,
		client:    &http.Client{Timeout: cfg.HTTPTimeout},
		baseURL:   "http://" + cfg.LoopbackAddr,
		lastTray:  BuildOfflineTrayMenu("正在启动本机主脑后台"),
	}, nil
}

// Startup is intended to be wired into Wails `options.App.OnStartup`.
// It starts linyan-daemon on loopback if not already running, registers global shortcuts,
// and begins polling /api/governor to keep tray pause reasons accurate.
func (a *App) Startup(ctx context.Context) error {
	a.mu.Lock()
	if a.started {
		a.mu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	a.cancel = cancel
	a.started = true
	a.mu.Unlock()

	if err := a.ensureDaemon(runCtx); err != nil {
		a.applyTray(BuildOfflineTrayMenu(err.Error()))
		return err
	}
	if err := a.registerShortcuts(); err != nil {
		// Non-fatal: window and tray remain usable even if global hotkeys are unavailable.
		a.applyTray(BuildOfflineTrayMenu(fmt.Sprintf("全局快捷键未启用：%v", err)))
	}

	_ = a.RefreshTray(runCtx)
	go a.pollLoop(runCtx)
	return nil
}

// Shutdown is intended to be wired into Wails `options.App.OnShutdown`.
// It unregisters shortcuts and stops only the daemon subprocess spawned by this shell.
func (a *App) Shutdown(_ context.Context) error {
	a.mu.Lock()
	cancel := a.cancel
	cmd := a.cmd
	a.cancel = nil
	a.cmd = nil
	a.started = false
	shouldUnregister := a.shortcutsRegistered
	a.shortcutsRegistered = false
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var errs []error
	if shouldUnregister && a.shortcuts != nil {
		if err := a.shortcuts.UnregisterAll(); err != nil {
			errs = append(errs, err)
		}
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(os.Interrupt)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	return errors.Join(errs...)
}

// RefreshTray fetches GET /api/governor from the loopback daemon and updates the tray menu.
func (a *App) RefreshTray(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+"/api/governor", nil)
	if err != nil {
		return err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		a.applyTray(BuildOfflineTrayMenu("本机主脑后台未响应"))
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("governor HTTP %d", resp.StatusCode)
		a.applyTray(BuildOfflineTrayMenu(err.Error()))
		return err
	}

	var snap GovernorSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		a.applyTray(BuildOfflineTrayMenu("状态解析失败"))
		return err
	}
	a.applyTray(BuildTrayMenu(snap))
	return nil
}

// SetGovernorMode posts a manual governor mode change to the loopback daemon and refreshes tray state.
func (a *App) SetGovernorMode(ctx context.Context, mode string) error {
	normalized := normalizeManualMode(mode)
	payload, err := json.Marshal(map[string]string{"mode": normalized})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/governor/manual", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		a.applyTray(BuildOfflineTrayMenu("无法切换退让模式：后台未响应"))
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("set governor mode HTTP %d", resp.StatusCode)
	}
	return a.RefreshTray(ctx)
}

// TraySnapshot returns the latest derived tray state.
func (a *App) TraySnapshot() TrayStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastTray
}

// DaemonURL returns the validated loopback base URL.
func (a *App) DaemonURL() string {
	return a.baseURL
}

func (a *App) ensureDaemon(ctx context.Context) error {
	if a.probeDaemon(ctx) {
		return nil
	}
	if a.cfg.DataDir != "" {
		if err := os.MkdirAll(a.cfg.DataDir, 0o700); err != nil {
			return fmt.Errorf("create data dir: %w", err)
		}
	}
	args := []string{"--addr", a.cfg.LoopbackAddr}
	if a.cfg.DataDir != "" {
		args = append(args, "--data-dir", a.cfg.DataDir)
	}
	if a.cfg.StaticDir != "" {
		args = append(args, "--static-dir", a.cfg.StaticDir)
	}
	cmd := exec.CommandContext(ctx, a.cfg.BinaryPath, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", a.cfg.BinaryPath, err)
	}

	a.mu.Lock()
	a.cmd = cmd
	a.mu.Unlock()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if a.probeDaemon(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return fmt.Errorf("daemon did not become ready on %s", a.baseURL)
}

func (a *App) probeDaemon(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+"/api/governor", nil)
	if err != nil {
		return false
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (a *App) registerShortcuts() error {
	if a.shortcuts == nil {
		return nil
	}
	for _, binding := range DefaultShortcuts() {
		if !binding.Enabled {
			continue
		}
		b := binding
		if err := a.shortcuts.Register(b, func() {
			if a.onAction != nil {
				a.onAction(b.Action)
			}
		}); err != nil {
			_ = a.shortcuts.UnregisterAll()
			return err
		}
	}
	a.mu.Lock()
	a.shortcutsRegistered = true
	a.mu.Unlock()
	return nil
}

func (a *App) pollLoop(ctx context.Context) {
	ticker := time.NewTicker(a.cfg.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = a.RefreshTray(ctx)
		}
	}
}

func (a *App) applyTray(status TrayStatus) {
	a.mu.Lock()
	a.lastTray = status
	tray := a.tray
	a.mu.Unlock()
	if tray != nil {
		_ = tray.ApplyTrayStatus(status)
	}
}
