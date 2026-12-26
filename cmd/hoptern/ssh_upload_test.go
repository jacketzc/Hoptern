package main

import (
	"context"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
)

func awaitUpload(t *testing.T, w *ui.Tester, ready func() bool) {
	t.Helper()
	for end := time.Now().Add(7 * time.Second); time.Now().Before(end); time.Sleep(3 * time.Millisecond) {
		w.Frame()
		if ready() {
			w.Frame()
			return
		}
	}
	t.Fatal("upload transition timed out")
}

func TestSSHUploadDrops(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, w := fixtureWindow(t)
	peer := loopbackFiles(t, a.dir)
	t.Cleanup(a.shutdown)
	a.data = a.data.With(peer.Profile, false)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(a.initFiles())
	a.watchQueue()
	child := path.Join(peer.root, "child")
	manual := path.Join(peer.root, "manual")
	check(os.Mkdir(child, 0700))
	check(os.Mkdir(manual, 0700))
	a.data.Settings.FileRemoteDir = child

	a.open(peer.Profile, nil)
	first := a.current.Peek()
	first.custom = "Inactive shell"
	awaitUpload(t, w, func() bool { return first.term != nil })
	first.term.Feed([]byte("\x1b]7;file://localhost" + child + "\x07"))
	a.open(peer.Profile, nil)
	second := a.current.Peek()
	awaitUpload(t, w, func() bool { return second.term != nil })
	if second.term.Dir() != "" {
		t.Fatal("unexpected directory report")
	}
	src := filepath.Join(home, ".first")
	dir := filepath.Join(home, "folder")
	other := filepath.Join(t.TempDir(), "other")
	payload := strings.Repeat("payload", 22000)
	check(os.WriteFile(src, []byte(payload), 0600))
	check(os.Mkdir(dir, 0700))
	check(os.WriteFile(filepath.Join(dir, "nested"), []byte("nested"), 0600))
	check(os.WriteFile(other, []byte("other"), 0600))
	titleDrop := func(paths ...string) {
		t.Helper()
		w.Frame()
		area, ok := w.Find("Inactive shell")
		if !ok || !w.DropFiles(ui.Point{X: area.X + 4, Y: area.Y + 4}, paths...) {
			t.Fatal("inactive title missed drop")
		}
	}
	terminalDrop := func(paths ...string) {
		t.Helper()
		a.current.Set(second)
		w.Frame()
		w.Frame()
		area := second.view.Bounds()
		if !w.DropFiles(ui.Point{X: area.X + 25, Y: area.Y + 25}, paths...) {
			t.Fatal("terminal missed drop")
		}
	}

	titleDrop(src)
	page := a.current.Peek()
	f := page.files
	if f == nil {
		t.Fatal("no file tab")
	}
	waitPreview := func(dest string) {
		t.Helper()
		awaitUpload(t, w, func() bool {
			u := f.upload.Peek()
			return u != nil && len(u.sources) > 0 && u.target.path == dest && f.remote.ready() && f.local.ready() && !u.checking
		})
		if len(a.queue.Snapshot()) != 0 || !w.HasText("Confirm upload") || f.remote.dir != dest {
			t.Fatal("invalid preview or premature admission")
		}
	}
	waitPreview(child)
	check(w.Click("Cancel"))
	w.Frame()
	if a.current.Peek() != page || f.upload.Peek() != nil || len(a.queue.Snapshot()) != 0 {
		t.Fatal("cancel did not keep an empty page")
	}

	titleDrop(other)
	old := f.upload.Peek()
	terminalDrop(src, dir, other)
	waitPreview(peer.root)
	u := f.upload.Peek()
	if u == old || u.origin != second || !slices.Equal(u.paths, []string{src, dir, other}) ||
		!f.local.selected.PeekHas(src) || !f.local.selected.PeekHas(dir) || f.local.selected.PeekLen() != 2 ||
		len(a.tabs) != 3 || peer.sessions.Load() != 1 || peer.shells.Load() != 2 {
		t.Fatal("lost per-shell binding, source selection or SFTP reuse")
	}
	a.confirmUploadDrop(page, old, old.revision.Peek())
	a.closeTab(first)
	if f.upload.Peek() != u {
		t.Fatal("closing a sibling shell cleared the current upload")
	}
	a.readFiles(page, f.remote, manual)
	waitPreview(manual)
	// A draft address is not an authorized destination.
	f.remote.address.Set(child)
	if a.validUpload(page, u) {
		t.Fatal("accepted an unsubmitted destination")
	}
	f.remote.address.Set(manual)
	a.data.Profiles = slices.Clone(a.data.Profiles)
	original := a.data.Profiles[0]
	a.data.Profiles[0].Port++
	if a.validUpload(page, u) {
		t.Fatal("accepted a changed route")
	}
	a.data.Profiles[0] = original
	check(os.WriteFile(other, []byte("changed source"), 0600))
	check(w.Click("Confirm upload"))
	awaitUpload(t, w, func() bool { return !u.checking && strings.Contains(u.problem, "Sources changed") })
	waitPreview(manual)
	// A short preview must not re-admit changed files before the user
	// sees the reason and the actual destination.
	w.Resize(800, 520)
	a.data.Settings.Zoom = 200
	a.preferences()
	w.Frame()
	w.Frame()
	check(w.Click("Review upload…"))
	w.Frame()
	if !a.modal.Peek() || !w.HasText(u.problem+"\nDestination · "+fileText(manual)) || u.checking || len(a.queue.Snapshot()) != 0 {
		t.Fatal("changed upload could bypass review")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if a.modal.Peek() || f.upload.Peek() != u {
		t.Fatal("review cancellation lost pending preview")
	}
	a.data.Settings.Zoom = 100
	a.preferences()
	w.Resize(1100, 720)
	w.Frame()
	w.Frame()
	modified := time.Now().Add(-time.Hour)
	check(os.Chtimes(manual, modified, modified))
	check(w.Click("Confirm upload"))
	awaitUpload(t, w, func() bool { return !u.checking && strings.Contains(u.problem, "Destination changed") })
	waitPreview(manual)
	// Changing the directory during a check invalidates even the same
	// browser and the same host key. The second click must be explicit.
	a.confirmUploadDrop(page, u, u.revision.Peek())
	a.readFiles(page, f.remote, child)
	waitPreview(child)
	a.queue.SetLimit(64 * 1024)
	check(w.Click("Confirm upload"))
	awaitUpload(t, w, func() bool { return f.upload.Peek() == nil && len(a.queue.Snapshot()) >= 3 })
	a.closeTab(page)
	w.Frame()
	awaitUpload(t, w, func() bool {
		job := a.queue.Snapshot()[0]
		return job.State == transfer.Running && job.Offset > 0 && job.Offset < job.Size
	})
	id := a.queue.Snapshot()[0].ID
	check(a.queue.Action(id, "pause", "", false))
	paused := a.queue.Snapshot()[0]
	if paused.State != transfer.Paused || paused.Offset == 0 {
		t.Fatal("missing upload checkpoint")
	}
	a.queue.SetLimit(0)
	check(a.resumeTask(id, "resume", false))
	awaitUpload(t, w, func() bool {
		tasks := a.queue.Snapshot()
		return len(tasks) == 4 && !slices.ContainsFunc(tasks, func(task transfer.Task) bool { return task.State != transfer.Completed })
	})
	if resumed := a.queue.Snapshot()[0]; resumed.VerifiedOffset != paused.Offset || resumed.FirstWriteOffset != paused.Offset {
		t.Fatal("upload did not resume from its checkpoint")
	}
	for name, want := range map[string]string{".first": payload, "folder/nested": "nested", "other": "changed source"} {
		data, err := os.ReadFile(path.Join(child, name))
		if err != nil || string(data) != want {
			t.Fatal("published upload mismatch")
		}
	}
	// Close the source while confirmation is in flight. The file page stays
	// open and a late result cannot queue the upload or restore the preview.
	terminalDrop(other)
	page = a.current.Peek()
	f = page.files
	awaitUpload(t, w, func() bool {
		u := f.upload.Peek()
		return u != nil && a.validUpload(page, u)
	})
	u = f.upload.Peek()
	a.confirmUploadDrop(page, u, u.revision.Peek())
	if !u.checking {
		t.Fatal("expected a pending confirmation")
	}
	a.closeTab(second)
	w.Frame()
	if f.upload.Peek() != nil || w.HasText("Confirm upload") || a.current.Peek() != page || len(a.queue.Snapshot()) != 4 {
		t.Fatal("orphaned upload preview or queue admission after source closed")
	}
}

type uploadAccess struct {
	sftp.FileLister
	sftp.FileCmder
	modes sync.Map
}

// The in-memory handler ignores chmod. Reflect the requested private
// staging permissions so an approved upload reaches the real rename.
type uploadModeList struct {
	sftp.ListerAt
	mode os.FileMode
}

type uploadModeInfo struct {
	os.FileInfo
	mode os.FileMode
}

func (i uploadModeInfo) Mode() os.FileMode { return i.FileInfo.Mode().Type() | i.mode }

func (l uploadModeList) ListAt(dst []os.FileInfo, offset int64) (int, error) {
	n, err := l.ListerAt.ListAt(dst, offset)
	for i := range n {
		dst[i] = uploadModeInfo{dst[i], l.mode}
	}
	return n, err
}

func (s *uploadAccess) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	switch r.Filepath {
	case "/private":
		return nil, sftp.ErrSSHFxPermissionDenied
	case "/offline":
		return nil, sftp.ErrSSHFxConnectionLost
	}
	list, err := s.FileLister.Filelist(r)
	if mode, ok := s.modes.Load(r.Filepath); ok && err == nil && r.Method == "Stat" {
		list = uploadModeList{list, mode.(os.FileMode)}
	}
	return list, err
}

