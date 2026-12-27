package governor

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// NativeSignals holds coarse, privacy-safe OS power, thermal, memory, and audio flags.
// It never captures screen contents, window titles, audio samples, hardware serials, or private files.
type NativeSignals struct {
	Thermal           ThermalState `json:"thermal"`
	MemoryPressure    bool         `json:"memory_pressure"`
	OnACPower         bool         `json:"on_ac_power"`
	LowPowerMode      bool         `json:"low_power_mode"`
	AudioOutputActive bool         `json:"audio_output_active"`
	AudioOutputKnown  bool         `json:"audio_output_known"`
	NoInputSince      time.Time    `json:"-"`
	FreeMemMiB        *int         `json:"free_mem_mib,omitempty"`
	EcoQoSSupported   bool         `json:"eco_qos_supported"`
	Source            string       `json:"source"`
	ObservedAt        time.Time    `json:"observed_at"`
	Notes             []string     `json:"notes,omitempty"`
}

// EcoQoSStatus reports whether OS efficiency-mode throttling was applied honestly.
type EcoQoSStatus struct {
	Supported bool   `json:"supported"`
	Applied   bool   `json:"applied"`
	Reason    string `json:"reason,omitempty"`
}

// JobObjectCPULimit defines a cross-platform CPU ceiling contract intended for
// Windows Job Objects (or future equivalent OS cgroup/sandbox limiters).
type JobObjectCPULimit struct {
	MaxCPUPercent int    `json:"max_cpu_percent"` // 1..100
	HardCap       bool   `json:"hard_cap"`
	Name          string `json:"name,omitempty"`
}

// Validate checks that CPU limit configuration is within safe bounds.
func (c JobObjectCPULimit) Validate() error {
	if c.MaxCPUPercent < 1 || c.MaxCPUPercent > 100 {
		return errors.New("max_cpu_percent must be between 1 and 100")
	}
	return nil
}

// CollectNativeSignals probes coarse OS telemetry using a bounded default timeout.
func CollectNativeSignals() NativeSignals {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return collectNativeSignalsWithContext(ctx)
}

// ApplyEcoQoS attempts to enable low-power execution throttling where supported.
// On unsupported platforms or denied calls it returns Applied: false with a reason.
func ApplyEcoQoS() (EcoQoSStatus, error) {
	return applyEcoQoS()
}

// ApplyNativeSignals collects coarse OS signals within ctx and applies them to the Governor.
// If ctx is already cancelled, it returns without mutating existing governor state.
func (g *Governor) ApplyNativeSignals(ctx context.Context) NativeSignals {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	if ctx.Err() != nil {
		return NativeSignals{
			Thermal:    ThermalNominal,
			OnACPower:  false,
			Source:     "context_cancelled",
			ObservedAt: time.Now().UTC(),
			Notes:      []string{ctx.Err().Error()},
		}
	}
	native := collectNativeSignalsWithContext(ctx)
	if ctx.Err() == nil {
		g.applyNativeSignals(native)
	}
	return native
}

// applyNativeSignals merges coarse NativeSignals into Governor state without
// erasing user-supplied foreground activities or resetting idle timers unnecessarily.
func (g *Governor) applyNativeSignals(native NativeSignals) {
	g.mu.Lock()
	defer g.mu.Unlock()
	current := g.signals
	observed := native.ObservedAt
	if observed.IsZero() {
		observed = g.nowFn()
	}
	if observed.Before(current.ObservedAt) {
		return
	}
	if observed.Sub(current.ObservedAt) > g.cfg.ResourceStableWindow {
		current.StableSince = observed
	}
	current.ObservedAt = observed

	if native.AudioOutputActive || native.AudioOutputKnown {
		if g.nativeAudio && !native.AudioOutputActive {
			g.nativeQuietSince = observed
		}
		g.nativeAudio = native.AudioOutputActive
	}

	if !g.explicitActivities && !native.NoInputSince.IsZero() {
		current.NoInputSince = native.NoInputSince
		activity := ActivityActiveWork
		if observed.Sub(native.NoInputSince) >= g.cfg.IdleHysteresis {
			activity = ActivityIdleStable
		}
		current.Activities = []Activity{activity}
	} else if !g.explicitActivities {
		current.Activities = []Activity{ActivityActiveWork}
	}

	onAC := native.OnACPower && !native.LowPowerMode
	if native.Thermal != "" && native.Thermal != current.Thermal ||
		native.MemoryPressure != current.MemoryPressure || onAC != current.OnACPower {
		current.StableSince = observed
	}
	if native.Thermal != "" {
		current.Thermal = native.Thermal
	}
	if native.FreeMemMiB != nil {
		current.FreeMemMiB = *native.FreeMemMiB
	}
	current.OnACPower = onAC
	current.MemoryPressure = native.MemoryPressure
	g.updateSignalsLocked(current)
}

func hasAnyActivity(acts []Activity, targets ...Activity) bool {
	for _, a := range acts {
		for _, t := range targets {
			if a == t {
				return true
			}
		}
	}
	return false
}

// --- Pure Darwin parsers (kept build-tag-free so they are unit-tested on every OS) ---

func thermalSeverity(s ThermalState) int {
	switch s {
	case ThermalCritical:
		return 3
	case ThermalSerious:
		return 2
	case ThermalFair:
		return 1
	default:
		return 0
	}
}

func stricterThermal(a, b ThermalState) ThermalState {
	if thermalSeverity(b) > thermalSeverity(a) {
		return b
	}
	return a
}

