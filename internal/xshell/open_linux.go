package xshell

import (
	"os"

	"golang.org/x/sys/unix"
)

func openSource(name string) (*os.File, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOCTTY,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, err
	}
	var info unix.Stat_t
	if unix.Fstat(fd, &info) != nil || info.Mode&unix.S_IFMT == unix.S_IFREG && info.Nlink != 1 {
		unix.Close(fd)
		return nil, os.ErrInvalid
	}
	return os.NewFile(uintptr(fd), name), nil
}
