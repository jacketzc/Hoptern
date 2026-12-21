package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"syscall"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/sys/unix"
)

type filesystem struct{ client *sftp.Client }
type file interface {
	io.ReaderAt
	io.WriterAt
	io.Closer
	Stat() (os.FileInfo, error)
	Chmod(os.FileMode) error
	Truncate(int64) error
}

func (fs filesystem) stat(name string) (os.FileInfo, error) {
	if fs.client != nil {
		return fs.client.Lstat(name)
	}
	return os.Lstat(name)
}

func (fs filesystem) checkParents(name string) error {
	for dir := path.Dir(name); dir != "/"; dir = path.Dir(dir) {
		info, err := fs.stat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("unsafe directory or symbolic link")
		}
	}
	return nil
}

func (fs filesystem) open(name string, flags int) (file, error) {
	if fs.client != nil {
		return fs.client.OpenFile(name, flags)
	}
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

func (fs filesystem) conflict(r *record) error {
	old, err := fs.stat(r.Destination)
	if errors.Is(err, os.ErrNotExist) {
		r.Replace = false
		return nil
	}
	if err != nil {
		return err
	}
	if r.Replace && old.Mode().IsRegular() && old.Size() == r.ExistingSize && old.ModTime().Equal(r.ExistingModified) {
		if fs.client != nil {
			if _, ok := fs.client.HasExtension("posix-rename@openssh.com"); !ok {
				return errors.Join(errConflict, errors.New("atomic replacement unavailable, rename or skip"))
			}
		}
		return nil
	}
	changed := r.Replace
	r.ExistingSize, r.ExistingModified, r.Replace = old.Size(), old.ModTime(), false
	if changed || !old.Mode().IsRegular() {
		return errors.Join(errConflict, errors.New("destination changed or is not a regular file"))
	}
	return errConflict
}

func (fs filesystem) commit(r *record) error {
	if fs.client != nil {
		if r.Replace {
			return fs.client.PosixRename(r.Temp, r.Destination)
		}
		// Prefer atomic create-if-absent. Some servers incorrectly implement
		// the v3 non-replacing RENAME with a replacing system rename.
		if _, ok := fs.client.HasExtension("hardlink@openssh.com"); ok {
			if err := fs.client.Link(r.Temp, r.Destination); err != nil {
				return err
			}
			// The final name is visible. Do not unlink a substituted object.
			info, err := fs.stat(r.Temp)
			if err != nil {
				return err
			}
			if err := r.owns(info); err != nil {
				return err
			}
			return fs.client.Remove(r.Temp)
		}
		return fs.client.Rename(r.Temp, r.Destination)
	}
	flags := uint(unix.RENAME_NOREPLACE)
	if r.Replace {
		flags = 0
	}
	dir, err := fs.open(path.Dir(r.Temp), os.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return err
	}
	defer dir.Close()
	fd := int(dir.(*os.File).Fd())
	if err := unix.Renameat2(fd, path.Base(r.Temp), fd, path.Base(r.Destination), flags); err != nil {
		return err
	}
	return dir.(*os.File).Sync()
}

func digest(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

func prefix(ctx context.Context, f file, size int64, want string) (hash.Hash, error) {
	h := sha256.New()
	buf := make([]byte, 32768)
	for off := int64(0); off < size; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		chunk := buf[:min(int64(len(buf)), size-off)]
		n, err := f.ReadAt(chunk, off)
		if err != nil {
			return nil, err
		}
		if n != len(chunk) {
			return nil, io.ErrUnexpectedEOF
		}
		h.Write(chunk)
		off += int64(n)
	}
	if digest(h) != want {
		return nil, errors.New("content verification failed, restart required")
	}
	return h, nil
}

func (r *record) checkSource(info os.FileInfo) error {
	if !info.Mode().IsRegular() || info.Size() < 0 {
		return errors.New("not a regular file")
	}
	if r.Temp != "" && (info.Size() != r.Size || !info.ModTime().Equal(r.Modified)) {
		return errors.New("source changed, restart required")
	}
	r.Size, r.Modified = info.Size(), info.ModTime()
	return nil
}

// SFTP v3 does not provide an inode. Bind the random exclusive name to
// its owner, private mode and verified contents. Local handles also carry
// device/inode and must never have additional hard links.
type objectID struct {
	Device, Inode uint64
	UID, GID      uint32
}

func identity(info os.FileInfo) (objectID, error) {
	if info.Mode().IsRegular() && info.Mode().Perm() == 0600 {
		switch st := info.Sys().(type) {
		case *syscall.Stat_t:
			if st.Nlink == 1 {
				return objectID{uint64(st.Dev), st.Ino, st.Uid, st.Gid}, nil
			}
		case *sftp.FileStat:
			return objectID{UID: st.UID, GID: st.GID}, nil
		}
	}
	return objectID{}, errors.New("unsafe partial file type, permissions or link count")
}

func partial(dest, id string) string { return path.Join(path.Dir(dest), ".hoptern-"+id+".part") }

func (r *record) owns(info os.FileInfo) error {
	id, err := identity(info)
	if err != nil {
		return err
	}
	if id != r.Owner || info.Size() < r.Offset {
		return errors.New("partial file replaced or shortened, restart required")
	}
	return nil
}

func (fs filesystem) verify(ctx context.Context, name string, r *record, source bool) error {
	info, err := fs.stat(name)
	if err != nil {
		return err
	}
	if source {
		if err := r.checkSource(info); err != nil {
			return err
		}
	} else if err := r.owns(info); err != nil {
		return err
	}
	if info.Size() != r.Size {
		return errors.New("file size changed during verification")
	}
	f, err := fs.open(name, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = prefix(ctx, f, r.Size, r.Digest)
	return err
}

func (fs filesystem) recoverCommit(ctx context.Context, r *record) (bool, error) {
	_, err := fs.stat(r.Temp)
	if err == nil {
		// The staged object still exists. Repeat all normal checks, including
		// conflict detection, before deciding whether to commit it.
		r.Committing = false
		return false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err = fs.verify(ctx, r.Destination, r, false); err != nil {
		return false, fmt.Errorf("cannot confirm previous commit: %w", err)
	}
	return true, nil
}

func (dst filesystem) openPartial(r *record) (file, error) {
	if r.Temp != "" {
		part, err := dst.stat(r.Temp)
		if err != nil {
			return nil, fmt.Errorf("missing or inaccessible partial file: %w", err)
		}
		if err := r.owns(part); err != nil {
			return nil, err
		}
		if r.Offset == 0 && part.Size() > 0 {
			return nil, errors.New("no confirmed prefix, choose a new name to restart")
		}
		return dst.open(r.Temp, os.O_RDWR)
	}
	temp := partial(r.Destination, newID())
	out, err := dst.open(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, err
	}
	if err = out.Chmod(0600); err == nil {
		var st os.FileInfo
		if st, err = out.Stat(); err == nil {
			r.Owner, err = identity(st)
		}
	}
	if err != nil {
		out.Close()
		return nil, err
	}
	r.Temp, r.Digest = temp, digest(sha256.New())
	return out, nil
}

func (m *Manager) copyFile(ctx context.Context, r *record, src, dst filesystem, info os.FileInfo, publish func() error) error {
	if err := r.checkSource(info); err != nil {
		return err
	}
	if err := dst.conflict(r); err != nil {
		return err
	}
	in, err := src.open(r.Source, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := dst.openPartial(r)
	if err != nil {
		return err
	}
	defer func() {
		if out != nil {
			out.Close()
		}
	}()
	st, err := out.Stat()
	if err != nil {
		return err
	}
	if err = r.owns(st); err != nil {
		return err
	}
	h, err := prefix(ctx, in, r.Offset, r.Digest)
	if err != nil {
		return fmt.Errorf("source prefix: %w", err)
	}
	if _, err = prefix(ctx, out, r.Offset, r.Digest); err != nil {
		return fmt.Errorf("partial file prefix: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if st.Size() > r.Offset {
		if err = out.Truncate(r.Offset); err != nil {
			return err
		}
	}
	r.VerifiedOffset = r.Offset
	r.State = Running
	if err = publish(); err != nil {
		return err
	}
	start, base := time.Now(), r.Offset
	buf := make([]byte, 32768)
	for r.Offset < r.Size {
		n, e := m.budget(ctx, int(min(r.Size-r.Offset, int64(len(buf)))))
		if e != nil {
			return e
		}
		if got, e := in.ReadAt(buf[:n], r.Offset); e != nil {
			return e
		} else if got != n {
			return io.ErrUnexpectedEOF
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if wrote, e := out.WriteAt(buf[:n], r.Offset); e != nil {
			return e
		} else if wrote != n {
			return io.ErrShortWrite
		}
		if r.FirstWriteOffset < 0 {
			r.FirstWriteOffset = r.Offset
		}
		h.Write(buf[:n])
		r.Offset += int64(n)
		r.Digest = digest(h)
		if elapsed := time.Since(start); elapsed >= 250*time.Millisecond {
			r.Speed = int64(float64(r.Offset-base) / elapsed.Seconds())
			start, base = time.Now(), r.Offset
		}
		if err = publish(); err != nil {
			return err
		}
	}
	r.State, r.Speed = Verifying, 0
	if err = publish(); err != nil {
		return err
	}
	if f, ok := out.(*os.File); ok {
		if err = f.Sync(); err != nil {
			return err
		}
	}
	if err = out.Close(); err != nil {
		return err
	}
	out = nil
	return m.finish(ctx, r, src, dst, publish)
}

func (m *Manager) finish(ctx context.Context, r *record, src, dst filesystem, publish func() error) error {
	var err error
	if err = src.checkParents(r.Source); err != nil {
		return err
	}
	if err = src.verify(ctx, r.Source, r, true); err != nil {
		return err
	}
	if err = dst.checkParents(r.Destination); err != nil {
		return err
	}
	before, err := dst.stat(r.Temp)
	if err != nil {
		return err
	}
	if err = dst.verify(ctx, r.Temp, r, false); err != nil {
		return err
	}
	if err = dst.conflict(r); err != nil {
		return err
	}
	r.Committing = true
	if err = publish(); err != nil {
		return err
	}
	if err = m.flush(ctx); err != nil {
		return fmt.Errorf("cannot save commit intent: %w", err)
	}
	if err = dst.checkParents(r.Destination); err != nil {
		return err
	}
	info, err := src.stat(r.Source)
	if err != nil {
		return err
	}
	if err = r.checkSource(info); err != nil {
		return err
	}
	st, err := dst.stat(r.Temp)
	if err != nil {
		return err
	}
	if err = r.owns(st); err != nil {
		return err
	}
	if st.Size() != r.Size || !st.ModTime().Equal(before.ModTime()) {
		return errors.New("partial file changed before commit")
	}
	if err = dst.conflict(r); err != nil {
		r.Committing = false
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return dst.commit(r)
}