func (s *uploadAccess) PosixRename(*sftp.Request) error {
	return sftp.ErrSSHFxPermissionDenied
}

func (s *uploadAccess) Filecmd(r *sftp.Request) error {
	if r.Method == "Mkdir" && strings.HasPrefix(r.Filepath, "/readonly/") {
		return sftp.ErrSSHFxPermissionDenied
	}
	if r.Method == "Setstat" && r.AttrFlags().Permissions {
		s.modes.Store(r.Filepath, r.Attributes().FileMode().Perm())
		return nil
	}
	err := s.FileCmder.Filecmd(r)
	if err == nil && r.Method == "Rename" {
		if mode, ok := s.modes.LoadAndDelete(r.Filepath); ok {
			s.modes.Store(r.Target, mode)
		}
	}
	return err
}

func TestSSHUploadPermissions(t *testing.T) {
	a, page, w := browserWindow(t)
	f := page.files
	left, right := net.Pipe()
	h := sftp.InMemHandler()
	access := &uploadAccess{FileLister: h.FileList, FileCmder: h.FileCmd}
	h.FileList, h.FileCmd = access, access
	server := sftp.NewRequestServer(left, h)
	go server.Serve()
	defer server.Close()
	client, err := sftp.NewClientPipe(right, right)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, name := range []string{"/tmp", "/readonly", "/other"} {
		if err := client.Mkdir(name); err != nil {
			t.Fatal(err)
		}
	}
	f.lease = transfer.Lease{Client: client, HostKey: "fixture"}
	lease := f.lease
	q, err := transfer.New(t.TempDir(), func(context.Context, remote.Target) (transfer.Lease, error) { return lease, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close(context.Background())
	a.queue = q
	a.fileRev = ui.NewSignal(0)
	a.treeRev = ui.NewSignal(0)
	page.p = profile.Profile{ID: "fixture", Auth: "key"}
	a.data = a.data.With(page.p, false)
	page.actual = a.destination(page.p)
	origin := &tab{p: page.p, actual: page.actual, term: &terminal.Terminal{}, failed: ui.NewSignal(false)}
	a.tabs = []*tab{origin, page}
	source := filepath.Join(t.TempDir(), "payload")
	if err := os.WriteFile(source, []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	preview := func(dir string) *sshUpload {
		t.Helper()
		u := &sshUpload{origin: origin, route: origin.actual, hint: dir, paths: []string{source}}
		a.previewUpload(u)
		awaitUpload(t, w, func() bool { return len(u.sources) > 0 && f.local.ready() && !f.remote.loading && !f.remote.projecting })
		return u
	}
	u := preview("/private")
	if u.target.path != "" || f.remote.ready() {
		t.Fatal("virtual POSIX paths alone do not identify a Unix server")
	}
	f.lease.Unix = true
	u = preview("/private")
	if u.target.path != "/tmp" || !strings.Contains(u.note, "Permission denied") {
		t.Fatal("missing temporary destination warning", u.note)
	}
	for _, name := range []string{"/offline", "/missing"} {
		u = preview(name)
		if u.target.path != "" || strings.Contains(u.note, "Permission denied") || f.remote.ready() {
			t.Fatal("unrelated failure reused a folder")
		}
	}
	if uploadTempAllowed(client, true, "/C:/private", os.ErrPermission) {
		t.Fatal("guessed a temporary directory on a drive path")
	}
	u = preview("/readonly")
	if u.target.path != "/readonly" || len(q.Snapshot()) != 0 {
		t.Fatal("listing should not probe writes")
	}
	a.confirmUploadDrop(page, u, u.revision.Peek())
	awaitUpload(t, w, func() bool { tasks := q.Snapshot(); return len(tasks) == 1 && tasks[0].State == transfer.Failed })
	task := q.Snapshot()[0]
	if !writeDenied(task) || task.Destination != "/readonly/payload" {
		t.Fatal("permission failure was not actionable", task.Reason)
	}
	original, err := client.Create("/other/payload")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := original.Write([]byte("original")); err != nil {
		t.Fatal(err)
	}
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}
	a.chooseUploadFolder(task)
	awaitFiles(t, w, f.remote)
	u = f.upload.Peek()
	if u == nil || a.validUpload(page, u) {
		t.Fatal("retry must require a different folder")
	}
	a.readFiles(page, f.remote, "/other")
	awaitUpload(t, w, func() bool { return a.validUpload(page, u) })
	if len(q.Snapshot()) != 1 {
		t.Fatal("silently retried")
	}
	a.confirmUploadDrop(page, u, u.revision.Peek())
	awaitUpload(t, w, func() bool {
		tasks := q.Snapshot()
		return len(tasks) == 2 && tasks[1].State == transfer.Conflict
	})
	task = q.Snapshot()[1]
	if task.Destination != "/other/payload" {
		t.Fatal("wrong retry destination")
	}
	review, err := q.ReviewUpload(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case checked := <-review:
		if err := q.Action(task.ID, "overwrite", checked.ReviewID, false); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("overwrite review timed out")
	}
	awaitUpload(t, w, func() bool { return q.Snapshot()[1].State == transfer.Failed })
	task = q.Snapshot()[1]
	if !task.InCommit || task.ReplacementPending || !writeDenied(task) {
		t.Fatal("expected definite overwrite refusal", task.Reason)
	}
	a.queueDetails(task.ID)
	w.Frame()
	if err := w.Click("Choose upload folder…"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	awaitFiles(t, w, f.remote)
	u = f.upload.Peek()
	if u == nil || u.retry == nil || u.retry.ID != task.ID || a.validUpload(page, u) {
		t.Fatal("missing overwrite reselection")
	}
	a.readFiles(page, f.remote, "/tmp")
	awaitUpload(t, w, func() bool { return a.validUpload(page, u) })
	if len(q.Snapshot()) != 2 {
		t.Fatal("overwrite retried before confirmation")
	}
	a.confirmUploadDrop(page, u, u.revision.Peek())
	awaitUpload(t, w, func() bool {
		tasks := q.Snapshot()
		if len(tasks) == 3 && tasks[2].State == transfer.Failed {
			t.Fatal("reselected upload failed", tasks[2].Reason)
		}
		return len(tasks) == 3 && tasks[2].State == transfer.Completed
	})
	for name, want := range map[string]string{"/other/payload": "original", "/tmp/payload": "payload"} {
		file, err := client.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(file)
		file.Close()
		if err != nil || string(got) != want {
			t.Fatal("incorrect contents after reselection")
		}
	}
}

func TestSSHUploadGuard(t *testing.T) {
	a, page, _ := browserWindow(t)
	v := &tab{local: &localConfig{}, failed: ui.NewSignal(false)}
	a.tabs = []*tab{page, v}
	drop := func() { a.dropSSH(v, []string{"unused"}) }
	drop()
	if a.notice.Peek().text != "" {
		t.Fatal("local terminal handled SSH upload")
	}
	v.local = nil
	v.temporary = true
	drop()
	if !strings.Contains(a.notice.Peek().text, "Save") {
		t.Fatal("missing save prompt")
	}
	v.temporary = false
	v.failed.Set(true)
	drop()
	if !strings.Contains(a.notice.Peek().text, "Reconnect") || page.files.upload.Peek() != nil {
		t.Fatal("missing reconnect prompt")
	}
}

func TestSSHUploadDisconnectedPane(t *testing.T) {
	a, w, tabs := paneFixture(t, 2)
	a.joinPane(tabs[0], tabs[1], paneRight)
	tabs[0].failed.Set(true)
	w.Frame()
	area := tabs[0].view.Bounds()
	if !w.DropFiles(ui.Point{X: area.X + 24, Y: area.Y + 24}, "unused") || !strings.Contains(a.notice.Peek().text, "Reconnect") {
		t.Fatal("missing reconnect prompt on a drop into the disconnected pane")
	}
	if len(a.tabs) != 2 {
		t.Fatal("drop opened a file tab")
	}
}
