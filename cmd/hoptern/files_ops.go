package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/pkg/sftp"
	"golang.org/x/sys/unix"
)

func fileLink(c *sftp.Client, name string) (string, error) {
	if c == nil {
		return os.Readlink(name)
	}
	return c.ReadLink(name)
}

func fileLstat(c *sftp.Client, name string) (os.FileInfo, error) {
	if c == nil {
		return os.Lstat(name)
	}
	return c.Lstat(name)
}

// The browser resolves explicitly opened links before handing off a directory.
// Never implicitly redirect an operation through a link or a ".." component.
func checkFileDir(c *sftp.Client, dir string) error {
	if !path.IsAbs(dir) || path.Clean(dir) != dir {
		return os.ErrInvalid
	}
	if dir == "/" {
		return nil
	}
	current := "/"
	for part := range strings.SplitSeq(dir[1:], "/") {
		current = path.Join(current, part)
		info, err := fileLstat(c, current)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%q: %w", current, unix.ENOTDIR)
		}
	}
	return nil
}

// SFTP v3 has no inode identifier. Compare the type, mode, size and
// modification time before acting on the user's listing snapshot.
func checkFileEntry(c *sftp.Client, e fileEntry) error {
	now, err := fileLstat(c, e.path)
	if err != nil {
		return err
	}
	if !sameFileEntry(e, now, c != nil) {
		return unix.ESTALE
	}
	return nil
}

func sameFileEntry(e fileEntry, now os.FileInfo, remote bool) bool {
	return now.Mode() == e.Mode() && now.Size() == e.Size() && now.ModTime().Equal(e.ModTime()) && (remote || os.SameFile(now, e.FileInfo))
}

func runFileOp(ctx context.Context, c *sftp.Client, op, dir, value string, entries []fileEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkFileDir(c, dir); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var mode uint64
	switch op {
	case "touch", "mkdir", "rename":
		if !fileNameOK(value) {
			return os.ErrInvalid
		}
		name := path.Join(dir, value)
		switch op {
		case "mkdir":
			if c != nil {
				return c.Mkdir(name)
			}
			return os.Mkdir(name, 0755)
		case "touch":
			const flags = os.O_CREATE | os.O_EXCL | os.O_WRONLY
			var f io.Closer
			var err error
			if c != nil {
				f, err = c.OpenFile(name, flags)
			} else {
				f, err = os.OpenFile(name, flags, 0644)
			}
			if err != nil {
				return err
			}
			return f.Close()
		case "rename":
			if len(entries) != 1 {
				return os.ErrInvalid
			}
		}
	case "move", "copy":
		if op == "copy" && c != nil {
			return errors.ErrUnsupported
		}
		if value != "/" {
			value = strings.TrimSuffix(value, "/")
		}
		if err := checkFileDir(c, value); err != nil {
			return err
		}
	case "chmod":
		var err error
		mode, err = strconv.ParseUint(value, 8, 9)
		if err != nil {
			return err
		}
	case "delete":
	default:
		return errors.ErrUnsupported
	}
	if len(entries) == 0 {
		return os.ErrInvalid
	}
	if c != nil && (op == "move" || op == "rename") {
		if err := remoteMoveSupport(c, entries); err != nil {
			return err
		}
	}
	for _, e := range entries {
		if e.FileInfo == nil || !fileNameOK(e.Name()) || e.path != path.Join(dir, e.Name()) {
			return os.ErrInvalid
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		err := checkFileEntry(c, e)
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			switch op {
			case "delete":
				if c == nil {
					err = os.RemoveAll(e.path)
				} else {
					err = removeSFTPEntry(ctx, c, e)
				}
			case "move":
				err = moveFile(ctx, c, e, path.Join(value, e.Name()))
			case "rename":
				err = moveFile(ctx, c, e, path.Join(dir, value))
			case "copy":
				err = copyLocalEntry(ctx, e, value)
			case "chmod":
				if e.Mode()&os.ModeSymlink != 0 {
					err = unix.ELOOP
				} else if c != nil {
					err = c.Chmod(e.path, os.FileMode(mode))
				} else {
					err = unix.Fchmodat(unix.AT_FDCWD, e.path, uint32(mode), unix.AT_SYMLINK_NOFOLLOW)
				}
			}
		}
		if err != nil {
			return fmt.Errorf("%s %q: %w", op, e.Name(), err)
		}
	}
	return nil
}

