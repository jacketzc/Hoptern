package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func TestQuitWithFreshEditorSave(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprintf("mixed=%t", mixed), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			a, w := fixtureWindow(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(a.initFiles())
			a.data.Settings.Tray, a.data.Settings.HideOnClose = true, true // no host in the tester
			a.sidebar.Set(false)
			a.sidebarWidth.Set(293)
			a.fileSplit.Set(43)
			var run *mappingRun
			if mixed {
				peer := loopbackFiles(t, a.dir)
				t.Cleanup(a.ssh.Close)
				peer.forwarding.Store(&mappingPeer{})
				a.data = a.data.With(peer.Profile, false)
				rule := profile.Mapping{ID: "live", Name: "Synthetic", ProfileID: peer.ID, Kind: profile.SOCKS, ListenIP: loopIP, Port: freePort(t)}
				a.storeMapping(rule, true)
				a.startMapping(rule)
				run = a.runs[rule.ID]
				mappingWait(t, w, run.live.Listening.Load)
				a.data.Settings.RateLimit = 2048
				a.applyTransferSettings()
				a.openFiles(peer.Profile)
				tab := a.current.Peek()
				mappingWait(t, w, func() bool { return tab.files.online && tab.files.remote.dir == peer.root })
				src := filepath.Join(home, "upload")
				must(os.WriteFile(src, make([]byte, 256<<10), 0600))
				a.enqueueFiles(tab, true, []string{src}, peer.root)
				mappingWait(t, w, func() bool { return a.queue.Snapshot()[0].Offset > 0 })
				a.closeTab(tab)
				w.Frame()
			}
			key := editIdentity{HostKey: "synthetic", Remote: "/edit.txt", Route: "fixture"}
			dir := filepath.Join(a.edits.root, editHash(key))
			must(privateEditDir(dir))
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte("old")))
			r := editRecord{editIdentity: key, Original: digest, Uploaded: digest}
			must(r.save(dir))
			c := &editCopy{dir: dir, record: r, latest: digest}
			a.edits.copies[key] = c
			must(os.WriteFile(r.filename(dir), []byte("new"), 0600))
			if a.pendingEdits() != 0 || len(a.tabs) != 0 {
				t.Fatal("fixture must precede the watcher")
			}
			ask := func() {
				t.Helper()
				a.closeWindow()
				mappingWait(t, w, func() bool { return strings.Contains(strings.Join(w.Texts(), " "), "Pending edit copies 1") })
				n := 0
				if mixed {
					n = 1
				}
				text := strings.Join(w.Texts(), " ")
				if !strings.Contains(text, fmt.Sprintf("Unfinished transfers %d", n)) || !strings.Contains(text, fmt.Sprintf("Running mappings %d", n)) || !strings.Contains(text, "Active terminals 0") || len(a.dialogs) != 1 {
					t.Fatal(text)
				}
			}
			ask()
			must(w.Click("Cancel"))
			w.Frame()
			if a.closing || a.modal.Peek() || mixed && (!run.live.Listening.Load() || a.pendingTasks("") != 1) {
				t.Fatal("cancel stopped background work")
			}
			ask()
			must(w.Click("Quit"))
			w.Frame()
			if !a.closing {
				t.Fatal("confirmation ignored")
			}
			select {
			case <-a.shutdownDone:
			case <-time.After(9 * time.Second):
				t.Fatal("shutdown not bounded")
			}
			must(a.shutdownErr)
			if mixed && run.live.Listening.Load() {
				t.Fatal("listener survived shutdown")
			}
			// The first tester retains its profile lock. Load a copy of the persisted
			// settings and reopen the actual transfer and edit stores after draining.
			config := t.TempDir()
			raw, err := os.ReadFile(filepath.Join(a.dir, "profiles.json"))
			must(err)
			must(os.WriteFile(filepath.Join(config, "profiles.json"), raw, 0600))
			data, lock, err := profile.Load(config)
			must(err)
			defer lock.Close()
			if !data.Layout.SidebarHidden || data.Layout.FileSplit != 43 || data.Layout.SidebarWidth != 293 {
				t.Fatal(data.Layout)
			}
			next := &app{dir: config, dataDir: a.dir, data: data}
			must(next.initFiles())
			defer func() { next.closeFiles(); next.jobs.Wait() }()
			copy := next.edits.copies[key]
			if copy == nil || copy.ctx != nil || copy.autoName != "" || next.pendingEdits() != 1 || len(next.runs) != 0 || len(next.tabs) != 0 {
				t.Fatal("unexpected automatic recovery")
			}
			b, err := os.ReadFile(copy.record.filename(copy.dir))
			must(err)
			if string(b) != "new" {
				t.Fatal("unsent changes lost")
			}
			if mixed {
				jobs := next.queue.Snapshot()
				if len(jobs) != 1 || jobs[0].Offset <= 0 || jobs[0].State != transfer.Paused || next.queue.Limit() != 2048 || len(data.Mappings) != 1 || data.Mappings[0].OnLaunch {
					t.Fatal("restart did not retain paused work")
				}
			}
		})
	}
}

