package main

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/sftptest"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func filePoint(t *testing.T, w *ui.Tester, name string) ui.Point {
	t.Helper()
	r, ok := w.Find(name)
	if !ok {
		t.Fatalf("missing row %q", name)
	}
	return ui.Point{X: r.X + 3, Y: r.Y + 3}
}

func TestFilesParentRow(t *testing.T) {
	for _, remotePane := range []bool{false, true} {
		a, v, w := browserWindow(t)
		root := t.TempDir()
		dir := filepath.Join(root, "empty")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		p := v.files.local
		if remotePane {
			p = v.files.remote
			root, dir = sftptest.Path(root), sftptest.Path(dir)
			v.files.lease.Client = browserSFTP(t, root)
		}
		a.readFiles(v, p, dir)
		awaitFiles(t, w, p)
		at := filePoint(t, w, "..")
		if len(p.rows.Peek()) != 0 || !w.HasText("0 items · 0 selected") || w.HasExactText(".") {
			t.Fatal("parent counted as data")
		}
		w.ClickCount(at, 1)
		awaitFiles(t, w, p)
		w.ClickCount(at, 2)
		awaitFiles(t, w, p)
		if p.dir != root || p.selected.PeekLen() != 0 || len(p.history) != 2 {
			t.Fatal("double click crossed parent")
		}
		p.sort.Set(ui.SortOrder{Column: "name", Descending: true})
		p.filter.Set("emp")
		a.projectFiles(v, p)
		awaitFiles(t, w, p)
		if filePoint(t, w, "..").Y >= filePoint(t, w, "empty").Y {
			t.Fatal("parent sorted with data")
		}
		p.table.Focus()
		w.Key(ui.Ctrl, ui.KeyA)
		if p.selected.PeekLen() != 1 || len(p.selectedEntries()) != 1 || p.selectedEntries()[0].Name() != "empty" {
			t.Fatal("parent selected")
		}
		p.filter.Set("missing")
		a.projectFiles(v, p)
		awaitFiles(t, w, p)
		if !w.HasExactText("..") || len(p.visible) != 0 || p.selected.PeekLen() != 0 {
			t.Fatal("parent filtered or selectable")
		}
		w.Key(ui.Alt, ui.KeyLeft)
		awaitFiles(t, w, p)
		if p.dir != dir {
			t.Fatal("parent broke history")
		}
		w.Key(ui.Alt, ui.KeyRight)
		awaitFiles(t, w, p)
		if p.dir != root {
			t.Fatal("forward failed")
		}
		w.ClickCount(filePoint(t, w, "empty"), 1)
		w.Key(0, ui.KeyEnter)
		awaitFiles(t, w, p)
		if p.dir != dir {
			t.Fatal("Enter did not navigate")
		}
		w.Key(0, ui.KeyBackspace)
		awaitFiles(t, w, p)
		if p.dir != root {
			t.Fatal("parent shortcut failed")
		}
		entry := filePoint(t, w, "empty")
		w.ClickCount(entry, 1)
		w.ClickCount(entry, 2)
		awaitFiles(t, w, p)
		if p.dir != dir {
			t.Fatal("directory double click failed")
		}
	}
}

func TestFilesRootBoundary(t *testing.T) {
	_, v, w := browserWindow(t)
	dir := t.TempDir()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*filePane{v.files.local, v.files.remote} {
		root := "/"
		if !p.remote {
			root = filepath.VolumeName(dir) + string(filepath.Separator)
		}
		// Project synthetic root entries without listing the machine's root.
		p.dir = root
		p.address.Set(root)
		e := fileEntry{info, filePaths(p.remote).Join(root, info.Name())}
		p.applyRows([]fileEntry{e}, map[string]fileEntry{e.path: e})
		w.Frame()
		if w.HasExactText("..") || p.parentDir() != "" {
			t.Fatal("parent at root")
		}
		w.ClickCount(filePoint(t, w, info.Name()), 2)
		if p.loading || p.selected.PeekLen() != 0 {
			t.Fatal("second click landed on newly exposed root item")
		}
		rev := p.rev
		w.Key(0, ui.KeyEnter)
		if p.rev != rev || p.loading {
			t.Fatal("Enter activated a root item without a visible selection")
		}
		p.applyRows(nil, nil)
		w.Frame()
	}
}