// parseDarwinThermal extracts coarse thermal pressure from `pmset -g therm` output.
func parseDarwinThermal(out string) ThermalState {
	best := ThermalNominal
	lower := strings.ToLower(out)

	if strings.Contains(lower, "critical") {
		best = stricterThermal(best, ThermalCritical)
	}
	if strings.Contains(lower, "serious") || strings.Contains(lower, "heavy thermal") {
		best = stricterThermal(best, ThermalSerious)
	}
	if strings.Contains(lower, "moderate") || strings.Contains(lower, "fair") {
		best = stricterThermal(best, ThermalFair)
	}

	for _, line := range strings.Split(out, "\n") {
		l := strings.ToLower(strings.TrimSpace(line))
		if strings.Contains(l, "cpu_speed_limit") {
			if val, ok := parseTrailingInt(l); ok {
				switch {
				case val <= 50:
					best = stricterThermal(best, ThermalCritical)
				case val <= 75:
					best = stricterThermal(best, ThermalSerious)
				case val < 95:
					best = stricterThermal(best, ThermalFair)
				}
			}
		}
		if strings.Contains(l, "thermal_warning_level") || strings.Contains(l, "performance_warning_level") {
			if val, ok := parseTrailingInt(l); ok {
				switch {
				case val >= 3:
					best = stricterThermal(best, ThermalCritical)
				case val == 2:
					best = stricterThermal(best, ThermalSerious)
				case val == 1:
					best = stricterThermal(best, ThermalFair)
				}
			}
		}
	}
	return best
}

// parseDarwinPower extracts coarse AC power and Low Power Mode flags from
// `pmset -g batt` (and optional `pmset -g`) output.
// If neither AC nor Battery power is reported, it defaults conservatively to onAC=false.
func parseDarwinPower(out string) (onAC bool, lowPower bool) {
	lower := strings.ToLower(out)
	if strings.Contains(lower, "now drawing from 'battery power'") || strings.Contains(lower, "battery power") {
		onAC = false
	} else if strings.Contains(lower, "now drawing from 'ac power'") || strings.Contains(lower, "ac power") {
		onAC = true
	}

	for _, line := range strings.Split(lower, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "lowpowermode") {
			if val, ok := parseTrailingInt(trimmed); ok && val >= 1 {
				lowPower = true
			} else if strings.Contains(trimmed, "enabled") || strings.Contains(trimmed, "true") {
				lowPower = true
			}
		}
		if strings.Contains(trimmed, "low power mode") &&
			(strings.Contains(trimmed, "enabled") || strings.Contains(trimmed, "on") || strings.HasSuffix(trimmed, "1")) {
			lowPower = true
		}
	}
	return onAC, lowPower
}

// parseDarwinMemoryPressure detects coarse memory pressure from `memory_pressure` output.
func parseDarwinMemoryPressure(out string) bool {
	lower := strings.ToLower(out)
	if strings.Contains(lower, "level: warn") ||
		strings.Contains(lower, "level: critical") ||
		strings.Contains(lower, "pressure: warn") ||
		strings.Contains(lower, "pressure: critical") ||
		strings.Contains(lower, "memory pressure level: 2") ||
		strings.Contains(lower, "memory pressure level: 4") {
		return true
	}

	for _, line := range strings.Split(lower, "\n") {
		if strings.Contains(line, "system-wide memory free percentage") {
			if pct, ok := parseTrailingInt(strings.ReplaceAll(line, "%", "")); ok {
				return pct <= 20
			}
		}
	}
	return false
}

func parseDarwinInputIdle(out string) (time.Duration, bool) {
	for _, line := range strings.Split(out, "\n") {
		name, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found && strings.TrimSpace(name) == `"HIDIdleTime"` {
			ns, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			return time.Duration(ns), err == nil && ns >= 0
		}
	}
	return 0, false
}

// parseDarwinAvailableMiB estimates reclaimable memory from unused and inactive pages.
func parseDarwinAvailableMiB(out string) *int {
	lines := strings.Split(out, "\n")
	_, after, found := strings.Cut(lines[0], "page size of ")
	if !found {
		return nil
	}
	fields := strings.Fields(after)
	if len(fields) == 0 {
		return nil
	}
	size, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || size <= 0 {
		return nil
	}
	pages := int64(0)
	foundFree := false
	for _, line := range lines[1:] {
		name, value, _ := strings.Cut(line, ":")
		switch name {
		case "Pages free", "Pages inactive", "Pages speculative":
			count, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64)
			if err != nil || count < 0 {
				return nil
			}
			pages += count
			foundFree = foundFree || name == "Pages free"
		}
	}
	if !foundFree {
		return nil
	}
	mib := int(pages * size / (1024 * 1024))
	return &mib
}

// parseDarwinAudioAssertions reports only whether Core Audio holds an output assertion.
// Power assertion names may include device identifiers and must never be retained.
func parseDarwinAudioAssertions(out string) (known, active bool) {
	known = strings.Contains(out, "Assertion status system-wide:")
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, `"com.apple.audio.`) && strings.Contains(line, ":output.context.preventuseridlesleep") {
			return known, true
		}
	}
	return known, false
}

func parseTrailingInt(s string) (int, bool) {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '=' || r == ':' || r == ',' || r == ';'
	})
	for i := len(fields) - 1; i >= 0; i-- {
		if n, err := strconv.Atoi(fields[i]); err == nil {
			return n, true
		}
	}
	return 0, false
}
