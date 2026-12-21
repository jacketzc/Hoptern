package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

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
				err = moveFile(c, e.path, path.Join(value, e.Name()))
			case "rename":
				err = moveFile(c, e.path, path.Join(dir, value))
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

func moveFile(c *sftp.Client, from, to string) error {
	if c == nil {
		return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	}
	// Some servers implement even the standard rename with replacement.
	// Reject existing files (including dangling links) before asking.
	if _, err := c.Lstat(to); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return c.Rename(from, to)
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
	defer os.RemoveAll(temp)
	stage := path.Join(temp, e.Name())
	if err := copyLocalTree(ctx, e, stage); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return moveFile(nil, stage, final)
}

func copyLocalTree(ctx context.Context, e fileEntry, to string) error {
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
		if err := os.Mkdir(to, 0700); err != nil {
			return err
		}
		children, err := src.Readdir(-1)
		if err != nil {
			return err
		}
		for _, child := range children {
			next := fileEntry{FileInfo: child, path: path.Join(e.path, child.Name())}
			if err := copyLocalTree(ctx, next, path.Join(to, child.Name())); err != nil {
				return err
			}
		}
		return os.Chmod(to, e.Mode().Perm())
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, e.Mode().Perm())
	if err != nil {
		return err
	}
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