func activationWindow(t *testing.T) (*app, *tab, *ui.Tester) {
	t.Helper()
	a, v, w := browserWindow(t)
	d, l, err := profile.Load(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	a.tabs = []*tab{v}
	a.fileRev = ui.NewSignal(0)
	v.p = profile.Profile{ID: "fixture"}
	a.data = d.With(v.p, false)
	v.actual = destination(a.data, v.p)
	q, err := transfer.New(t.TempDir(), func(context.Context, remote.Target) (transfer.Lease, error) {
		return transfer.Lease{}, errors.New("stop at admission")
	})
	if err != nil {
		t.Fatal(err)
	}
	a.queue = q
	t.Cleanup(func() { q.Close(context.Background()) })
	f := v.files
	src, dst := t.TempDir(), t.TempDir()
	for _, name := range []string{filepath.Join(src, "local.bin"), filepath.Join(src, "second.bin"), filepath.Join(dst, "remote.bin")} {
		if err := os.WriteFile(name, []byte{0}, 0600); err != nil {
			t.Fatal(err)
		}
	}
	dst = sftptest.Path(dst)
	f.lease.Client = browserSFTP(t, dst)
	a.readFiles(v, f.local, src)
	a.readFiles(v, f.remote, dst)
	awaitFiles(t, w, f.local)
	awaitFiles(t, w, f.remote)
	return a, v, w
}

func TestFilesActivation(t *testing.T) {
	a, v, w := activationWindow(t)
	f, q := v.files, a.queue
	src, dst := f.local.dir, f.remote.dir
	local, other := filePoint(t, w, "local.bin"), filePoint(t, w, "remote.bin")
	// The parent row must not inherit the pane's background drop action.
	w.DropFiles(ui.Point{X: other.X, Y: other.Y - 28}, filepath.Join(src, "local.bin"))
	a.jobs.Wait()
	w.Frame()
	if len(q.Snapshot()) != 0 {
		t.Fatal("drop on parent queued an upload")
	}
	double := func(pt ui.Point) { w.ClickCount(pt, 1); w.ClickCount(pt, 2) }
	w.ClickCount(local, 1)
	f.remote.rev++
	w.ClickCount(local, 2)
	f.remote.stale = true
	double(local)
	f.remote.stale = false
	f.remote.address.Set("/unsaved")
	double(local)
	f.remote.address.Set(dst)
	w.ClickCount(local, 1)
	f.remote.loading = true
	w.ClickCount(local, 2)
	f.remote.loading = false
	a.current.Set(nil)
	double(local)
	a.current.Set(v)
	f.online = false
	double(local)
	f.online = true
	f.upload.Set(&sshUpload{})
	double(local)
	a.jobs.Wait()
	w.Frame()
	f.upload.Set(nil)
	if len(q.Snapshot()) != 0 {
		t.Fatal("unsafe upload")
	}
	w.ClickCount(local, 1)
	f.local.selected.Add(filepath.Join(src, "second.bin"))
	w.ClickCount(local, 2)
	a.jobs.Wait()
	w.Frame()
	tasks := q.Snapshot()
	if len(tasks) != 1 || !tasks[0].Upload || tasks[0].Destination != path.Join(dst, "local.bin") {
		t.Fatalf("expected one upload, got %d", len(tasks))
	}
	double(other)
	tasks = q.Snapshot()
	if len(tasks) != 2 || tasks[1].Upload || tasks[1].Destination != filepath.Join(src, "remote.bin") {
		t.Fatal("default download")
	}
	a.data.Settings.DoubleClickUpload = false
	double(local)
	if len(q.Snapshot()) != 2 || !strings.Contains(a.notice.Peek().text, "Upload") {
		t.Fatal("local text mode transferred a binary")
	}
	a.data.Settings.DoubleClickUpload = true
	a.data.Settings.DoubleClickEdit = true
	double(other)
	if len(q.Snapshot()) != 2 || !strings.Contains(a.notice.Peek().text, "Download") {
		t.Fatal("non-text edit fell back or gave no guidance")
	}
	w.Key(0, ui.KeyEnter)
	if len(q.Snapshot()) != 3 {
		t.Fatal("Enter should still download")
	}
	w.ClickCount(local, 1)
	w.Key(0, ui.KeyEnter)
	w.RightClickAt(local)
	if err := w.ChooseMenuItem("Open"); err != nil {
		t.Fatal(err)
	}
	if len(q.Snapshot()) != 3 || !strings.Contains(a.notice.Peek().text, "Upload") {
		t.Fatal("Enter/Open used double-click upload or gave no guidance")
	}
	w.Key(ui.Ctrl, ui.KeyEnter)
	if len(q.Snapshot()) != 4 {
		t.Fatal("transfer shortcut lost")
	}
}

func TestFilesClosedLease(t *testing.T) {
	a, v, w := activationWindow(t)
	done := make(chan struct{})
	v.files.lease.Done = done
	close(done) // The UI has not yet received stopBrowser.
	for _, name := range []string{"local.bin", "remote.bin"} {
		before := len(a.queue.Snapshot())
		pt := filePoint(t, w, name)
		w.ClickCount(pt, 1)
		w.ClickCount(pt, 2)
		a.jobs.Wait()
		w.Frame()
		if len(a.queue.Snapshot()) != before {
			t.Errorf("admitted %s on a closed lease", name)
		}
	}
	w.Key(0, ui.KeyEnter)
	w.ClickAt(filePoint(t, w, "local.bin"))
	w.Key(ui.Ctrl, ui.KeyEnter)
	w.DropFiles(filePoint(t, w, "remote.bin"), filepath.Join(v.files.local.dir, "local.bin"))
	a.jobs.Wait()
	w.Frame()
	if len(a.queue.Snapshot()) != 0 {
		t.Fatal("keyboard or native drop admitted a transfer on a closed lease")
	}
}

func TestFilesPendingDropAdmission(t *testing.T) {
	for _, late := range []bool{false, true} {
		a, v, w := activationWindow(t)
		f := v.files
		file := filepath.Join(f.local.dir, "local.bin")
		v.p.Host = "fixture.invalid"
		a.data = a.data.With(v.p, false)
		v.actual = destination(a.data, v.p)
		if !late {
			f.upload.Set(&sshUpload{})
		}
		if !w.DropFiles(filePoint(t, w, "remote.bin"), file) {
			t.Fatal("drop missed remote pane")
		}
		if late {
			f.upload.Set(&sshUpload{})
		}
		a.jobs.Wait()
		w.Frame()
		if !strings.Contains(a.notice.Peek().text, "fixture.invalid") {
			t.Fatal("pending drop did not identify the connection")
		}
		a.sendFiles(v, f.local, []string{file}, f.remote.dir)
		f.upload.Set(nil)
		if len(a.queue.Snapshot()) != 0 {
			t.Fatal("direct upload bypassed the preview")
		}
	}
}

func TestFilesDoubleClickReplacedSource(t *testing.T) {
	a, v, w := activationWindow(t)
	p := v.files.local
	name := filepath.Join(p.dir, "local.bin")
	old := p.visible[name]
	if err := os.Rename(name, name+".old"); err != nil {
		t.Fatal(err)
	}
	// Even matching metadata cannot substitute for the listed identity.
	if err := os.WriteFile(name, []byte{1}, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(name, old.ModTime(), old.ModTime()); err != nil {
		t.Fatal(err)
	}
	pt := filePoint(t, w, "local.bin")
	w.ClickCount(pt, 1)
	w.ClickCount(pt, 2)
	a.jobs.Wait()
	w.Frame()
	if len(a.queue.Snapshot()) != 0 {
		t.Fatal("uploaded a same-name replacement")
	}
	if a.notice.Peek().text == "" {
		t.Fatal("missing refresh guidance")
	}
}

func TestFilesDoubleClickPendingCheck(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*app, *filePage)
	}{
		{"tab", func(a *app, f *filePage) { a.current.Set(nil) }},
		{"source", func(a *app, f *filePage) { f.local.rev++ }},
		{"filter", func(a *app, f *filePage) { f.local.viewRev++ }},
		{"destination", func(a *app, f *filePage) { f.remote.rev++ }},
		{"address", func(a *app, f *filePage) { f.remote.address.Set("/draft") }},
		{"loading", func(a *app, f *filePage) { f.remote.loading = true }},
		{"pending drop", func(a *app, f *filePage) { f.upload.Set(&sshUpload{}) }},
		{"offline", func(a *app, f *filePage) { f.online = false }},
		{"host key", func(a *app, f *filePage) { f.lease.HostKey = "other" }},
		{"new lease", func(a *app, f *filePage) { f.lease.Done = make(chan struct{}) }},
		{"preference", func(a *app, f *filePage) { a.data.Settings.DoubleClickUpload = false }},
		{"listing", func(a *app, f *filePage) { f.local.applyRows(nil, nil) }},
		{"canceled", func(a *app, f *filePage) { f.cancel() }},
		{"closed", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, v, w := activationWindow(t)
			f := v.files
			done := make(chan struct{})
			f.lease.Done = done
			e := f.local.visible[filepath.Join(f.local.dir, "local.bin")]
			a.doubleClickFile(v, f.local, e, f.local.clickTarget(f, e))
			// Let the worker finish, then change UI state before draining Post.
			a.jobs.Wait()
			if tc.change == nil {
				close(done)
			} else {
				tc.change(a, f)
			}
			w.Frame()
			if len(a.queue.Snapshot()) != 0 {
				t.Fatal("stale upload admitted")
			}
		})
	}
}

