package wailshell

import (
	"errors"
	"fmt"
	"net"
	"strings"
)

// DefaultLoopbackAddr is the default loopback-only HTTP address for linyan-daemon.
const DefaultLoopbackAddr = "127.0.0.1:41930"

// DesktopTokenEnv is the companion daemon's desktop bearer credential variable.
const DesktopTokenEnv = "LINYAN_DESKTOP_TOKEN"

// TrayState classifies the coarse desktop tray indicator state.
type TrayState string

const (
	TrayStateIdle    TrayState = "idle"
	TrayStateActive  TrayState = "active"
	TrayStatePaused  TrayState = "paused"
	TrayStateWarning TrayState = "warning"
	TrayStateOffline TrayState = "offline"
)

// GovernorSnapshot mirrors the JSON payload returned by GET /api/governor.
// It is intentionally defined with pure standard-library types so desktop/wails
// can compile cleanly without importing daemon internals or Wails packages.
type GovernorSnapshot struct {
	EffectiveActivity    string   `json:"effective_activity"`
	Activities           []string `json:"activities,omitempty"`
	ManualMode           string   `json:"manual_mode"`
	TotalMemMiB          int      `json:"total_mem_mib"`
	FreeMemMiB           int      `json:"free_mem_mib"`
	ForegroundReserveMiB int      `json:"foreground_reserve_mib"`
	InFlightReservedMiB  int      `json:"in_flight_reserved_mib"`
	AvailableNewMiB      int      `json:"available_new_mib"`
	OnACPower            bool     `json:"on_ac_power"`
	Thermal              string   `json:"thermal"`
	MemoryPressure       bool     `json:"memory_pressure"`
	HeavyAllowed         bool     `json:"heavy_allowed"`
	LightAllowed         bool     `json:"light_allowed"`
	BurstDownloadAllowed bool     `json:"burst_download_allowed"`
	ConcurrencyTier      int      `json:"concurrency_tier"`
	Reason               string   `json:"reason"`
}

// TrayMenuItem describes a single action or informational line in the system tray menu.
type TrayMenuItem struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Action    string `json:"action,omitempty"`
	Enabled   bool   `json:"enabled"`
	Checked   bool   `json:"checked,omitempty"`
	Separator bool   `json:"separator,omitempty"`
	Shortcut  string `json:"shortcut,omitempty"`
}

// TrayStatus represents the derived tray icon state, pause reason, and menu tree.
type TrayStatus struct {
	State           TrayState      `json:"state"`
	Headline        string         `json:"headline"`
	PauseReason     string         `json:"pause_reason"`
	Tooltip         string         `json:"tooltip"`
	HeavyAllowed    bool           `json:"heavy_allowed"`
	LightAllowed    bool           `json:"light_allowed"`
	AvailableNewMiB int            `json:"available_new_mib"`
	ManualMode      string         `json:"manual_mode"`
	MenuItems       []TrayMenuItem `json:"menu_items"`
}

