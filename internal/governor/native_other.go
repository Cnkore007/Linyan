//go:build !darwin && !windows

package governor

import (
	"context"
	"time"
)

func collectNativeSignalsWithContext(_ context.Context) NativeSignals {
	return NativeSignals{
		Thermal:           ThermalNominal,
		MemoryPressure:    false,
		OnACPower:         false, // conservative default when power state is unknown
		LowPowerMode:      false,
		AudioOutputActive: false,
		EcoQoSSupported:   false,
		Source:            "stub_other",
		ObservedAt:        time.Now().UTC(),
		Notes:             []string{"native coarse probes unavailable on this OS; using conservative defaults"},
	}
}

func applyEcoQoS() (EcoQoSStatus, error) {
	return EcoQoSStatus{
		Supported: false,
		Applied:   false,
		Reason:    "EcoQoS is not supported on this OS",
	}, nil
}