func TestFileBindingsAndDefaults(t *testing.T) {
	a, tab, w := browserWindow(t)
	a.data.Settings.Keys = map[string]string{"hidden": "Ctrl+J"}
	p := tab.files.local
	dir := t.TempDir()
	a.data.Settings.FileLocalDir = dir
	a.loadPlaces(tab, p)
	awaitFiles(t, w, p)
	if p.dir != dir {
		t.Fatal("ignored initial folder")
	}
	p.table.Focus()
	w.Frame()
	w.Key(ui.Ctrl, ui.KeyH)
	w.Frame()
	if p.hidden {
		t.Fatal("old shortcut still active")
	}
	w.Key(ui.Ctrl, ui.KeyJ)
	w.Frame()
	if !p.hidden {
		t.Fatal("rebound shortcut ignored")
	}
	if validateKeys(map[string]string{"hidden": "Ctrl+L"}) == nil {
		t.Fatal("conflicting file keys")
	}
}

func TestCompletionModes(t *testing.T) {
	tasks := []transfer.Task{{ID: "a", Batch: "one", State: transfer.Completed}, {ID: "b", Batch: "one", State: transfer.Paused}, {ID: "c", Batch: "two", State: transfer.Canceled}}
	if len(completions(tasks, "batch")) != 0 || len(completions(tasks, "off")) != 0 || !completions(tasks, "file")["a"] {
		t.Fatal("premature completion")
	}
	tasks[1].State = transfer.Completed
	if len(completions(tasks, "file")) != 2 || len(completions(tasks, "batch")) != 1 {
		t.Fatal("wrong completion grouping")
	}
}

func TestPrivateApplicationLog(t *testing.T) {
	a := &app{dir: t.TempDir()}
	if err := a.logLifecycle(true); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(a.logDir(), "application.log")
	if err := os.WriteFile(name, bytes.Repeat([]byte("old\n"), 540), 0600); err != nil {
		t.Fatal(err)
	}
	a.shutdownErr = fmt.Errorf("sensitive error detail")
	if err := a.logLifecycle(false); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(name)
	if err != nil || bytes.Count(b, []byte("\n")) != 512 || bytes.Contains(b, []byte("sensitive")) {
		t.Fatal("log retention or redaction", err)
	}
	if err := os.WriteFile(name, make([]byte, 1<<20), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.logLifecycle(true); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(name); err != nil || st.Size() > 64<<10 {
		t.Fatal("unbounded log")
	}
}

type loggingFixture struct{ *bytes.Buffer }

func (loggingFixture) Close() error          { return nil }
func (loggingFixture) Resize(int, int) error { return nil }

func TestManualSessionLogging(t *testing.T) {
	src := loggingFixture{bytes.NewBufferString("beforeoutputafter")}
	stream := &loggedStream{terminalStream: src}
	dst := loggingFixture{&bytes.Buffer{}}
	read := func(n int64) {
		t.Helper()
		if _, err := io.CopyN(io.Discard, stream, n); err != nil {
			t.Fatal(err)
		}
	}
	read(6)
	sink := stream.begin()
	read(6)
	stream.stopIf(sink)
	read(5)
	if err := sink.drain(dst); err != nil || !slices.Equal(dst.Bytes(), []byte("output")) {
		t.Fatal("log crossed the consent boundary", err)
	}
}

func TestLegacyManifestRate(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(`{"Version":2,"Settings":{"Zoom":100,"Points":12}}`), 0600); err != nil {
		t.Fatal(err)
	}
	d, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	a := &app{dir: dir, data: d}
	original, err := transfer.New(dir, a.acquireFiles)
	if err != nil {
		t.Fatal(err)
	}
	original.SetLimit(12345)
	if err := original.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.initFiles(); err != nil {
		t.Fatal(err)
	}
	defer func() { a.closeFiles(); a.jobs.Wait() }()
	if a.data.Settings.RateLimit != 12345 || a.queue.Limit() != 12345 {
		t.Fatal("old limit lost")
	}
	a.data.Settings.RateLimit = 0
	a.applyTransferSettings()
	if a.queue.Limit() != 0 {
		t.Fatal("unlimited setting ignored")
	}
}

func TestPreferencePages(t *testing.T) {
	a, w := fixtureWindow(t)
	a.settings()
	w.Frame()
	if runtime.GOOS == "windows" && (!w.Checked("Enable system tray") || !w.Checked("Hide to tray when closing the window")) {
		t.Fatal("Windows tray preferences should start checked")
	}
	if !w.HasText("Tray unavailable") {
		t.Fatal("missing fallback explanation")
	}
	click := func(text string) {
		t.Helper()
		if err := w.Click(text); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	click("Files")
	click("Show hidden files by default")
	click("Open local text files on double-click (default is upload)")
	click("Edit remote files on double-click (default is download)")
	click("Transfers")
	if !w.HasText("Batch only") {
		t.Fatal("missing transfer settings")
	}
	click("Apply")
	if a.modal.Peek() || a.data.Settings.DoubleClickUpload || !a.data.Settings.DoubleClickEdit || !a.newFilePage(&tab{}).remote.hidden {
		t.Fatal("preferences ignored")
	}
}