// ShortcutBinding declares a configurable global keyboard shortcut for the desktop shell.
type ShortcutBinding struct {
	ID          string `json:"id"`
	Accelerator string `json:"accelerator"`
	Action      string `json:"action"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

// ShortcutRegistrar abstracts platform-specific global hotkey registration.
type ShortcutRegistrar interface {
	Register(binding ShortcutBinding, handler func()) error
	UnregisterAll() error
}

// DefaultShortcuts returns the restrained default global shortcuts for Linyan.
func DefaultShortcuts() []ShortcutBinding {
	return []ShortcutBinding{
		{
			ID:          "toggle_window",
			Accelerator: "CommandOrControl+Shift+L",
			Action:      "open_main",
			Description: "唤出或隐藏灵衍主窗口",
			Enabled:     true,
		},
		{
			ID:          "pause_30m",
			Accelerator: "CommandOrControl+Shift+P",
			Action:      "toggle_pause_30m",
			Description: "暂停或恢复后台任务 30 分钟",
			Enabled:     true,
		},
		{
			ID:          "foreground_first",
			Accelerator: "CommandOrControl+Shift+F",
			Action:      "mode_foreground_first",
			Description: "切换前台优先退让模式",
			Enabled:     true,
		},
	}
}

// ValidateLoopbackAddr verifies that addr is a valid host:port bound strictly to loopback.
func ValidateLoopbackAddr(addr string) error {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return errors.New("loopback address must not be empty")
	}
	host, port, err := net.SplitHostPort(trimmed)
	if err != nil {
		return fmt.Errorf("invalid address %q: %w", trimmed, err)
	}
	if port == "" {
		return fmt.Errorf("address %q is missing port", trimmed)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("refusing non-loopback address %q: desktop shell only binds loopback", trimmed)
	}
	return nil
}

// BuildTrayMenu converts a GovernorSnapshot into a calm, explicit TrayStatus
// where pause/yield reasons are always legible and control actions remain enabled.
func BuildTrayMenu(govStatus GovernorSnapshot) TrayStatus {
	manualMode := normalizeManualMode(govStatus.ManualMode)
	pauseReason := formatPauseReason(govStatus, manualMode)
	state, headline := classifyTrayState(govStatus, manualMode)

	tooltip := fmt.Sprintf("灵衍 · %s", headline)
	if govStatus.TotalMemMiB > 0 {
		tooltip = fmt.Sprintf("%s（可用新增 %d MiB）", tooltip, maxInt(0, govStatus.AvailableNewMiB))
	}

	items := []TrayMenuItem{
		{ID: "open_main", Label: "打开主工作台", Action: "open_main", Enabled: true, Shortcut: "CommandOrControl+Shift+L"},
		{ID: "sep_status", Separator: true},
		{ID: "status_headline", Label: fmt.Sprintf("状态：%s", headline), Enabled: false},
		{ID: "status_reason", Label: fmt.Sprintf("原因：%s", pauseReason), Enabled: false},
	}
	if govStatus.TotalMemMiB > 0 {
		items = append(items, TrayMenuItem{
			ID:      "status_memory",
			Label:   fmt.Sprintf("预算：可用新增 %d / 预留 %d MiB", maxInt(0, govStatus.AvailableNewMiB), maxInt(0, govStatus.ForegroundReserveMiB)),
			Enabled: false,
		})
	}

	pause := TrayMenuItem{ID: "mode_pause_30m", Label: "暂停后台 30 分钟", Action: "mode_pause_30m", Enabled: true, Shortcut: "CommandOrControl+Shift+P"}
	if manualMode == "pause_30m" {
		pause.Label = "恢复后台（自动退让）"
		pause.Action = "mode_none"
		pause.Checked = true
	}
	items = append(items,
		TrayMenuItem{ID: "sep_modes", Separator: true},
		pause,
		TrayMenuItem{ID: "mode_none", Label: "自动退让（默认）", Action: "mode_none", Enabled: true, Checked: manualMode == "none"},
		TrayMenuItem{ID: "mode_foreground_first", Label: "前台优先保护", Action: "mode_foreground_first", Enabled: true, Checked: manualMode == "foreground_first"},
		TrayMenuItem{ID: "mode_away", Label: "离开模式（允许整理）", Action: "mode_away", Enabled: true, Checked: manualMode == "away"},
		TrayMenuItem{ID: "sep_quit", Separator: true},
		TrayMenuItem{ID: "quit", Label: "退出灵衍", Action: "quit", Enabled: true},
	)

	return TrayStatus{
		State:           state,
		Headline:        headline,
		PauseReason:     pauseReason,
		Tooltip:         tooltip,
		HeavyAllowed:    govStatus.HeavyAllowed,
		LightAllowed:    govStatus.LightAllowed,
		AvailableNewMiB: maxInt(0, govStatus.AvailableNewMiB),
		ManualMode:      manualMode,
		MenuItems:       items,
	}
}

// BuildOfflineTrayMenu returns a safe tray status when the local daemon is unreachable.
func BuildOfflineTrayMenu(reason string) TrayStatus {
	msg := strings.TrimSpace(reason)
	if msg == "" {
		msg = "本机主脑后台尚未连接"
	}
	return TrayStatus{
		State:       TrayStateOffline,
		Headline:    "后台未连接",
		PauseReason: msg,
		Tooltip:     fmt.Sprintf("灵衍 · 后台未连接（%s）", msg),
		MenuItems: []TrayMenuItem{
			{ID: "open_main", Label: "打开主工作台", Action: "open_main", Enabled: true, Shortcut: "CommandOrControl+Shift+L"},
			{ID: "sep_status", Separator: true},
			{ID: "status_headline", Label: "状态：后台未连接", Enabled: false},
			{ID: "status_reason", Label: fmt.Sprintf("原因：%s", msg), Enabled: false},
			{ID: "sep_quit", Separator: true},
			{ID: "mode_pause_30m", Label: "暂停后台 30 分钟（暂不可用）", Enabled: false},
			{ID: "retry_connect", Label: "重新连接本机后台", Action: "retry_connect", Enabled: true},
			{ID: "quit", Label: "退出灵衍", Action: "quit", Enabled: true},
		},
	}
}

func normalizeManualMode(mode string) string {
	switch strings.TrimSpace(mode) {
	case "foreground_first", "pause_30m", "away":
		return strings.TrimSpace(mode)
	default:
		return "none"
	}
}

func classifyTrayState(gov GovernorSnapshot, manualMode string) (TrayState, string) {
	if manualMode == "pause_30m" {
		return TrayStatePaused, "已暂停 30 分钟"
	}
	if gov.EffectiveActivity == "sleep" {
		return TrayStatePaused, "休眠暂停中"
	}
	if gov.MemoryPressure || gov.Thermal == "serious" || gov.Thermal == "critical" {
		return TrayStateWarning, "资源压力退让中"
	}
	if manualMode == "foreground_first" {
		return TrayStateWarning, "前台优先保护中"
	}
	if !gov.HeavyAllowed {
		return TrayStateWarning, "前台优先保护中"
	}
	if manualMode == "away" {
		return TrayStateActive, "离开模式 · 后台可运行"
	}
	return TrayStateIdle, "本机空闲可用"
}

func formatPauseReason(gov GovernorSnapshot, manualMode string) string {
	if trimmed := strings.TrimSpace(gov.Reason); trimmed != "" {
		return trimmed
	}
	if manualMode == "pause_30m" {
		return "用户手动暂停后台任务 30 分钟；暂停/取消等控制操作仍即时响应"
	}
	if gov.MemoryPressure {
		return "检测到系统内存压力，暂缓重推理与大文件读写"
	}
	if gov.Thermal == "serious" || gov.Thermal == "critical" {
		return fmt.Sprintf("设备温度处于 %s 状态，自动降低后台负载", gov.Thermal)
	}
	if !gov.HeavyAllowed {
		switch gov.EffectiveActivity {
		case "movie":
			return "观影保护：暂缓重推理、大模型加载与大文件读写"
		case "meeting":
			return "会议保护：保持通话与音视频流畅"
		case "music":
			return "音频保护：避免 CPU 抢占导致卡顿"
		default:
			return "前台优先：已预留前台内存与算力"
		}
	}
	return "本机资源充足，可按授权执行轻/重任务"
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
