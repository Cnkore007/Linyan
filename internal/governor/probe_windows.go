//go:build windows

package governor

type systemProbe struct {
	TotalMemMiB int
	FreeMemMiB  int
}

func probeSystem() systemProbe {
	// Pure-Go safe fallback; full EcoQoS/GlobalMemoryStatusEx bridge is optional native phase.
	return systemProbe{TotalMemMiB: 16384, FreeMemMiB: 8192}
}
