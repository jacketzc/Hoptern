package main

import (
	"context"
	"errors"
	"os"
	"path"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/unix"
)

func browserWindow(t *testing.T) (*app, *tab, *ui.Tester) {
	t.Helper()
	a := &app{dir: t.TempDir()}
	var tabView *tab
	w := ui.NewTester(func() {
		a.c = ui.Current()
		a.language = ui.NewSignal("en")
		a.modal = ui.NewSignal(false)
		a.theme = ui.NewSignal[*ui.Theme](nil)
		a.notice = ui.NewSignal(message{})
		tabView = &tab{failed: ui.NewSignal(false), state: ui.NewSignal("Connected")}
		a.current = ui.NewSignal(tabView)
		f := a.newFilePage(tabView)
		tabView.files = f
		f.ctx, f.cancel = context.WithCancel(t.Context())
		f.online = true
		ui.SplitPercent(f.split, func() { a.filePaneView(tabView, f.local) }, func() { a.filePaneView(tabView, f.remote) }).Style(s.Width(s.Fill), s.Height(s.Fill))
		a.dialogHost()
	}, 1000, 500)
	t.Cleanup(func() { a.stopBrowser(tabView); a.jobs.Wait(); w.Close() })
	w.Frame()
	return a, tabView, w
}

func awaitFiles(t *testing.T, w *ui.Tester, p *filePane) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w.Frame()
		if !p.loading && !p.busy && !p.projecting {
			w.Frame()
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("browser timed out: %s", p.status.Peek())
}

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

