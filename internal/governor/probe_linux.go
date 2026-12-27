//go:build linux

package governor

import (
	"os"
	"strconv"
	"strings"
)

type systemProbe struct {
	TotalMemMiB int
	FreeMemMiB  int
}

func probeSystem() systemProbe {
	var p systemProbe
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return p
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kb, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			p.TotalMemMiB = kb / 1024
		case "MemAvailable:":
			p.FreeMemMiB = kb / 1024
		}
	}
	return p
}
