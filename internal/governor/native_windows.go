//go:build windows

package governor

import (
	"context"
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

const (
	processPowerThrottling          = 4
	processPowerThrottlingVersion   = 1
	processPowerThrottlingExecSpeed = 0x1
)

type processPowerThrottlingState struct {
	Version     uint32
	ControlMask uint32
	StateMask   uint32
}

func collectNativeSignalsWithContext(_ context.Context) NativeSignals {
	k32 := syscall.NewLazyDLL("kernel32.dll")
	ecoSupported := k32.NewProc("SetProcessInformation").Find() == nil
	return NativeSignals{
		Thermal:           ThermalNominal,
		MemoryPressure:    false,
		OnACPower:         false, // conservative fallback until live battery probe is wired
		LowPowerMode:      false,
		AudioOutputActive: false,
		EcoQoSSupported:   ecoSupported,
		Source:            "windows_coarse_stub",
		ObservedAt:        time.Now().UTC(),
		Notes:             []string{"live battery/thermal/audio probes unavailable in pure-Go fallback; using conservative defaults"},
	}
}

func applyEcoQoS() (EcoQoSStatus, error) {
	k32 := syscall.NewLazyDLL("kernel32.dll")
	getCurrentProcess := k32.NewProc("GetCurrentProcess")
	setProcessInfo := k32.NewProc("SetProcessInformation")

	if err := getCurrentProcess.Find(); err != nil {
		return EcoQoSStatus{
			Supported: false,
			Applied:   false,
			Reason:    "GetCurrentProcess unavailable",
		}, nil
	}
	if err := setProcessInfo.Find(); err != nil {
		return EcoQoSStatus{
			Supported: false,
			Applied:   false,
			Reason:    "SetProcessInformation unavailable on this Windows version",
		}, nil
	}

	procHandle, _, _ := getCurrentProcess.Call()
	state := processPowerThrottlingState{
		Version:     processPowerThrottlingVersion,
		ControlMask: processPowerThrottlingExecSpeed,
		StateMask:   processPowerThrottlingExecSpeed,
	}

	r1, _, callErr := setProcessInfo.Call(
		procHandle,
		uintptr(processPowerThrottling),
		uintptr(unsafe.Pointer(&state)),
		uintptr(unsafe.Sizeof(state)),
	)
	if r1 == 0 {
		return EcoQoSStatus{
			Supported: true,
			Applied:   false,
			Reason:    fmt.Sprintf("SetProcessInformation denied or failed: %v", callErr),
		}, nil
	}
	return EcoQoSStatus{
		Supported: true,
		Applied:   true,
		Reason:    "EcoQoS execution speed throttling enabled",
	}, nil
}
