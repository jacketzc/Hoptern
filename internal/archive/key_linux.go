package archive

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func openKey(path string) (*os.File, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOCTTY,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

func singleLink(_ *os.File, st os.FileInfo) bool {
	info, ok := st.Sys().(*syscall.Stat_t)
	return ok && info.Nlink == 1
}
