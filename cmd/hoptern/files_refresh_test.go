package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/sftptest"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func TestFilesCompletionRefresh(t *testing.T) {
	a, v, w := browserWindow(t)
	f := v.files
	p := f.local
	dir := t.TempDir()
	write := func(base string) string {
		name := filepath.Join(dir, base)
		if err := os.WriteFile(name, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	for i := range 70 {
		write(fmt.Sprintf("item-%02d", i))
	}
	a.readFiles(v, p, dir)
	awaitFiles(t, w, p)
	f.remote.table.Focus()
	w.Frame()

	done := func(name string) transfer.Task {
		return transfer.Task{ID: name, Batch: "files", State: transfer.Completed, Request: transfer.Request{Destination: write(name)}}
	}
	finish := func() {
		a.jobs.Wait()
		w.Frame()
		w.Frame()
	}
	tasks := []transfer.Task{done("z1"), done("z2")}
	f.trackTransfers(tasks)
	before := p.rev
	a.refreshTaskSnapshot(v, tasks)
	a.refreshTaskSnapshot(v, tasks)
	finish()
	if p.rev != before+1 || f.remote.rev != 0 || p.highlights.PeekLen() != 2 || !f.remote.table.FocusWithin() || p.selected.PeekLen() != 0 {
		t.Fatalf("unexpected refresh rev=%d, highlights=%d", p.rev, p.highlights.PeekLen())
	}
	if _, ok := w.Find("z2"); !ok {
		t.Fatal("completion not revealed")
	}
	w.Advance(2 * time.Second)
	if p.highlights.PeekLen() != 0 {
		t.Fatal("highlight stayed on")
	}

	// Changing the selection while the background listing is in flight
	// must win over the completion, even if the new file sorts first.
	tasks = []transfer.Task{done("aaa")}
	f.trackTransfers(tasks)
	a.refreshTaskSnapshot(v, tasks)
	p.selected.Add(filepath.Join(dir, "z2"))
	finish()
	if !p.selected.PeekHas(filepath.Join(dir, "z2")) || !f.remote.table.FocusWithin() {
		t.Fatal("selection or focus changed")
	}
	if _, ok := w.Find("z2"); !ok {
		t.Fatal("scrolled away from changed selection")
	}

	tasks = []transfer.Task{done("bbb")}
	f.trackTransfers(tasks)
	a.refreshTaskSnapshot(v, tasks)
	p.addressBox.Focus()
	p.address.Set("draft")
	finish()
	if !p.addressBox.FocusWithin() || p.address.Peek() != "draft" || f.completed["bbb"] != "" {
		t.Fatal("address edit interrupted")
	}
	p.address.Set(dir)
	p.table.Focus()
	w.Frame()
	a.refreshTaskSnapshot(v, tasks)
	other := t.TempDir()
	a.readFiles(v, p, other)
	awaitFiles(t, w, p)
	finish()
	if p.dir != other || p.address.Peek() != other || len(p.rows.Peek()) != 0 {
		t.Fatal("late completion replaced navigation")
	}
}

func TestFilesPreferredDirectory(t *testing.T) {
	a, v, w := browserWindow(t)
	f := v.files
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	base := sftptest.Path(root)
	f.lease.Client = browserSFTP(t, base)
	f.requestedDir = path.Join(base, "child")
	a.loadPlaces(v, f.remote)
	awaitFiles(t, w, f.remote)
	if f.requestedDir != "" || f.remote.dir != path.Join(base, "child") {
		t.Fatal("did not consume directory hint")
	}
	f.requestedDir = path.Join(base, "absent")
	a.loadPlaces(v, f.remote)
	awaitFiles(t, w, f.remote)
	if f.remote.status.Peek() == "" || f.remote.dir != path.Join(base, "child") {
		t.Fatal("missing directory did not fall back with warning")
	}
}

// Exercise MyGo event routing, not an operating system drag source.
func TestFilesFilteredDrop(t *testing.T) {
	a, v, w := browserWindow(t)
	a.tabs = []*tab{v}
	a.fileRev = ui.NewSignal(0)
	v.p = profile.Profile{ID: "fixture"}
	a.data = a.data.With(v.p, false)
	v.actual = destination(a.data, v.p)
	// The assertions concern admitted paths and types. No host is dialed.
	q, err := transfer.New(t.TempDir(), func(context.Context, remote.Target) (transfer.Lease, error) {
		return transfer.Lease{}, errors.New("stop at admission")
	})
	if err != nil {
		t.Fatal(err)
	}
	a.queue = q
	defer q.Close(context.Background())
	f := v.files
	root := t.TempDir()
	for _, name := range []string{"other", "test-a", "test-b"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	base := sftptest.Path(root)
	f.lease.Client = browserSFTP(t, base)
	p := f.remote
	a.readFiles(v, p, base)
	awaitFiles(t, w, p)
	p.filter.Set("test-")
	p.sort.Set(ui.SortOrder{Column: "name", Descending: true})
	a.projectFiles(v, p)
	awaitFiles(t, w, p)
	if len(p.rows.Peek()) != 2 || p.rows.Peek()[0].Name() != "test-b" {
		t.Fatal("wrong projection")
	}
	src := t.TempDir()
	file, folder := filepath.Join(src, "payload"), filepath.Join(src, "folder")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	area, ok := w.Find("test-b")
	if !ok || !w.DropFiles(ui.Point{X: area.X + 3, Y: area.Y + 3}, file, folder) {
		t.Fatal("drop not accepted")
	}
	a.jobs.Wait()
	w.Frame()
	tasks := q.Snapshot()
	if len(tasks) != 2 || tasks[0].SourceDir || !tasks[1].SourceDir || tasks[0].Destination != path.Join(base, "test-b", "payload") || tasks[1].Destination != path.Join(base, "test-b", "folder") {
		t.Fatalf("wrong folder after filtering and sorting, %d tasks", len(tasks))
	}
}
