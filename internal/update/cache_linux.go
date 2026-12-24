package update

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func openCacheObject(path string, directory, remove bool) (*os.File, error) {
	flags := unix.O_CLOEXEC
	if directory {
		flags |= unix.O_DIRECTORY
	} else if remove {
		flags |= unix.O_PATH
	} else {
		flags |= unix.O_NONBLOCK
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{Flags: uint64(flags), Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// Include birth time because an inode number can be reused after unlink.
// A freshly opened O_TMPFILE has zero names until linkat publishes it.
func cacheIdentity(f *os.File) string {
	var st unix.Statx_t
	const required = unix.STATX_BTIME | unix.STATX_INO | unix.STATX_UID | unix.STATX_NLINK | unix.STATX_TYPE
	if unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, required, &st) != nil ||
		st.Mask&required != required || st.Uid != uint32(os.Geteuid()) || st.Ino == 0 {
		return ""
	}
	kind := st.Mode & unix.S_IFMT
	if kind != unix.S_IFDIR && (kind != unix.S_IFREG || st.Nlink > 1) {
		return ""
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", st.Dev_major, st.Dev_minor, st.Ino, st.Btime.Sec, st.Btime.Nsec)
}

func unlinkCacheObject(f *os.File, directory bool) error {
	parent, err := openCacheObject(filepath.Dir(f.Name()), true, false)
	if err != nil {
		return err
	}
	defer parent.Close()
	fd, name := int(parent.Fd()), filepath.Base(f.Name())
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	same := func(base string) bool {
		var now unix.Stat_t
		return unix.Fstatat(fd, base, &now, unix.AT_SYMLINK_NOFOLLOW) == nil && now.Ino == st.Ino && now.Dev == st.Dev
	}
	if !same(name) {
		return os.ErrInvalid
	}
	if directory {
		// Never move a directory containing a competitor's file.
		return unix.Unlinkat(fd, name, unix.AT_REMOVEDIR)
	}
	// Claim the public name privately and recheck the inode after the move.
	// If a competitor won the race, restore it without replacing any new entry.
	claim := ".hoptern-" + rand.Text()
	if err := unix.Renameat2(fd, name, fd, claim, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	err = os.ErrInvalid
	if same(claim) {
		err = unix.Unlinkat(fd, claim, 0)
	}
	if err != nil {
		_ = unix.Renameat2(fd, claim, fd, name, unix.RENAME_NOREPLACE)
	}
	return err
}
