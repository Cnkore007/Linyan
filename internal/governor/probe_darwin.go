//go:build darwin

package governor

import (
	"os/exec"
	"strconv"
	"strings"
)

type systemProbe struct {
	TotalMemMiB int
	FreeMemMiB  int
}

func probeSystem() systemProbe {
	var p systemProbe
	if out, err := exec.Command("sysctl", "-n", "hw.memsize").Output(); err == nil {
		if bytes, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64); err == nil && bytes > 0 {
			p.TotalMemMiB = int(bytes / (1024 * 1024))
			// Conservative coarse estimate without intrusive polling.
			p.FreeMemMiB = p.TotalMemMiB / 2
		}
	}
	return p
}
