package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path"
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
	return os.OpenFile(name, flags|unix.O_NOFOLLOW, 0600)
}

func (fs filesystem) conflict(r *record) error {
	old, err := fs.stat(r.Destination)
	if errors.Is(err, os.ErrNotExist) {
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
	r.ExistingSize, r.ExistingModified, r.Replace = old.Size(), old.ModTime(), false
	return errConflict
}

func (fs filesystem) commit(r *record) error {
	if fs.client != nil {
		if r.Replace {
			return fs.client.PosixRename(r.Temp, r.Destination)
		}
		return fs.client.Rename(r.Temp, r.Destination)
	}
	flags := uint(unix.RENAME_NOREPLACE)
	if r.Replace {
		flags = 0
	}
	return unix.Renameat2(unix.AT_FDCWD, r.Temp, unix.AT_FDCWD, r.Destination, flags)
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
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	if r.Temp != "" && (info.Size() != r.Size || !info.ModTime().Equal(r.Modified)) {
		return errors.New("source changed, restart required")
	}
	r.Size, r.Modified = info.Size(), info.ModTime()
	return nil
}

func (m *Manager) copyFile(ctx context.Context, r *record, src, dst filesystem, publish func() error) error {
	if err := src.checkParents(r.Source); err != nil {
		return err
	}
	if err := dst.checkParents(r.Destination); err != nil {
		return err
	}
	info, err := src.stat(r.Source)
	if err != nil {
		return err
	}
	if err = r.checkSource(info); err != nil {
		return err
	}
	if err = dst.conflict(r); err != nil {
		return err
	}
	in, err := src.open(r.Source, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer in.Close()
	var out file
	if r.Temp == "" {
		temp := path.Join(path.Dir(r.Destination), ".hoptern-"+newID()+".part")
		out, err = dst.open(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL)
		if err != nil {
			return err
		}
		r.Temp = temp
		r.Digest = digest(sha256.New())
		if err = out.Chmod(0600); err != nil {
			out.Close()
			return err
		}
	} else {
		part, e := dst.stat(r.Temp)
		if e != nil {
			return e
		}
		if !part.Mode().IsRegular() || part.Size() < r.Offset {
			return errors.New("invalid or shortened partial file")
		}
		out, err = dst.open(r.Temp, os.O_RDWR)
		if err != nil {
			return err
		}
	}
	defer func() {
		if out != nil {
			out.Close()
		}
	}()
	h, err := prefix(ctx, in, r.Offset, r.Digest)
	if err != nil {
		return err
	}
	if _, err = prefix(ctx, out, r.Offset, r.Digest); err != nil {
		return err
	}
	if err = out.Truncate(r.Offset); err != nil {
		return err
	}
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
		h.Write(buf[:n])
		r.Offset += int64(n)
		r.Digest = digest(h)
		r.Speed = int64(float64(r.Offset-base) / time.Since(start).Seconds())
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
	if _, err = prefix(ctx, in, r.Size, r.Digest); err != nil {
		return err
	}
	if err = dst.checkParents(r.Destination); err != nil {
		return err
	}
	part, err := dst.stat(r.Temp)
	if err != nil {
		return err
	}
	if !part.Mode().IsRegular() || part.Size() != r.Size {
		return errors.New("partial file changed")
	}
	check, err := dst.open(r.Temp, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer check.Close()
	if _, err = prefix(ctx, check, r.Size, r.Digest); err != nil {
		return err
	}
	info, err = src.stat(r.Source)
	if err != nil {
		return err
	}
	if err = r.checkSource(info); err != nil {
		return err
	}
	if err = dst.conflict(r); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return dst.commit(r)
}
