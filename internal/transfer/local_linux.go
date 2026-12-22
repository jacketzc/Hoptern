package transfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func openLocal(name string, flags int) (file, error) {
	mode := uint64(0)
	if flags&os.O_CREATE != 0 {
		mode = 0600
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, name, &unix.OpenHow{Flags: uint64(flags | unix.O_CLOEXEC | unix.O_NONBLOCK), Mode: mode, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func localVersion(opened os.FileInfo, v *destinationVersion) {
	if st, ok := opened.Sys().(*syscall.Stat_t); ok {
		v.Device, v.Inode = uint64(st.Dev), st.Ino
		v.ChangeNS = st.Ctim.Nano()
	}
}

func (fs filesystem) commitLocal(ctx context.Context, r *record) error {
	// Recheck the local payload after the potentially long destination scan.
	before, err := fs.stat(r.Temp)
	if err != nil {
		return err
	}
	if err = r.owns(before); err != nil {
		return err
	}
	if r.Replace {
		if err := fs.verify(ctx, r.Temp, r, false); err != nil {
			return err
		}
		current, e := fs.stat(r.Destination)
		if e != nil {
			return e
		}
		id, ok := current.Sys().(*syscall.Stat_t)
		if !ok || r.Existing == nil || uint64(id.Dev) != r.Existing.Device || id.Ino != r.Existing.Inode || id.Ctim.Nano() != r.Existing.ChangeNS || current.Size() != r.ExistingSize || !current.ModTime().Equal(r.ExistingModified) {
			r.Replace, r.Committing = false, false
			return errors.Join(errConflict, errors.New("destination changed during publication"))
		}
	}
	flags := uint(unix.RENAME_NOREPLACE)
	if r.Replace {
		flags = 0
	}
	dir, err := fs.open(filepath.Dir(r.Temp), os.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return err
	}
	defer dir.Close()
	st, err := fs.stat(r.Temp)
	if err != nil {
		return err
	}
	if err = r.owns(st); err != nil {
		return err
	}
	if !os.SameFile(before, st) || !st.ModTime().Equal(before.ModTime()) ||
		st.Sys().(*syscall.Stat_t).Ctim != before.Sys().(*syscall.Stat_t).Ctim {
		return errors.New("partial changed during final verification")
	}
	if st.Size() != r.Size {
		return errors.New("partial file size changed before publication")
	}
	fd := int(dir.(*os.File).Fd())
	if err := unix.Renameat2(fd, filepath.Base(r.Temp), fd, filepath.Base(r.Destination), flags); err != nil {
		if errors.Is(err, os.ErrExist) {
			r.Committing = false
			if e := fs.conflict(ctx, r); e != nil {
				return e
			}
		}
		return err
	}
	return dir.(*os.File).Sync()
}

func localIdentity(info os.FileInfo) (objectID, bool) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && info.Mode().Perm() == 0600 && st.Nlink == 1 {
		return objectID{uint64(st.Dev), st.Ino, st.Uid, st.Gid}, true
	}
	return objectID{}, false
}

func openLocalDir(name string) (file, error) { return openLocal(name, os.O_RDONLY|unix.O_DIRECTORY) }

func mkdirLocal(name string) error {
	parent, err := openLocalDir(filepath.Dir(name))
	if err != nil {
		return err
	}
	defer parent.Close()
	return unix.Mkdirat(int(parent.(*os.File).Fd()), filepath.Base(name), 0700)
}

func (fs filesystem) discardLocal(ctx context.Context, r *record, before os.FileInfo) error {
	if before.Size() != r.Offset || filepath.Dir(r.Temp) != filepath.Dir(r.Destination) {
		return errStage
	}
	parent, err := fs.open(filepath.Dir(r.Temp), os.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return err
	}
	defer parent.Close()
	fd := int(parent.(*os.File).Fd())
	name := filepath.Base(r.Temp)
	var st unix.Stat_t
	if err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if uint64(st.Dev) != r.Owner.Device || st.Ino != r.Owner.Inode || st.Nlink != 1 || st.Size != r.Offset ||
		st.Ctim.Nano() != before.Sys().(*syscall.Stat_t).Ctim.Nano() {
		return errStage
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// A private no-replace claim closes the public-name substitution window.
	claim := ".hoptern-" + newID() + ".discard"
	if err = unix.Renameat2(fd, name, fd, claim, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	var pinned unix.Stat_t
	if err = unix.Fstatat(fd, claim, &pinned, unix.AT_SYMLINK_NOFOLLOW); err != nil ||
		pinned.Dev != st.Dev || pinned.Ino != st.Ino || pinned.Nlink != 1 || pinned.Size != st.Size || ctx.Err() != nil {
		_ = unix.Renameat2(fd, claim, fd, name, unix.RENAME_NOREPLACE)
		return errStage
	}
	if err = unix.Unlinkat(fd, claim, 0); err != nil {
		_ = unix.Renameat2(fd, claim, fd, name, unix.RENAME_NOREPLACE)
	}
	return err
}

const connectionReset = unix.ECONNRESET

func destinationBase(name string) string         { return filepath.Base(name) }
func statLocal(name string) (os.FileInfo, error) { return os.Lstat(name) }
func sameLocal(a, b os.FileInfo) bool            { return os.SameFile(a, b) }