var (
	errRemoteMove  = fmt.Errorf("remote move requires hardlink@openssh.com v1: %w", errors.ErrUnsupported)
	errRemoteEntry = fmt.Errorf("no atomic no-replace rename for remote directories or links: %w", errors.ErrUnsupported)
)

// Reject mixed selections before the first mutation. Neither ordinary v3
// rename nor posix-rename promises exclusive creation for these types.
func remoteMoveSupport(c *sftp.Client, entries []fileEntry) error {
	for _, e := range entries {
		if e.FileInfo == nil || !e.Mode().IsRegular() {
			return errRemoteEntry
		}
	}
	if !remote.SupportsHardlink(c) {
		return errRemoteMove
	}
	return nil
}

// SFTP v3 timestamps only resolve seconds. A newly linked destination
// pins the selected content even if a competing writer replaces the source.
// Compare fresh handles before unlinking, and keep both names on any doubt.
func verifyMove(ctx context.Context, c *sftp.Client, e fileEntry, to string) error {
	dst, err := c.Open(to)
	if err != nil {
		return err
	}
	defer dst.Close()
	src, err := c.Open(e.path)
	if err != nil {
		return err
	}
	defer src.Close()
	var a, b [32768]byte
	for off := int64(0); off < e.Size(); {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(int64(len(a)), e.Size()-off)
		if _, err := io.ReadFull(dst, a[:n]); err != nil {
			return err
		}
		if _, err := io.ReadFull(src, b[:n]); err != nil {
			return err
		}
		if !bytes.Equal(a[:n], b[:n]) {
			return unix.ESTALE
		}
		off += n
	}
	if err := checkFileEntry(c, fileEntry{FileInfo: e.FileInfo, path: to}); err != nil {
		return err
	}
	return checkFileEntry(c, e)
}

func moveFile(ctx context.Context, c *sftp.Client, e fileEntry, to string) error {
	if c == nil {
		return unix.Renameat2(unix.AT_FDCWD, e.path, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	}
	// Some SFTP servers replace existing names even with standard Rename.
	// Link creates the destination exclusively in a single server operation.
	if err := c.Link(e.path, to); err != nil {
		if _, statErr := c.Lstat(to); statErr == nil {
			return os.ErrExist
		}
		return err
	}
	// Once linked, never roll back by deleting a potentially changed name.
	// Recheck both names against the selection before unlinking the source.
	err := checkFileEntry(c, fileEntry{FileInfo: e.FileInfo, path: to})
	if err == nil {
		err = verifyMove(ctx, c, e, to)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = retireMoveSource(ctx, c, e, to)
	}
	if err != nil {
		return fmt.Errorf("link created at %q, check both names: %w", to, err)
	}
	return nil
}

// Never unlink the public source after a long comparison. Claim the
// entry in a new private directory, then compare that exact object again.
// If it changed, restore only via no-replace Link and keep the claim.
func retireMoveSource(ctx context.Context, c *sftp.Client, e fileEntry, to string) error {
	dir := path.Join(path.Dir(e.path), ".hoptern-move-"+rand.Text())
	if err := c.Mkdir(dir); err != nil {
		return err
	}
	if err := c.Chmod(dir, 0700); err != nil {
		return err
	}
	info, err := c.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return unix.ESTALE
	}
	claimed := path.Join(dir, rand.Text())
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = c.Rename(e.path, claimed); err != nil {
		return fmt.Errorf("check %q: %w", claimed, err)
	}
	previous := e.path
	e.path = claimed
	if err = checkFileEntry(c, e); err == nil {
		err = verifyMove(ctx, c, e, to)
	}
	if err != nil {
		if st, statErr := c.Lstat(claimed); statErr == nil && st.Mode().IsRegular() {
			_ = c.Link(claimed, previous)
		}
		return fmt.Errorf("source retained at %q: %w", claimed, err)
	}
	if err = c.Remove(claimed); err != nil {
		return fmt.Errorf("check %q: %w", claimed, err)
	}
	return c.RemoveDirectory(dir)
}

