//go:build darwin

package governor

import (
	"context"
	"os/exec"
	"time"
)

func collectNativeSignalsWithContext(ctx context.Context) NativeSignals {
	sig := NativeSignals{
		Thermal:         ThermalNominal,
		OnACPower:       false, // conservative fallback if battery probe fails
		EcoQoSSupported: false,
		Source:          "darwin_coarse_probes",
		ObservedAt:      time.Now().UTC(),
	}

	okCount := 0
	totalProbes := 4

	if out, err := runDarwinProbe(ctx, "pmset", "-g", "therm"); err == nil {
		sig.Thermal = parseDarwinThermal(out)
		okCount++
	} else {
		sig.Notes = append(sig.Notes, "pmset therm unavailable")
	}

	battOut, battErr := runDarwinProbe(ctx, "pmset", "-g", "batt")
	// `pmset -g` supplements Low Power Mode without accessing private files or serials.
	modeOut, modeErr := runDarwinProbe(ctx, "pmset", "-g")
	if battErr == nil {
		combined := battOut
		if modeErr == nil {
			combined += "\n" + modeOut
		}
		sig.OnACPower, sig.LowPowerMode = parseDarwinPower(combined)
		okCount++
	} else {
		sig.Notes = append(sig.Notes, "pmset batt unavailable")
		if modeErr == nil {
			_, sig.LowPowerMode = parseDarwinPower(modeOut)
		}
	}

	if out, err := runDarwinProbe(ctx, "memory_pressure"); err == nil {
		sig.MemoryPressure = parseDarwinMemoryPressure(out)
		okCount++
	} else {
		sig.Notes = append(sig.Notes, "memory_pressure unavailable")
	}

	if out, err := runDarwinProbe(ctx, "ioreg", "-r", "-c", "IOAudioEngine"); err == nil {
		sig.AudioOutputActive = parseDarwinAudioActive(out)
		okCount++
	} else if out, err := runDarwinProbe(ctx, "ioreg", "-r", "-c", "AppleHDAEngineOutput"); err == nil {
		sig.AudioOutputActive = parseDarwinAudioActive(out)
		okCount++
	} else {
		sig.Notes = append(sig.Notes, "ioreg audio probe unavailable")
	}

	switch okCount {
	case 0:
		sig.Source = "darwin_fallback"
	case totalProbes:
		sig.Source = "darwin_coarse_probes"
	default:
		sig.Source = "darwin_partial_probes"
	}
	sig.ObservedAt = time.Now().UTC()
	return sig
}

func runDarwinProbe(parent context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func applyEcoQoS() (EcoQoSStatus, error) {
	return EcoQoSStatus{
		Supported: false,
		Applied:   false,
		Reason:    "EcoQoS is only supported on Windows",
	}, nil
}
