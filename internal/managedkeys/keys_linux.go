package managedkeys

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func localName(path string) string { return filepath.Clean(path) }

func (r Record) Alias(root, path string) (bool, error) {
	if !filepath.IsAbs(path) {
		return false, nil
	}
	a, err := os.Lstat(r.Path(root))
	if err != nil {
		return false, err
	}
	b, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil && os.SameFile(a, b), err
}

func pin(path string) (*os.File, func(), error) {
	f, err := openKey(path, false, false)
	if err != nil {
		return nil, nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, func() { f.Close() }, nil
}

func open(name string, flags int, mode uint64) (*os.File, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, name, &unix.OpenHow{Flags: uint64(flags | unix.O_CLOEXEC | unix.O_NONBLOCK), Mode: mode, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func SyncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func ensureDirectory(root string) error {
	parent, err := open(root, unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err = unix.Mkdirat(int(parent.Fd()), "keys", 0700); err != nil && err != unix.EEXIST {
		return err
	}
	return parent.Sync()
}

func privateDir(path string) (*os.File, error) {
	dir, err := open(path, unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(int(dir.Fd()), &st); err != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&07777 != 0700 {
		dir.Close()
		return nil, os.ErrPermission
	}
	return dir, nil
}

func openKey(path string, create, remove bool) (*os.File, error) {
	dir, err := privateDir(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	flags := unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	if create {
		flags |= unix.O_CREAT | unix.O_EXCL | unix.O_RDWR
	}
	fd, err := unix.Openat(int(dir.Fd()), filepath.Base(path), flags, 0600)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

func identity(f *os.File) (string, error) {
	var st unix.Statx_t
	if err := unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &st); err != nil {
		return "", err
	}
	if st.Uid != uint32(os.Geteuid()) || st.Mode != unix.S_IFREG|0600 || st.Nlink != 1 {
		return "", os.ErrPermission
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", st.Dev_major, st.Dev_minor, st.Ino, st.Btime.Sec, st.Btime.Nsec), nil
}

func unlink(f *os.File) error {
	dir, err := privateDir(filepath.Dir(f.Name()))
	if err != nil {
		return err
	}
	defer dir.Close()
	name := filepath.Base(f.Name())
	var st, cur unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || unix.Fstatat(int(dir.Fd()), name, &cur, unix.AT_SYMLINK_NOFOLLOW) != nil || st.Dev != cur.Dev || st.Ino != cur.Ino || cur.Nlink != 1 {
		return os.ErrInvalid
	}
	if err = unix.Unlinkat(int(dir.Fd()), name, 0); err != nil {
		return err
	}
	return dir.Sync()
}