func TestFilesPane(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{"alpha": "aa", "beta": "b", ".private": "hidden"} {
		if err := os.WriteFile(path.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	folder := path.Join(dir, "folder")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	a, tabView, w := browserWindow(t)
	f := tabView.files
	p := f.local
	a.readFiles(tabView, p, dir)
	awaitFiles(t, w, p)
	if len(p.rows.Peek()) != 3 || !w.HasText("alpha") || w.HasText(".private") {
		t.Fatalf("rows: %q", w.Texts())
	}
	if err := w.Click("alpha"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !p.selected.PeekHas(path.Join(dir, "alpha")) {
		t.Fatal("lost row selection")
	}
	if err := w.Click("Size"); err != nil {
		t.Fatal(err)
	}
	awaitFiles(t, w, p)
	if p.rows.Peek()[1].Name() != "beta" || p.selectedEntries()[0].Name() != "alpha" {
		t.Fatal("selection changed with sort")
	}
	p.table.Focus()
	w.Key(ui.Ctrl, ui.KeyH)
	awaitFiles(t, w, p)
	if !w.HasText(".private") {
		t.Fatal("hidden toggle")
	}
	w.Key(ui.Ctrl, ui.KeyF)
	w.Frame()
	w.Type("beta")
	awaitFiles(t, w, p)
	if p.selected.PeekLen() != 0 || len(p.rows.Peek()) != 1 {
		t.Fatal("filtered selection survived")
	}
	w.Key(0, ui.KeyEnter)
	w.Frame()
	a.readFiles(tabView, p, folder)
	awaitFiles(t, w, p)
	if p.dir != folder || p.filter.Peek() != "" {
		t.Fatal("enter folder")
	}
	p.table.Focus()
	w.Key(ui.Alt, ui.KeyLeft)
	awaitFiles(t, w, p)
	if p.dir != dir {
		t.Fatal("back")
	}
	w.Key(ui.Alt, ui.KeyRight)
	awaitFiles(t, w, p)
	if p.dir != folder {
		t.Fatal("forward")
	}
	a.readFiles(tabView, p, dir)
	a.readFiles(tabView, p, folder)
	awaitFiles(t, w, p)
	if p.dir != folder {
		t.Fatal("late result")
	}
	w.Resize(400, 300)
	w.Frame()
	if w.HasExactText("Modified") {
		t.Fatal("narrow view retained secondary columns")
	}
}

func TestFilesDrag(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	if err := os.WriteFile(path.Join(src, "a"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path.Join(dst, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	c := browserSFTP(t, dst)
	a, v, w := browserWindow(t)
	f := v.files
	f.lease.Client = c
	a.readFiles(v, f.local, src)
	a.readFiles(v, f.remote, dst)
	awaitFiles(t, w, f.local)
	awaitFiles(t, w, f.remote)
	folder := path.Join(dst, "nested")
	d := fileDragStart(v, f.local, []int{0}).(fileDrag)
	if !d.valid(f, f.remote) || d.valid(f, f.local) || d.paths[0] != path.Join(src, "a") || f.remote.dropDir(folder) != folder || f.remote.dropDir("") != dst {
		t.Fatal("drag endpoints")
	}
	r, ok := w.Find("nested")
	if !ok || !w.DragFiles(ui.Point{X: r.X + 5, Y: r.Y + 5}) || !f.remote.hovering {
		t.Fatal("folder did not accept native hover")
	}
	a.readFiles(v, f.remote, folder)
	awaitFiles(t, w, f.remote)
	if d.valid(f, f.remote) || f.remote.dropDir(folder) != "" {
		t.Fatal("drag survived navigation")
	}
	w.DragFilesOut()
	a.stopBrowser(v)
	if f.online || f.remote.dir != folder || f.remote.ready() || !v.failed.Peek() {
		t.Fatal("disconnected state")
	}
}

func TestFilesPlaces(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a, v, w := browserWindow(t)
	v.actual.ID = "profile"
	p := v.files.local
	a.loadPlaces(v, p)
	awaitFiles(t, w, p)
	if p.dir != home || p.storage == "" {
		t.Fatal("home fallback")
	}
	bookmark := t.TempDir()
	p.favorites = []string{bookmark}
	a.readFiles(v, p, bookmark)
	awaitFiles(t, w, p)
	a.jobs.Wait()
	if stat, err := os.Stat(p.storage); err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal("locations not private")
	}
	got := a.newFilePage(v).local
	a.loadPlaces(v, got)
	awaitFiles(t, w, got)
	if got.dir != bookmark || len(got.favorites) != 1 || got.favorites[0] != bookmark {
		t.Fatal("lost location")
	}
	got.dir = path.Join(home, "missing")
	a.savePlaces(got)
	fallback := a.newFilePage(v).local
	a.loadPlaces(v, fallback)
	awaitFiles(t, w, fallback)
	if fallback.dir != home || fallback.status.Peek() == "" {
		t.Fatal("missing location did not fall back with explanation")
	}
	v.actual.ID = "other"
	other := a.newFilePage(v).local
	a.loadPlaces(v, other)
	awaitFiles(t, w, other)
	if other.dir != home || len(other.favorites) != 0 || other.storage == p.storage {
		t.Fatal("reused another profile's locations")
	}
}

func TestFilesReplacement(t *testing.T) {
	a, v, w := browserWindow(t)
	p := v.files.local
	dir := t.TempDir()
	name := path.Join(dir, "original")
	if err := os.WriteFile(name, nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.readFiles(v, p, dir)
	awaitFiles(t, w, p)
	p.selected.Add(name)
	a.readFiles(v, p, dir)
	awaitFiles(t, w, p)
	if !p.selected.PeekHas(name) {
		t.Fatal("refresh lost selection")
	}
	if err := os.Rename(name, name+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.readFiles(v, p, dir)
	awaitFiles(t, w, p)
	if p.selected.PeekLen() != 0 {
		t.Fatal("transferred selection to replacement")
	}
}

func TestFilesDialogs(t *testing.T) {
	a, v, w := browserWindow(t)
	dir := t.TempDir()
	p := v.files.local
	a.readFiles(v, p, dir)
	awaitFiles(t, w, p)
	p.table.Focus()
	w.Key(0, ui.KeyF7)
	w.Frame()
	if !a.modal.Peek() {
		t.Fatal("mkdir did not open")
	}
	w.Type("child")
	w.Key(0, ui.KeyEnter)
	awaitFiles(t, w, p)
	if err := w.Click("child"); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyF2)
	w.Frame()
	w.Type("renamed")
	w.Key(0, ui.KeyEnter)
	awaitFiles(t, w, p)
	if err := w.Click("renamed"); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyDelete)
	w.Frame()
	if !a.modal.Peek() || !w.HasText("Permanently") {
		t.Fatal("missing confirmation")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if _, err := os.Stat(path.Join(dir, "renamed")); err != nil {
		t.Fatal("cancel deleted a directory")
	}
	if err := w.RightClick("renamed"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if err := w.ChooseMenuItem("Properties    Alt+Enter"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !a.modal.Peek() || !w.HasText("Folder") {
		t.Fatal("missing context actions")
	}
	w.Key(0, ui.KeyEscape)
}

func TestFilesNestedLinkNavigation(t *testing.T) {
	dir := t.TempDir()
	expected := path.Join(dir, "actual")
	if err := os.MkdirAll(path.Join(expected, "inner"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("actual/inner", path.Join(dir, "step")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("step/..", path.Join(dir, "follow")); err != nil {
		t.Fatal(err)
	}
	c := browserSFTP(t, dir)
	a, v, w := browserWindow(t)
	v.files.lease.Client = c
	for _, p := range []*filePane{v.files.local, v.files.remote} {
		a.readFiles(v, p, dir)
		awaitFiles(t, w, p)
		e, ok := p.visible[path.Join(dir, "follow")]
		if !ok {
			t.Fatal("missing link")
		}
		a.activateFile(v, p, e)
		a.jobs.Wait()
		w.Frame()
		w.Frame()
		if err := w.Click("Follow directory link"); err != nil {
			t.Fatal(err)
		}
		awaitFiles(t, w, p)
		if p.dir != expected {
			t.Fatalf("link resolved to wrong directory (remote=%t): %s", p.remote, p.dir)
		}
	}
}
