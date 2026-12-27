//go:build windows

package device

func freeDiskGiB(_ string) int64 {
	// Conservative placeholder under CGO_ENABLED=0 pure-Go builds;
	// native Windows disk probe lands in the optional native phase.
	return -1
}
