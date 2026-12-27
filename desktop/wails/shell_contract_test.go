package wailshell

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildTrayMenuIdle(t *testing.T) {
	status := BuildTrayMenu(GovernorSnapshot{
		EffectiveActivity:    "idle_stable",
		ManualMode:           "none",
		TotalMemMiB:          16384,
		FreeMemMiB:           11000,
		ForegroundReserveMiB: 4096,
		AvailableNewMiB:      6904,
		Thermal:              "nominal",
		HeavyAllowed:         true,
		LightAllowed:         true,
	})

	if status.State != TrayStateIdle {
		t.Fatalf("expected state %q, got %q", TrayStateIdle, status.State)
	}
	if !status.HeavyAllowed || !status.LightAllowed {
		t.Fatalf("expected heavy and light work allowed, got %+v", status)
	}
	if !strings.Contains(status.Tooltip, "6904 MiB") {
		t.Fatalf("expected tooltip to include available memory, got %q", status.Tooltip)
	}
	assertMenuItemChecked(t, status.MenuItems, "mode_none", true)
	assertControlsEnabled(t, status.MenuItems)
}

func TestBuildTrayMenuMoviePauseReasonFallback(t *testing.T) {
	status := BuildTrayMenu(GovernorSnapshot{
		EffectiveActivity:    "movie",
		ManualMode:           "none",
		TotalMemMiB:          8192,
		ForegroundReserveMiB: 3072,
		AvailableNewMiB:      1024,
		Thermal:              "nominal",
		HeavyAllowed:         false,
		LightAllowed:         true,
	})

	if status.State != TrayStateWarning {
		t.Fatalf("expected warning state during movie yield, got %q", status.State)
	}
	if !strings.Contains(status.PauseReason, "观影保护") {
		t.Fatalf("expected movie pause reason fallback, got %q", status.PauseReason)
	}
	assertControlsEnabled(t, status.MenuItems)
}

func TestBuildTrayMenuManualPause30m(t *testing.T) {
	status := BuildTrayMenu(GovernorSnapshot{
		EffectiveActivity: "active_work",
		ManualMode:        "pause_30m",
		HeavyAllowed:      false,
		LightAllowed:      true,
		Reason:            "手动暂停 30 分钟",
	})

	if status.State != TrayStatePaused {
		t.Fatalf("expected paused state, got %q", status.State)
	}
	if status.PauseReason != "手动暂停 30 分钟" {
		t.Fatalf("expected explicit reason preserved, got %q", status.PauseReason)
	}
	assertMenuItemChecked(t, status.MenuItems, "mode_pause_30m", true)
	for _, item := range status.MenuItems {
		if item.ID == "mode_pause_30m" && (item.Action != "mode_none" || !strings.Contains(item.Label, "恢复")) {
			t.Fatalf("paused tray should offer one-click resume: %+v", item)
		}
	}
	assertMenuItemChecked(t, status.MenuItems, "mode_none", false)
	assertControlsEnabled(t, status.MenuItems)
}

func TestBuildTrayMenuMemoryPressureAndThermalWarning(t *testing.T) {
	pressure := BuildTrayMenu(GovernorSnapshot{
		EffectiveActivity: "idle_stable",
		ManualMode:        "away",
		MemoryPressure:    true,
		HeavyAllowed:      true,
		LightAllowed:      true,
	})
	if pressure.State != TrayStateWarning {
		t.Fatalf("expected warning on memory pressure, got %q", pressure.State)
	}
	if !strings.Contains(pressure.PauseReason, "内存压力") {
		t.Fatalf("unexpected memory pressure reason: %q", pressure.PauseReason)
	}

	thermal := BuildTrayMenu(GovernorSnapshot{
		EffectiveActivity: "idle_stable",
		ManualMode:        "none",
		Thermal:           "serious",
		HeavyAllowed:      false,
		LightAllowed:      true,
	})
	if thermal.State != TrayStateWarning {
		t.Fatalf("expected warning on serious thermal state, got %q", thermal.State)
	}
	if !strings.Contains(thermal.PauseReason, "serious") {
		t.Fatalf("unexpected thermal reason: %q", thermal.PauseReason)
	}
}

func TestBuildTrayMenuUnmarshalGovernorJSON(t *testing.T) {
	raw := `{
		"effective_activity": "meeting",
		"manual_mode": "foreground_first",
		"total_mem_mib": 16384,
		"free_mem_mib": 9000,
		"foreground_reserve_mib": 4096,
		"in_flight_reserved_mib": 512,
		"available_new_mib": 4392,
		"on_ac_power": false,
		"thermal": "fair",
		"memory_pressure": false,
		"heavy_allowed": false,
		"light_allowed": true,
		"burst_download_allowed": false,
		"concurrency_tier": 0,
		"reason": "会议保护：保持通话与音视频流畅"
	}`
	var snap GovernorSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		t.Fatalf("unmarshal governor snapshot: %v", err)
	}
	status := BuildTrayMenu(snap)
	if status.ManualMode != "foreground_first" || status.AvailableNewMiB != 4392 {
		t.Fatalf("unexpected status: %+v", status)
	}
	assertMenuItemChecked(t, status.MenuItems, "mode_foreground_first", true)
}

func TestBuildOfflineTrayMenu(t *testing.T) {
	status := BuildOfflineTrayMenu("")
	if status.State != TrayStateOffline {
		t.Fatalf("expected offline state, got %q", status.State)
	}
	if status.PauseReason == "" {
		t.Fatal("expected non-empty offline reason")
	}
	assertControlsEnabled(t, status.MenuItems)
}

func TestDefaultShortcuts(t *testing.T) {
	shortcuts := DefaultShortcuts()
	if len(shortcuts) == 0 {
		t.Fatal("expected at least one default shortcut")
	}
	seen := make(map[string]bool, len(shortcuts))
	for _, sc := range shortcuts {
		if sc.ID == "" || sc.Accelerator == "" || sc.Action == "" {
			t.Fatalf("incomplete shortcut binding: %+v", sc)
		}
		if seen[sc.ID] {
			t.Fatalf("duplicate shortcut ID: %q", sc.ID)
		}
		seen[sc.ID] = true
	}
}

func TestValidateLoopbackAddr(t *testing.T) {
	valid := []string{
		DefaultLoopbackAddr,
		"127.0.0.1:0",
		"localhost:41930",
		"[::1]:41930",
	}
	for _, addr := range valid {
		if err := ValidateLoopbackAddr(addr); err != nil {
			t.Errorf("expected %q to be valid loopback addr, got error: %v", addr, err)
		}
	}

	invalid := []string{
		"",
		"127.0.0.1",
		"127.0.0.1:",
		"0.0.0.0:41930",
		"192.168.1.5:41930",
		"[::]:41930",
		"example.com:41930",
	}
	for _, addr := range invalid {
		if err := ValidateLoopbackAddr(addr); err == nil {
			t.Errorf("expected %q to be rejected as non-loopback/invalid", addr)
		}
	}
}

func assertMenuItemChecked(t *testing.T, items []TrayMenuItem, id string, want bool) {
	t.Helper()
	for _, item := range items {
		if item.ID == id {
			if item.Checked != want {
				t.Fatalf("menu item %q checked=%v, want %v", id, item.Checked, want)
			}
			return
		}
	}
	t.Fatalf("menu item %q not found", id)
}

func assertControlsEnabled(t *testing.T, items []TrayMenuItem) {
	t.Helper()
	for _, item := range items {
		if item.Action != "" && !item.Enabled {
			t.Fatalf("control action menu item %q (%s) must stay enabled", item.ID, item.Action)
		}
	}
}
