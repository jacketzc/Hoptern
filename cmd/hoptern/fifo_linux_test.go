package main

import (
	"errors"
	"os"
	"path"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestFilesFIFOAddressAndStop(t *testing.T) {
	dir := t.TempDir()
	fifo := path.Join(dir, "pipe")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	link := path.Join(dir, "link")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{fifo, link} {
		if _, _, err := listFiles(t.Context(), nil, address); !errors.Is(err, unix.ENOTDIR) {
			t.Fatalf("expected directory-only open to reject FIFO: %v", err)
		}
	}

	a, v, w := browserWindow(t)
	p := v.files.local
	a.readFiles(v, p, dir)
	awaitFiles(t, w, p)
	a.readFiles(v, p, link)
	awaitFiles(t, w, p)
	if p.dir != dir || p.status.Peek() == "" {
		t.Fatal("FIFO address should preserve the current directory and show an error")
	}

	a.readFiles(v, p, fifo)
	a.stopBrowser(v)
	stopped := make(chan struct{})
	go func() {
		a.jobs.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("browser jobs still running after tab stop")
	}
	w.Frame()
	if v.files.online || p.dir != dir || p.loading {
		t.Fatal("stopped tab was updated by a late listing")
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
