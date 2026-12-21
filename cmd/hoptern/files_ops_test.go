package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
	"golang.org/x/sys/unix"
)

func TestFilesOperations(t *testing.T) {
	for _, side := range []string{"local", "sftp"} {
		t.Run(side, func(t *testing.T) {
			dir := t.TempDir()
			var client *sftp.Client
			if side == "sftp" {
				client = browserSFTP(t, dir)
			}
			entries := func(names ...string) []fileEntry {
				t.Helper()
				_, all, err := listFiles(t.Context(), client, dir)
				if err != nil {
					t.Fatal(err)
				}
				var out []fileEntry
				for _, name := range names {
					for _, e := range all {
						if e.Name() == name {
							out = append(out, e)
						}
					}
				}
				if len(out) != len(names) {
					t.Fatalf("missing item in %q", names)
				}
				return out
			}
			run := func(op, value string, names ...string) error {
				return runFileOp(t.Context(), client, op, dir, value, entries(names...))
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, bad := range []string{"", ".", "..", "a/b", "../outside", "a\x00b"} {
				if !errors.Is(run("touch", bad), os.ErrInvalid) {
					t.Fatal("accepted invalid name")
				}
			}
			must(run("touch", "a"))
			must(run("mkdir", "folder"))
			must(run("rename", "b", "a"))
			must(run("chmod", "640", "b"))
			if got := entries("b")[0].Mode().Perm(); got != 0640 {
				t.Fatalf("mode = %o", got)
			}
			if run("chmod", "1777", "b") == nil {
				t.Fatal("accepted bits outside rwx")
			}
			must(run("touch", "target"))
			target := path.Join(dir, "target")
			must(os.WriteFile(target, []byte("preserve"), 0600))
			if run("touch", "target") == nil || !errors.Is(run("rename", "target", "b"), os.ErrExist) {
				t.Fatal("created over an existing file")
			}
			stale := entries("target")
			must(os.WriteFile(target, []byte("changed"), 0600))
			if err := runFileOp(t.Context(), client, "delete", dir, "", stale); !errors.Is(err, unix.ESTALE) {
				t.Fatalf("accepted stale selection: %v", err)
			}

			folder := path.Join(dir, "folder")
			must(run("move", folder, "b"))
			must(os.Symlink("target", path.Join(dir, "link")))
			must(os.Symlink("..", path.Join(folder, "cycle")))
			must(os.Symlink("../target", path.Join(folder, "nested")))
			raw, err := fileLink(client, path.Join(dir, "link"))
			must(err)
			if raw != "target" || run("chmod", "000", "link") == nil {
				t.Fatal("implicit link traversal")
			}
			if run("move", path.Join(folder, "cycle"), "target") == nil {
				t.Fatal("implicit destination link traversal")
			}
			if err := run("copy", t.TempDir(), "folder"); !errors.Is(err, errors.ErrUnsupported) {
				t.Fatalf("unsafe or unsupported copy: %v", err)
			}
			must(run("delete", "", "link", "folder"))
			if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("directory remains")
			}
			data, err := os.ReadFile(target)
			must(err)
			if string(data) != "changed" {
				t.Fatal("link target changed")
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := runFileOp(ctx, client, "delete", dir, "", entries("target")); !errors.Is(err, context.Canceled) {
				t.Fatal("ignored cancellation")
			}
		})
	}
}

func TestFilesOpLocalCopy(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(path.Join(src, "tree", "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path.Join(src, "tree", "file"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	_, entries, err := listFiles(t.Context(), nil, src)
	if err != nil {
		t.Fatal(err)
	}
	copyTo := func(dir string) error { return runFileOp(t.Context(), nil, "copy", src, dir, entries) }
	if err := copyTo(path.Join(src, "tree", "empty")); err == nil {
		t.Fatal("copy into descendant")
	}
	if err := copyTo(dst); err != nil {
		t.Fatal(err)
	}
	if err := copyTo(dst); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrote destination: %v", err)
	}
	if all, err := os.ReadDir(dst); err != nil || len(all) != 1 {
		t.Fatal("temporary copy remains")
	}
	if d, err := os.Stat(path.Join(dst, "tree", "empty")); err != nil || !d.IsDir() {
		t.Fatal("empty directory missing")
	}
	if data, err := os.ReadFile(path.Join(dst, "tree", "file")); err != nil || string(data) != "sample" {
		t.Fatal("missing or changed content")
	}
}

func TestFilesOpCopyRejectsFIFOSwap(t *testing.T) {
	for _, tc := range []struct {
		name       string
		makeSource func(string) error
		want       error
	}{
		{"regular file", func(name string) error { return os.WriteFile(name, nil, 0600) }, unix.ESTALE},
		{"directory", func(name string) error { return os.Mkdir(name, 0700) }, unix.ENOTDIR},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := path.Join(t.TempDir(), "source")
			dest := t.TempDir()
			if err := tc.makeSource(source); err != nil {
				t.Fatal(err)
			}
			info, err := os.Lstat(source)
			if err != nil {
				t.Fatal(err)
			}
			// Keep the original inode alive so the replacement is unambiguous.
			if err := os.Rename(source, source+".original"); err != nil {
				t.Fatal(err)
			}
			if err := unix.Mkfifo(source, 0600); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() { result <- copyLocalEntry(t.Context(), fileEntry{info, source}, dest) }()
			select {
			case err := <-result:
				if !errors.Is(err, tc.want) {
					t.Fatalf("expected FIFO rejection %v, got %v", tc.want, err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("copy blocked opening a FIFO")
			}
			if _, err := os.Lstat(path.Join(dest, info.Name())); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("copy created a destination: %v", err)
			}
		})
	}
}

// Interpose on the actual SFTP mutation after the browser's preflight.
type competingMove struct {
	sftp.FileCmder
	replaceSource bool
}

func (m competingMove) Filecmd(r *sftp.Request) error {
	if r.Method != "Link" && r.Method != "Rename" {
		return m.FileCmder.Filecmd(r)
	}
	if m.replaceSource {
		if err := m.FileCmder.Filecmd(r); err != nil {
			return err
		}
		if err := m.FileCmder.Filecmd(&sftp.Request{Method: "Remove", Filepath: r.Filepath}); err != nil {
			return err
		}
		return m.FileCmder.Filecmd(&sftp.Request{Method: "Rename", Filepath: "/other", Target: r.Filepath})
	}
	if err := m.FileCmder.Filecmd(&sftp.Request{Method: "Rename", Filepath: "/other", Target: r.Target}); err != nil {
		return err
	}
	if r.Method == "Rename" {
		// Model the replacing Rename used by sftp.NewServer on Linux.
		return m.FileCmder.(sftp.PosixRenameFileCmder).PosixRename(r)
	}
	return m.FileCmder.Filecmd(r)
}

func TestFilesRemoteMoveRaces(t *testing.T) {
	for _, tc := range []struct {
		name, op, value, dest string
		replaceSource         bool
	}{
		{"rename-existing", "rename", "target", "/target", false},
		{"move-existing", "move", "/folder", "/folder/source", false},
		{"changed-source", "rename", "target", "/target", true},
		{"same-metadata", "move", "/folder", "/folder/source", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handlers := sftp.InMemHandler()
			handlers.FileCmd = competingMove{handlers.FileCmd, tc.replaceSource}
			left, right := net.Pipe()
			server := sftp.NewRequestServer(left, handlers)
			go server.Serve()
			t.Cleanup(func() { right.Close(); server.Close() })
			c, err := sftp.NewClientPipe(right, right)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err := c.Mkdir("/folder"); err != nil {
				t.Fatal(err)
			}
			other := "other"
			if tc.name == "same-metadata" {
				other = "two"
			}
			for name, data := range map[string]string{"/source": "one", "/other": other} {
				f, err := c.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.Write([]byte(data)); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			info, err := c.Lstat("/source")
			if err != nil {
				t.Fatal(err)
			}
			err = runFileOp(t.Context(), c, tc.op, "/", tc.value, []fileEntry{{info, "/source"}})
			want := os.ErrExist
			sourceSize, destSize := int64(3), int64(len(other))
			if tc.replaceSource {
				want = unix.ESTALE
				sourceSize, destSize = destSize, sourceSize
			}
			if tc.name == "same-metadata" {
				f, e := c.Open("/source")
				if e != nil {
					t.Fatal(e)
				}
				got, e := io.ReadAll(f)
				f.Close()
				if e != nil || string(got) != "two" {
					t.Fatal("replacement not preserved")
				}
			}
			if !errors.Is(err, want) {
				t.Fatalf("expected %v, got %v", want, err)
			}
			for name, size := range map[string]int64{"/source": sourceSize, tc.dest: destSize} {
				info, err := c.Lstat(name)
				if err != nil || info.Size() != size {
					t.Fatalf("lost or replaced %s: %v", name, err)
				}
			}
		})
	}
}

func TestFilesRemoteMoveConflict(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(path.Join(dir, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("folder", path.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	c := browserSFTP(t, dir)
	_, entries, err := listFiles(t.Context(), c, dir)
	if err != nil {
		t.Fatal(err)
	}
	// A dangling link is still an existing destination.
	if err := os.Symlink("missing", path.Join(dir, "new")); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := runFileOp(t.Context(), c, "rename", dir, "new", []fileEntry{e}); !errors.Is(err, os.ErrExist) {
			t.Fatalf("unsafe rename: %v", err)
		}
		if err := checkFileEntry(c, e); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFilesCopyStageReplacement(t *testing.T) {
	for _, replace := range []string{"directory", "item"} {
		t.Run(replace, func(t *testing.T) {
			dest := t.TempDir()
			temp, err := os.MkdirTemp(dest, ".hoptern-copy-")
			if err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(temp)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			dir, err := root.Open(".")
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			identity, err := dir.Stat()
			if err != nil {
				t.Fatal(err)
			}
			stage := copyStage{root: root, identity: identity}
			src := path.Join(t.TempDir(), "item")
			if err := os.WriteFile(src, []byte("source"), 0600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Lstat(src)
			if err != nil {
				t.Fatal(err)
			}
			if err := stage.copyLocalTree(t.Context(), fileEntry{info, src}, "item"); err != nil {
				t.Fatal(err)
			}
			item := path.Join(temp, "item")
			if replace == "directory" {
				if err := os.Rename(temp, temp+".moved"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(temp, 0700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Rename(item, item+".moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(item, []byte("unrelated"), 0600); err != nil {
				t.Fatal(err)
			}
			final := path.Join(dest, "item")
			err = stage.publish(t.Context(), dir, "item", final)
			stage.cleanup()
			if !errors.Is(err, unix.ESTALE) {
				t.Fatalf("accepted replacement: %v", err)
			}
			if _, err := os.Lstat(final); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("published replacement")
			}
			if data, err := os.ReadFile(item); err != nil || string(data) != "unrelated" {
				t.Fatal("removed replacement")
			}
		})
	}
}

// Replace the name after the first chunk was compared on two open handles.
type moveRaceContext struct {
	context.Context
	calls int
	swap  func()
}

func (c *moveRaceContext) Err() error {
	c.calls++
	if c.calls == 2 {
		c.swap()
	}
	return c.Context.Err()
}
func TestFilesMoveSwapDuringRead(t *testing.T) {
	dir := t.TempDir()
	client := browserSFTP(t, dir)
	src, dst := path.Join(dir, "src"), path.Join(dir, "dst")
	original := make([]byte, 65536)
	if err := os.WriteFile(src, original, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := client.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	ctx := &moveRaceContext{Context: t.Context(), swap: func() {
		if err := os.Rename(src, src+".old"); err != nil {
			t.Fatal(err)
		}
		original[0] = 1
		if err := os.WriteFile(src, original, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(src, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}}
	if err := moveFile(ctx, client, fileEntry{info, src}, dst); !errors.Is(err, unix.ESTALE) {
		t.Fatalf("expected stale source, got %v", err)
	}
	got, err := os.ReadFile(src)
	if err != nil || len(got) != len(original) || got[0] != 1 {
		t.Fatal("replacement removed")
	}
}

func TestMoveCapabilityMatrix(t *testing.T) {
	for _, links := range []bool{false, true} {
		ext := []string{"posix-rename@openssh.com"}
		if links {
			ext = append(ext, "hardlink@openssh.com")
		}
		if err := sftp.SetSFTPExtensions(ext...); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		c := browserSFTP(t, dir)
		if err := sftp.SetSFTPExtensions("hardlink@openssh.com", "posix-rename@openssh.com", "statvfs@openssh.com"); err != nil {
			t.Fatal(err)
		}
		to := path.Join(dir, "to")
		if err := os.Mkdir(to, 0700); err != nil {
			t.Fatal(err)
		}
		regular := path.Join(dir, "file")
		if err := os.WriteFile(regular, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("file", path.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path.Join(dir, "nested"), 0700); err != nil {
			t.Fatal(err)
		}
		entry := func(name string) fileEntry {
			p := path.Join(dir, name)
			info, err := c.Lstat(p)
			if err != nil {
				t.Fatal(err)
			}
			return fileEntry{info, p}
		}
		for _, name := range []string{"nested", "link", "file"} {
			if err := runFileOp(t.Context(), c, "rename", dir, name+"-renamed", []fileEntry{entry(name)}); err != nil {
				t.Fatal(name, err)
			}
			if _, err := c.Lstat(path.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("old name remains", name, err)
			}
		}
		if err := runFileOp(t.Context(), c, "move", dir, to, []fileEntry{entry("link-renamed"), entry("nested-renamed"), entry("file-renamed")}); err != nil {
			t.Fatal(err)
		}
		if st, err := c.Lstat(path.Join(to, "nested-renamed")); err != nil || !st.IsDir() {
			t.Fatal("missing directory", err)
		}
		if target, err := c.ReadLink(path.Join(to, "link-renamed")); err != nil || target != "file" {
			t.Fatal("link changed", err)
		}
		if b, err := os.ReadFile(path.Join(to, "file-renamed")); err != nil || string(b) != "keep" {
			t.Fatal("content changed", err)
		}
	}
}

func TestFilesCopyWithoutHardlink(t *testing.T) {
	if err := sftp.SetSFTPExtensions(); err != nil {
		t.Fatal(err)
	}
	dir, dest := t.TempDir(), t.TempDir()
	c := browserSFTP(t, dir)
	if err := sftp.SetSFTPExtensions("hardlink@openssh.com", "posix-rename@openssh.com", "statvfs@openssh.com"); err != nil {
		t.Fatal(err)
	}
	src := path.Join(dir, "source")
	if err := os.WriteFile(src, []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := c.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	l := transfer.Lease{Client: c}
	run := func() error { return copyRemoteFiles(t.Context(), l, dir, dest, []fileEntry{{info, src}}) }
	if err := run(); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal("unavailable copy", err)
	}
	var compete bool
	final := path.Join(dest, "source")
	l.CopyData = func(from, stage string, n int64) error {
		if from != src || n != info.Size() {
			t.Fatal("wrong copy request")
		}
		if compete {
			if err := os.WriteFile(final, []byte("other"), 0600); err != nil {
				return err
			}
		}
		return os.WriteFile(stage, []byte("content"), 0600)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(final); err != nil || string(data) != "content" {
		t.Fatal("failed copy", err)
	}
	if err := os.Remove(final); err != nil {
		t.Fatal(err)
	}
	compete = true
	if err := run(); !errors.Is(err, os.ErrExist) {
		t.Fatal("late conflict", err)
	}
	if data, err := os.ReadFile(final); err != nil || string(data) != "other" {
		t.Fatal("replaced existing destination", err)
	}
}
