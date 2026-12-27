//go:build darwin || linux

package device

import "syscall"

func freeDiskGiB(path string) int64 {
	if path == "" {
		path = "."
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return -1
	}
	freeBytes := stat.Bavail * uint64(stat.Bsize)
	return int64(freeBytes / (1024 * 1024 * 1024))
}
