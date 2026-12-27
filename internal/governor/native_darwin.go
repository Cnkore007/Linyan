//go:build darwin

package governor

import (
	"context"
	"os/exec"
	"sync"
	"time"
)

func collectNativeSignalsWithContext(ctx context.Context) NativeSignals {
	type probe struct {
		command string
		args    []string
		output  string
		err     error
	}
	thermal := probe{command: "pmset", args: []string{"-g", "therm"}}
	battery := probe{command: "pmset", args: []string{"-g", "batt"}}
	power := probe{command: "pmset", args: []string{"-g"}}
	memory := probe{command: "memory_pressure"}
	memoryPages := probe{command: "vm_stat"}
	input := probe{command: "ioreg", args: []string{"-r", "-c", "IOHIDSystem", "-d", "1"}}
	audio := probe{command: "pmset", args: []string{"-g", "assertions"}}

	var workers sync.WaitGroup
	for _, p := range []*probe{&thermal, &battery, &power, &memory, &memoryPages, &input, &audio} {
		workers.Add(1)
		go func(p *probe) {
			defer workers.Done()
			p.output, p.err = runDarwinProbe(ctx, p.command, p.args...)
		}(p)
	}
	workers.Wait()

	sig := NativeSignals{Source: "darwin_coarse_probes", ObservedAt: time.Now().UTC()}
	if thermal.err == nil {
		sig.Thermal = parseDarwinThermal(thermal.output)
	} else {
		sig.Notes = append(sig.Notes, "pmset thermal state unavailable")
	}
	if battery.err == nil {
		sig.OnACPower, sig.LowPowerMode = parseDarwinPower(battery.output + "\n" + power.output)
	} else {
		sig.Notes = append(sig.Notes, "pmset power source unavailable")
	}
	if power.err != nil {
		sig.Notes = append(sig.Notes, "pmset low power mode unavailable")
	}
	if memory.err == nil {
		sig.MemoryPressure = parseDarwinMemoryPressure(memory.output)
	} else {
		// An unknown memory-pressure reading cannot qualify a new heavy run.
		sig.MemoryPressure = true
		sig.Notes = append(sig.Notes, "memory pressure unavailable")
	}
	if memoryPages.err == nil {
		sig.FreeMemMiB = parseDarwinAvailableMiB(memoryPages.output)
	}
	if idle, ok := parseDarwinInputIdle(input.output); input.err == nil && ok {
		sig.NoInputSince = sig.ObservedAt.Add(-idle)
	} else {
		sig.Notes = append(sig.Notes, "input idle time unavailable")
	}
	if audio.err == nil {
		sig.AudioOutputKnown, sig.AudioOutputActive = parseDarwinAudioAssertions(audio.output)
	}
	if !sig.AudioOutputKnown {
		sig.Notes = append(sig.Notes, "playback power assertion unavailable")
	}
	if len(sig.Notes) > 0 {
		sig.Source = "darwin_partial_probes"
	}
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
