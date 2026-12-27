//go:build unix

package localsource

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func openVolume(_ string) (*os.File, error) {
	return os.Open("/")
}

func openChild(parent *os.File, name string, directory bool) (*os.File, error) {
	flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	if directory {
		flags |= unix.O_DIRECTORY
	}
	fd, err := unix.Openat(int(parent.Fd()), name, flags, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	info, err := f.Stat()
	if err != nil || (!directory && !info.Mode().IsRegular()) {
		f.Close()
		return nil, errors.New("来源不是普通文件")
	}
	return f, nil
}