func removeSFTPEntry(ctx context.Context, c *sftp.Client, e fileEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !e.IsDir() {
		return c.Remove(e.path)
	}
	resolved, entries, err := listFiles(ctx, c, e.path)
	if err != nil {
		return err
	}
	if resolved != e.path {
		return unix.ESTALE
	}
	for _, child := range entries {
		// Check the parent before each removal, even if another client
		// changed the directory after the listing.
		if err := checkFileDir(c, e.path); err != nil {
			return err
		}
		if err := checkFileEntry(c, child); err != nil {
			return err
		}
		if err := removeSFTPEntry(ctx, c, child); err != nil {
			return fmt.Errorf("%q: %w", child.Name(), err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.RemoveDirectory(e.path)
}

// Keep incomplete local copies private. Only publish the new name once
// the whole tree has been copied, without replacing any existing object.
func copyLocalEntry(ctx context.Context, e fileEntry, dest string) error {
	if dest == e.path || strings.HasPrefix(dest, e.path+"/") {
		return os.ErrInvalid
	}
	final := path.Join(dest, e.Name())
	if _, err := os.Lstat(final); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temp, err := os.MkdirTemp(dest, ".hoptern-copy-")
	if err != nil {
		return err
	}
	identity, err := os.Lstat(temp)
	if err != nil {
		return err
	}
	if !identity.IsDir() {
		return unix.ESTALE
	}
	root, err := os.OpenRoot(temp)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	if opened, err := dir.Stat(); err != nil || !os.SameFile(identity, opened) {
		return unix.ESTALE
	}
	stage := copyStage{root: root, identity: identity}
	defer stage.cleanup()
	if err := stage.copyLocalTree(ctx, e, e.Name()); err != nil {
		return err
	}
	return stage.publish(ctx, dir, e.Name(), final)
}

// Use the opened staging directory for writes and cleanup even if another
// process moves it. Remove only the entries we created, children first.
type copyStage struct {
	root     *os.Root
	identity os.FileInfo
	created  []fileEntry
}

func (s *copyStage) publish(ctx context.Context, dir *os.File, name, final string) error {
	// Check the top-level item last, just before the no-replace rename.
	for i := len(s.created) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.owns(s.created[i]) {
			return unix.ESTALE
		}
	}
	if !s.inPlace() {
		return unix.ESTALE
	}
	if err := unix.Renameat2(int(dir.Fd()), name, unix.AT_FDCWD, final, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	s.created = nil
	return nil
}

func (s *copyStage) inPlace() bool {
	now, err := os.Lstat(s.root.Name())
	return err == nil && os.SameFile(s.identity, now)
}

func (s *copyStage) owns(entry fileEntry) bool {
	now, err := s.root.Lstat(entry.path)
	return err == nil && os.SameFile(entry.FileInfo, now)
}

func (s *copyStage) cleanup() {
	for i := len(s.created) - 1; i >= 0; i-- {
		entry := s.created[i]
		if s.owns(entry) {
			s.root.Remove(entry.path)
		}
	}
	if s.inPlace() {
		unix.Unlinkat(unix.AT_FDCWD, s.root.Name(), unix.AT_REMOVEDIR)
	}
}

func (s *copyStage) copyLocalTree(ctx context.Context, e fileEntry, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !e.IsDir() && !e.Mode().IsRegular() {
		return fmt.Errorf("%q: %w", e.Name(), errors.ErrUnsupported)
	}
	// Keep regular-file opens nonblocking until the descriptor can be
	// checked. Directory opens can reject a replacement FIFO outright.
	flags := os.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK
	if e.IsDir() {
		flags |= unix.O_DIRECTORY
	}
	src, err := os.OpenFile(e.path, flags, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Type() != e.Mode().Type() || !os.SameFile(info, e.FileInfo) {
		return unix.ESTALE
	}
	if e.IsDir() {
		if err := s.root.Mkdir(to, 0700); err != nil {
			return err
		}
		created, err := s.root.Lstat(to)
		if err != nil {
			return err
		}
		if !created.IsDir() {
			return unix.ESTALE
		}
		entry := fileEntry{created, to}
		s.created = append(s.created, entry)
		children, err := src.Readdir(-1)
		if err != nil {
			return err
		}
		for _, child := range children {
			next := fileEntry{FileInfo: child, path: path.Join(e.path, child.Name())}
			if err := s.copyLocalTree(ctx, next, path.Join(to, child.Name())); err != nil {
				return err
			}
		}
		if !s.owns(entry) {
			return unix.ESTALE
		}
		return s.root.Chmod(to, e.Mode().Perm())
	}
	out, err := s.root.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, e.Mode().Perm())
	if err != nil {
		return err
	}
	created, err := out.Stat()
	if err != nil {
		out.Close()
		return err
	}
	s.created = append(s.created, fileEntry{created, to})
	n, err := io.Copy(out, fileCopyReader{ctx, io.LimitReader(src, info.Size())})
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	if n != e.Size() {
		return unix.ESTALE
	}
	return checkFileEntry(nil, e)
}

type fileCopyReader struct {
	ctx context.Context
	src io.Reader
}

func (r fileCopyReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}
