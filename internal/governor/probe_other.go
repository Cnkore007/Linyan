//go:build !darwin && !linux && !windows

package governor

type systemProbe struct {
	TotalMemMiB int
	FreeMemMiB  int
}

func probeSystem() systemProbe {
	return systemProbe{TotalMemMiB: 16384, FreeMemMiB: 8192}
}