func TestFilesLateNativeDrop(t *testing.T) {
	for _, change := range []string{"closed", "replaced", "cancelled"} {
		t.Run(change, func(t *testing.T) {
			a, v, w := activationWindow(t)
			f := v.files
			done := make(chan struct{})
			f.lease.Done = done
			if !w.DropFiles(filePoint(t, w, "remote.bin"), filepath.Join(f.local.dir, "local.bin")) {
				t.Fatal("drop missed remote pane")
			}
			// Finish reading metadata, but change the browser before UI admission.
			a.jobs.Wait()
			switch change {
			case "closed":
				close(done)
			case "replaced":
				f.lease.Done = make(chan struct{})
			case "cancelled":
				f.cancel()
			}
			w.Frame()
			if len(a.queue.Snapshot()) != 0 {
				t.Fatal("stale OS drop was admitted")
			}
		})
	}
}

func TestFilesManagedText(t *testing.T) {
	a, v, w := browserWindow(t)
	v.p = profile.Profile{ID: "fixture"}
	a.data = a.data.With(v.p, false)
	v.actual = destination(a.data, v.p)
	if err := a.initEdits(); err != nil {
		t.Fatal(err)
	}
	defer a.stopEdits("")
	// A missing executable reports launch failure without opening any desktop app.
	a.data.Settings.Editor = filepath.Join(t.TempDir(), "missing.exe")
	a.data.Settings.DoubleClickEdit = true
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.TXT"), []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	f := v.files
	f.lease.Client = browserSFTP(t, dir)
	f.lease.HostKey = "fixture"
	a.readFiles(v, f.remote, sftptest.Path(dir))
	awaitFiles(t, w, f.remote)
	pos := filePoint(t, w, "notes.TXT")
	w.ClickCount(pos, 1)
	w.ClickCount(pos, 2)
	awaitUpload(t, w, func() bool {
		return len(a.warnings.Peek()) == 1 && strings.Contains(a.warnings.Peek()[0].text, "Cannot launch text editor")
	})
	key := editKey(v.actual, f.lease, path.Join(f.remote.dir, "notes.TXT"))
	c := a.edits.copies[key]
	if c == nil || c.record.Uploaded == "" {
		t.Fatal("missing managed edit")
	}
	name := c.record.filename(c.dir)
	if err := os.WriteFile(name, []byte("changed\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	a.data.Settings.DoubleClickEdit = false
	a.notice.Set(message{})
	w.RightClickAt(pos)
	if err := w.ChooseMenuItem("Edit"); err != nil {
		t.Fatal(err)
	}
	awaitUpload(t, w, func() bool { return a.notice.Peek().text != "" })
	if !strings.Contains(a.notice.Peek().text, "Use Download") || len(a.edits.copies) != 1 || a.edits.copies[key] != c {
		t.Fatal("explicit edit replaced or launched a modified binary copy")
	}
	done := make(chan struct{})
	f.lease.Done = done
	if !a.matchesEdit(v, c) {
		t.Fatal("live browser should allow resuming this copy")
	}
	close(done)
	if a.matchesEdit(v, c) {
		t.Fatal("edit menu still allowed resuming on a closed lease")
	}
	a.notice.Set(message{})
	a.data.Settings.DoubleClickEdit = true
	w.ClickCount(pos, 1)
	w.ClickCount(pos, 2)
	if !strings.Contains(a.notice.Peek().text, "Disconnected") {
		t.Fatal("closed lease did not block opening an existing copy")
	}
}

func TestFileTextSafety(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, content string
		ok            bool
	}{
		{"readme.MD", "中文\nhello\t✓", true}, {"empty.CsV", "", true}, {"app.conf", "a=1\r\n", true},
		{"bad.txt", strings.Repeat("a", 70000) + "\x00", false}, {"bad.json", "\xff", false},
		{"bad.log", "#!/bin/sh\necho", false}, {"bad.ini", "[InternetShortcut]\nURL=test", false},
		{"bad.yaml", "[Desktop Entry]\nExec=test", false}, {"bad.desktop", "test", false},
		{"bad.lnk", "test", false}, {"run.sh", "test", false}, {"run.exe", "test", false},
	} {
		name := filepath.Join(dir, tc.name)
		if err := os.WriteFile(name, []byte(tc.content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := checkTextFile(t.Context(), name); (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if filepath.Separator == '/' {
		name := filepath.Join(dir, "readme.MD")
		if err := os.Chmod(name, 0700); err != nil {
			t.Fatal(err)
		}
		if checkTextFile(t.Context(), name) == nil {
			t.Fatal("accepted executable")
		}
		link := filepath.Join(dir, "link.txt")
		if err := os.Symlink(filepath.Join(dir, "app.conf"), link); err != nil {
			t.Fatal(err)
		}
		if checkTextFile(t.Context(), link) == nil {
			t.Fatal("accepted symlink")
		}
	}
}

func TestEditRejectsBinaryCopy(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.txt"), []byte("data\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	c := browserSFTP(t, dir)
	name := path.Join(sftptest.Path(dir), "bad.txt")
	st, err := c.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if _, err := downloadEdit(t.Context(), c, dest, editIdentity{HostKey: "pin", Remote: name}, fileEntry{st, name}); err == nil {
		t.Fatal("published binary working file")
	}
	if entries, err := os.ReadDir(dest); err != nil || len(entries) != 0 {
		t.Fatal("rejected copy left files", err)
	}
}

func TestFilesStaleParent(t *testing.T) {
	a, v, w := browserWindow(t)
	root := t.TempDir()
	dir := filepath.Join(root, "child")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f := v.files
	p := f.remote
	f.lease.Client = browserSFTP(t, root)
	f.upload.Set(&sshUpload{paths: []string{"pending"}, revision: ui.NewSignal(0)})
	if err := os.WriteFile(filepath.Join(dir, "child.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, via := range []string{"menu", "row", "key"} {
		a.readFiles(v, p, sftptest.Path(dir))
		awaitFiles(t, w, p)
		a.readFiles(v, p, sftptest.Path(filepath.Join(dir, "missing")))
		awaitFiles(t, w, p)
		if !p.stale || p.ready() {
			t.Fatal("failed listing should remain stale")
		}
		switch via {
		case "menu":
			w.RightClickAt(filePoint(t, w, "child.txt"))
			if err := w.ChooseMenuItem("Go", a.parentLabel()+"    "+a.keyText("parent")); err != nil {
				t.Fatal(err)
			}
		case "row":
			w.ClickAt(filePoint(t, w, ".."))
		case "key":
			p.table.Focus()
			w.Key(0, ui.KeyBackspace)
		}
		awaitFiles(t, w, p)
		if !p.ready() || p.dir != sftptest.Path(root) || f.upload.Peek().target.path != p.dir {
			t.Fatal("could not navigate out of stale preview", via)
		}
	}
}
