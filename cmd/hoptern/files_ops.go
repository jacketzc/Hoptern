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
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/pkg/sftp"
)

func fileLink(c *sftp.Client, name string) (string, error) {
	if c == nil {
		return os.Readlink(name)
	}
	return c.ReadLink(name)
}

func fileLstat(c *sftp.Client, name string) (os.FileInfo, error) {
	if c == nil {
		return localEntryInfo(name)
	}
	return c.Lstat(name)
}

// The browser resolves explicitly opened links before handing off a directory.
// Never implicitly redirect an operation through a link or a ".." component.
func checkFileDir(c *sftp.Client, dir string) error {
	paths := filePaths(c != nil)
	if !paths.IsAbs(dir) || paths.Clean(dir) != dir {
		return os.ErrInvalid
	}
	if c == nil {
		f, err := openLocalEntry(dir, true)
		if err != nil {
			return err
		}
		return f.Close()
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
			return fmt.Errorf("%q: %w", current, errNotDirectory)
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
		return errStaleEntry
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
	paths := filePaths(c != nil)
	var mode uint64
	switch op {
	case "touch", "mkdir", "rename":
		if !paths.ValidName(value) {
			return os.ErrInvalid
		}
		name := paths.Join(dir, value)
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
		if value != paths.Dir(value) {
			value = strings.TrimSuffix(value, paths.Separator())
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
		for _, e := range entries {
			if e.FileInfo == nil || (!e.Mode().IsRegular() && !e.IsDir() && !e.link()) {
				return errors.ErrUnsupported
			}
		}
	}
	for _, e := range entries {
		if e.FileInfo == nil || !paths.ValidName(e.Name()) || e.path != paths.Join(dir, e.Name()) {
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
				err = moveFile(ctx, c, e, paths.Join(value, e.Name()))
			case "rename":
				err = moveFile(ctx, c, e, paths.Join(dir, value))
			case "copy":
				err = copyLocalEntry(ctx, e, value)
			case "chmod":
				if e.Mode()&os.ModeSymlink != 0 {
					err = errLink
				} else if c != nil {
					err = c.Chmod(e.path, os.FileMode(mode))
				} else {
					err = chmodLocalEntry(e.path, os.FileMode(mode))
				}
			}
		}
		if err != nil {
			return fmt.Errorf("%s %q: %w", op, e.Name(), err)
		}
	}
	return nil
}

// SFTP v3 RENAME specifies failure for an existing destination. Some
// servers implement a replacing rename instead. Recheck the name immediately
// before the request, never use posix-rename, and do not infer atomicity.
func renameRemoteNew(ctx context.Context, c *sftp.Client, e fileEntry, to string) error {
	if err := checkFileDir(c, path.Dir(e.path)); err != nil {
		return err
	}
	if err := checkFileDir(c, path.Dir(to)); err != nil {
		return err
	}
	if err := checkFileEntry(c, e); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := c.Lstat(to); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := c.Rename(e.path, to); err != nil {
		return err
	}
	return checkFileEntry(c, fileEntry{e.FileInfo, to})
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
			return errStaleEntry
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
		return renameLocalEntry(nil, e.path, to)
	}
	if !e.Mode().IsRegular() || !remote.SupportsHardlink(c) {
		return renameRemoteNew(ctx, c, e, to)
	}
	// RENAME alone can clobber a competing destination on a replacing
	// server. SFTP v3 has no inode comparison or conditional unlink, so
	// retain both identity checks when exclusive linking is available.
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
		err = checkFileEntry(c, e)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		var proof *moveProof
		proof, err = newMoveProof(c, path.Dir(e.path))
		if err == nil {
			if err = proof.verify(ctx, e, to); err == nil {
				err = proof.retireMoveSource(ctx, e, to)
			}
			// Never recurse. A retained claim prevents directory removal.
			if cleanup := c.RemoveDirectory(proof.dir); cleanup != nil {
				err = errors.Join(err, fmt.Errorf("inspect %q: %w", proof.dir, cleanup))
			}
		} else if stale := verifyMove(ctx, c, e, to); stale != nil {
			err = errors.Join(err, stale)
		}
	}
	if err != nil {
		return fmt.Errorf("link created at %q, check both names: %w", to, err)
	}
	return nil
}

// Never unlink the public source after a long comparison. Claim the
// entry in a new private directory, then compare that exact object again.
// If it changed, restore only via no-replace Link and keep the claim.
func (p *moveProof) retireMoveSource(ctx context.Context, e fileEntry, to string) error {
	c := p.client
	claimed := path.Join(p.dir, rand.Text())
	if err := p.checkDir(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.Rename(e.path, claimed); err != nil {
		return fmt.Errorf("check %q: %w", claimed, err)
	}
	previous := e.path
	e.path = claimed
	err := checkFileEntry(c, e)
	if err == nil {
		err = p.verify(ctx, e, to)
	}
	if err == nil {
		err = ctx.Err()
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
	return nil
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
		return errStaleEntry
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
	key := filePaths(false).Key
	if key(dest) == key(e.path) || strings.HasPrefix(key(dest), key(e.path)+string(os.PathSeparator)) {
		return os.ErrInvalid
	}
	final := filepath.Join(dest, e.Name())
	if _, err := os.Lstat(final); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temp, err := os.MkdirTemp(dest, ".hoptern-copy-")
	if err != nil {
		return err
	}
	identity, err := localEntryInfo(temp)
	if err != nil {
		return err
	}
	if !identity.IsDir() {
		return errStaleEntry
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
	if opened, err := dir.Stat(); err != nil || !os.SameFile(identity, opened) {
		dir.Close()
		return errStaleEntry
	}
	stage := copyStage{root: root, identity: identity}
	defer stage.cleanup()
	defer dir.Close()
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
			return errStaleEntry
		}
	}
	if !s.inPlace() {
		return errStaleEntry
	}
	if err := renameLocalEntry(dir, name, final); err != nil {
		return err
	}
	s.created = nil
	return nil
}

func (s *copyStage) inPlace() bool {
	now, err := localEntryInfo(s.root.Name())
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
	// Windows pins the staging directory until the last root handle closes.
	s.root.Close()
	if s.inPlace() {
		removeLocalDirectory(s.root.Name())
	}
}

func (s *copyStage) copyLocalTree(ctx context.Context, e fileEntry, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !e.IsDir() && !e.Mode().IsRegular() {
		return fmt.Errorf("%q: %w", e.Name(), errors.ErrUnsupported)
	}
	src, err := openLocalEntry(e.path, e.IsDir())
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Type() != e.Mode().Type() || !os.SameFile(info, e.FileInfo) {
		return errStaleEntry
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
			return errStaleEntry
		}
		entry := fileEntry{created, to}
		s.created = append(s.created, entry)
		children, err := src.Readdir(-1)
		if err != nil {
			return err
		}
		for _, child := range children {
			next := fileEntry{FileInfo: child, path: filepath.Join(e.path, child.Name())}
			if err := s.copyLocalTree(ctx, next, filepath.Join(to, child.Name())); err != nil {
				return err
			}
		}
		if !s.owns(entry) {
			return errStaleEntry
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
		return errStaleEntry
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
