package main

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"testing/fstest"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

// Supply the file page with the space left by the workspace chrome.
func fileLayoutWindow(t *testing.T) (*app, *tab, *ui.Tester) {
	t.Helper()
	a := &app{dir: t.TempDir()}
	q, err := transfer.New(a.dir, func(ctx context.Context, _ remote.Target) (transfer.Lease, error) {
		<-ctx.Done()
		return transfer.Lease{}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	a.queue = q
	t.Cleanup(func() {
		if err := q.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	v := &tab{queueView: &queueView{}, actual: remote.Target{ID: "test"}}
	w := ui.NewTester(func() {
		a.c = ui.Current()
		a.language = ui.NewSignal("en")
		a.theme = ui.NewSignal[*ui.Theme](nil)
		a.islands = ui.NewSignal(true)
		a.current = ui.NewSignal(v)
		a.fileRev = ui.NewSignal(0)
		a.modal = ui.NewSignal(false)
		v.failed, v.state = ui.NewSignal(false), ui.NewSignal("Connected")
		v.files = a.newFilePage(v)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.FontSize(13)).Children(func() {
			v.view = a.fileView(v)
		})
	}, 1000, 600)
	t.Cleanup(w.Close)
	w.Frame()
	w.Frame()
	return a, v, w
}

func fileDividers(w *ui.Tester) (pair, queue ui.Rect) {
	for _, item := range w.AccessAll() {
		if item.Role == ui.RoleSplitter && !item.Offscreen {
			if item.Bounds.W > item.Bounds.H {
				queue = item.Bounds
			} else {
				pair = item.Bounds
			}
		}
	}
	return
}

const queueToggle = "Collapse or expand transfer queue"

func TestFileLayoutDividers(t *testing.T) {
	a, v, w := fileLayoutWindow(t)
	f := v.files
	pair, queue := fileDividers(w)
	checkShare := func(want float32) {
		t.Helper()
		lr, ud := fileDividers(w)
		// Accessibility reports the 6 DIP hit area even for Classic's thin line.
		gap := float32(1)
		if a.islands.Peek() {
			gap = islandGap
		}
		h := v.view.Bounds().H - lr.Y - gap
		if lr.Empty() || ud.Empty() || lr.Y+lr.H+gap/2 != ud.Center().Y || lr.H < h*want-1 || lr.H > h*want+1 {
			t.Fatalf("want %.2f file share, pair=%v queue=%v page=%v", want, lr, ud, v.view.Bounds())
		}
	}
	checkShare(.7)
	empty, ok := w.Find("No transfers")
	if pair.W != islandGap || queue.H != islandGap || pair.Y != 42+islandGap || !ok || empty.Y < queue.Y+queue.H || empty.Y+empty.H > v.view.Bounds().H {
		t.Fatal("missing gaps or empty queue", pair, queue)
	}
	f.upload.Set(&sshUpload{paths: []string{"one"}, revision: ui.NewSignal(0)})
	w.Frame()
	checkShare(.7)
	if lr, _ := fileDividers(w); lr.Y <= pair.Y {
		t.Fatal("preview did not reserve space", lr)
	}
	jumpClick(t, w, "Cancel")
	checkShare(.7)
	p := pair.Center()
	w.Drag(p, ui.Point{X: p.X - 80, Y: p.Y})
	w.Frame()
	moved, _ := fileDividers(w)
	if moved.X != pair.X-80 {
		t.Fatal("horizontal drag", pair, moved)
	}
	f.togglePane(f.remote)
	w.Frame()
	if lr, _ := fileDividers(w); !lr.Empty() || f.remote.table.Bounds().W < 990 {
		t.Fatal("maximize left a divider", lr, f.remote.table.Bounds())
	}
	f.togglePane(f.remote)
	w.Frame()
	if lr, _ := fileDividers(w); lr != moved {
		t.Fatal("lost horizontal ratio", lr, moved)
	}
	p = queue.Center()
	w.MoveTo(p)
	if w.Cursor() != s.CursorResizeNS {
		t.Fatal("missing vertical resize cursor")
	}
	w.Press(p, 0)
	p.Y -= 80
	w.MoveTo(p)
	w.Frame()
	if _, r := fileDividers(w); r.Y != queue.Y-80 {
		t.Fatal("no live feedback", r)
	}
	w.Release(p)
	w.Key(0, ui.KeyUp)
	w.Frame()
	lr, ud := fileDividers(w)
	if ud.Y >= queue.Y-80 {
		t.Fatal("keyboard did not resize", ud)
	}
	share := lr.H / (600 - lr.Y - ud.H)
	jumpClick(t, w, queueToggle)
	w.Resize(1000, 820)
	w.Frame()
	if _, r := fileDividers(w); !r.Empty() || w.HasExactText("No transfers") {
		t.Fatal("queue did not collapse")
	}
	jumpClick(t, w, queueToggle)
	checkShare(share)
	table := f.local.table
	a.islands.Set(false)
	w.Frame()
	checkShare(share)
	if f.local.table != table || f.remote.table.Bounds().X-table.Bounds().X-table.Bounds().W > 3.01 {
		t.Fatal("Classic retained island gap or replaced list", f.local.table != table, table.Bounds(), f.remote.table.Bounds())
	}
	for _, y := range []float32{0, 820} {
		_, r := fileDividers(w)
		w.Drag(r.Center(), ui.Point{X: r.Center().X, Y: y})
		w.Frame()
		_, r = fileDividers(w)
		if table.Bounds().H < 28 || r.Y+r.H > 820-70 || y == 0 && r.Y > 200 || y == 820 && r.Y < 735 {
			t.Fatal("unusable split at limit", table.Bounds(), r)
		}
	}
}

func TestFileLayoutShortPreview(t *testing.T) {
	a, v, w := fileLayoutWindow(t)
	w.Resize(800, 520)
	w.SetZoom(2)
	f := v.files
	f.upload.Set(&sshUpload{paths: []string{"one", "two", "three"}, revision: ui.NewSignal(0)})
	w.Frame()
	w.Frame()
	check := func() {
		t.Helper()
		for _, p := range []*filePane{f.local, f.remote} {
			if r := p.table.Bounds(); r.H < 28 || r.Y+r.H > v.view.Bounds().H {
				t.Fatal("no full file row", r, v.view.Bounds())
			}
		}
		if toggle, ok := w.AccessNamed(queueToggle); !ok || toggle.Bounds.Empty() || w.HasExactText("No transfers") {
			t.Fatal("short queue should keep only its header")
		}
	}
	check()
	if r, ok := w.AccessNamed("Confirm upload"); !ok || r.Bounds.Empty() {
		t.Fatal("missing preview action")
	}
	w.Resize(800, 312)
	w.Frame()
	w.Frame()
	check()
	jumpClick(t, w, "Cancel")
	w.Frame()
	w.Frame()
	check()
	if r := f.local.addressBox.Bounds(); r.W < 30 || r.H < 20 || r.Y+r.H > f.local.table.Bounds().Y {
		t.Fatal("compact address not usable", r)
	}
	global := &tab{queueView: &queueView{}}
	a.tabs = []*tab{v, global}
	jumpClick(t, w, queueToggle)
	if a.current.Peek() != global {
		t.Fatal("no route to queue details while folded for lack of space")
	}
	a.current.Set(v)
	w.Resize(1200, 1200)
	w.Frame()
	w.Frame()
	if !w.HasExactText("No transfers") || f.upload.Peek() != nil {
		t.Fatal("automatic collapse changed user preference or cancel failed")
	}
	jumpClick(t, w, queueToggle)
	w.Resize(800, 400)
	w.Frame()
	w.Resize(1200, 1200)
	w.Frame()
	if w.HasExactText("No transfers") {
		t.Fatal("manual collapse lost")
	}
}

func TestFileLayoutIndependentScroll(t *testing.T) {
	a, v, w := fileLayoutWindow(t)
	f := v.files
	pair, queue := fileDividers(w)
	for i, p := range []*filePane{f.local, f.remote} {
		rows := make([]fileEntry, 1200)
		for j := range rows {
			name := fmt.Sprintf("pane%d-%04d", i, j)
			info, err := (fstest.MapFS{name: {}}).Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			rows[j] = fileEntry{FileInfo: info, path: name}
		}
		p.rows.Set(rows)
		w.Frame()
		if lr, ud := fileDividers(w); lr != pair || ud != queue {
			t.Fatal("list changed split", lr, ud)
		}
	}
	requests := make([]transfer.Request, 100)
	for i := range requests {
		name := fmt.Sprintf("task-%02d", i)
		requests[i] = transfer.Request{Target: v.actual, Source: "/" + name, Destination: filepath.Join(a.dir, name)}
	}
	if err := a.queue.Enqueue(requests); err != nil {
		t.Fatal(err)
	}
	bump(a.fileRev)
	w.Frame()
	first := []string{"pane0-0000", "pane1-0000", "task-00"}
	last := []string{"pane0-1199", "pane1-1199", "task-99"}
	for i, name := range first {
		r, ok := w.Find(name)
		if !ok {
			t.Fatal("missing first row", name)
		}
		for range 2 {
			w.Scroll(r.Center(), 0, 50000)
		}
		for j, want := range first {
			if j <= i {
				want = last[j]
			}
			if !w.HasExactText(want) {
				t.Fatalf("scroll %d: missing %s", i, want)
			}
		}
		if lr, ud := fileDividers(w); lr != pair || ud != queue || !w.HasText("1200 items") {
			t.Fatal("scroll moved chrome", lr, ud)
		}
	}

	jumpClick(t, w, queueToggle)
	jumpClick(t, w, queueToggle)
	if !w.HasExactText("task-99") {
		t.Fatal("collapse lost the queue scroll offset")
	}

	// Force horizontal overflow, then compare the movement of the same
	// pane's heading and first cell, independent of their different insets.
	f.local.columns.Set(fileColumns{widths: [7]int{700}})
	f.local.table.ScrollTo(0, 0)
	w.Frame()
	before, ok := w.Find("Name ↑")
	cell, visible := w.Find("pane0-0000")
	if !ok || !visible {
		t.Fatal("missing heading or file cell", ok, visible)
	}
	w.Scroll(f.local.table.Bounds().Center(), 65, 0)
	after, _ := w.Find("Name ↑")
	scrolled, _ := w.Find("pane0-0000")
	if before.X-after.X != 65 || cell.X-scrolled.X != 65 || before.Y != after.Y {
		t.Fatal("header and list did not scroll together", before, after, cell, scrolled)
	}
}
