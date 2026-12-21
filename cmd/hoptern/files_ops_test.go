package main

import (
	"context"
	"errors"
	"os"
	"path"
	"testing"
	"time"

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
			dest := path.Join(t.TempDir(), "copy")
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
			go func() { result <- copyLocalTree(t.Context(), fileEntry{info, source}, dest) }()
			select {
			case err := <-result:
				if !errors.Is(err, tc.want) {
					t.Fatalf("expected FIFO rejection %v, got %v", tc.want, err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("copy blocked opening a FIFO")
			}
			if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("copy created a destination: %v", err)
			}
		})
	}
}
