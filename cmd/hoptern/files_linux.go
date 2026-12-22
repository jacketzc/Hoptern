package main

import (
	"os"

	"golang.org/x/sys/unix"
)

const (
	errPinnedDirectory = unix.EBUSY
	errStaleEntry      = unix.ESTALE
	errNotDirectory    = unix.ENOTDIR
	errLink            = unix.ELOOP
)

func localEntryInfo(name string) (os.FileInfo, error) {
	return os.Lstat(name)
}

func openLocalEntry(name string, directory bool) (*os.File, error) {
	// A substituted FIFO must not block before the caller checks its identity.
	flags := os.O_RDONLY | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOFOLLOW
	if directory {
		flags |= unix.O_DIRECTORY
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, name, &unix.OpenHow{Flags: uint64(flags), Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	return os.NewFile(uintptr(fd), name), nil
}

func chmodLocalEntry(name string, mode os.FileMode) error {
	return unix.Fchmodat(unix.AT_FDCWD, name, uint32(mode), unix.AT_SYMLINK_NOFOLLOW)
}

func renameLocalEntry(dir *os.File, name, dest string) error {
	fd := unix.AT_FDCWD
	if dir != nil {
		fd = int(dir.Fd())
	}
	return unix.Renameat2(fd, name, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE)
}

func removeLocalDirectory(name string) error {
	return unix.Unlinkat(unix.AT_FDCWD, name, unix.AT_REMOVEDIR)
}
