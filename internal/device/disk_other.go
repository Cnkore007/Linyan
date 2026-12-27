//go:build !darwin && !linux && !windows

package device

func freeDiskGiB(_ string) int64 {
	return -1
}
