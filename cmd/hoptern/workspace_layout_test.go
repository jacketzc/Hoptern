package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func chooseWorkspaceLayout(t *testing.T, a *app, w *ui.Tester, layout, action string) {
	t.Helper()
	jumpClick(t, w, "Settings")
	if !w.HasText("Workspace layout") {
		t.Fatal("layout missing from General")
	}
	jumpClick(t, w, a.data.Settings.WorkspaceLayout)
	jumpClick(t, w, layout)
	jumpClick(t, w, action)
	w.Frame()
	if a.modal.Peek() {
		t.Fatal("preferences did not close")
	}
}

func TestWorkspaceLayoutLiveTabs(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ENV", "")
	t.Setenv("HISTFILE", os.DevNull)
	a, w := fixtureWindow(t)
	if err := a.initFiles(); err != nil {
		t.Fatal(err)
	}
	a.watchQueue()
	peer := loopbackFiles(t, a.dir)
	t.Cleanup(a.ssh.Close)
	peer.forwarding.Store(&mappingPeer{})
	meter := &fileMeter{}
	peer.meter.Store(meter)
	a.data = a.data.With(peer.Profile, false)
	a.data.Settings.RateLimit = 64 << 10
	a.applyTransferSettings()
	switchLayout := func() {
		t.Helper()
		w.Frame()
		active := a.current.Peek()
		view := active.view
		if view.Bounds().Empty() {
			t.Fatal("view not mounted before switch")
		}
		if a.islands.Peek() {
			a.data.Settings.WorkspaceLayout, a.data.Settings.Theme = "Classic", "dark"
		} else {
			a.data.Settings.WorkspaceLayout, a.data.Settings.Theme = "Islands", "light"
		}
		a.preferences()
		bump(a.revision)
		a.save()
		w.Frame()
		w.Frame()
		if a.current.Peek() != active || active.view != view || active.failed.Peek() {
			t.Fatal("active view replaced or disconnected")
		}
	}
	a.open(peer.Profile, nil)
	sshTab := a.current.Peek()
	mappingWait(t, w, func() bool { return sshTab.term != nil })
	sshTerm, generation := sshTab.term, sshTab.generation
	switchLayout()
	a.startLocal(localConfig{path: testShell(), dir: home}, nil)
	local := a.current.Peek()
	mappingWait(t, w, func() bool { return local.term != nil })
	localTerm, process := local.term, local.output.terminalStream
	command := "i=0; while [ $i -lt 150 ]; do echo layout; i=$((i+1)); done"
	if runtime.GOOS == "windows" {
		command = "for /L %i in (1,1,150) do @echo layout"
	}
	w.Type(command)
	w.Key(0, ui.KeyEnter)
	mappingWait(t, w, func() bool { return localTerm.Viewport().Total > 120 })
	switchLayout()
	if localTerm.Viewport().Total <= 100 {
		t.Fatal("lost local history")
	}
	rule := profile.Mapping{ID: "layout", Name: "Mapping", ProfileID: peer.ID, Kind: profile.SOCKS, ListenIP: loopIP, Port: freePort(t)}
	a.storeMapping(rule, true)
	a.startMapping(rule)
	run := a.runs[rule.ID]
	mappingWait(t, w, run.live.Listening.Load)
	src := filepath.Join(home, "upload")
	// The loopback meter separates the staging marker at this offset.
	const size = meterSize
	if err := os.WriteFile(src, make([]byte, size), 0600); err != nil {
		t.Fatal(err)
	}
	// Publish the tab and its file page in a single UI event, as a menu does.
	a.post(func() { a.openFiles(peer.Profile) })
	w.Frame()
	files := a.current.Peek()
	f := files.files
	mappingWait(t, w, func() bool { return f.online && f.remote.dir == peer.root && f.local.dir == home && f.local.ready() })
	f.local.selected.Add(src)
	f.split.Set(43)
	table := f.local.table
	a.enqueueFiles(files, true, []string{src}, peer.root)
	mappingWait(t, w, func() bool {
		tasks := a.queue.Snapshot()
		return len(tasks) == 1 && tasks[0].Offset > 0 && tasks[0].Offset < size
	})
	task := a.queue.Snapshot()[0]
	sessions := peer.sessions.Load()
	switchLayout()
	if f.local.dir != home || f.remote.dir != peer.root || !f.local.selected.PeekHas(src) || f.split.Peek() != 43 || f.local.table != table {
		t.Fatal("file pane state lost")
	}
	w.Resize(800, 520)
	a.data.Settings.Zoom = 200
	a.preferences()
	w.Frame()
	w.Frame()
	for _, p := range []*filePane{f.local, f.remote} {
		if r := p.table.Bounds(); r.W < 1 || r.H < 28 {
			t.Fatal("no usable file rows at maximum zoom", r)
		}
	}
	jumpClick(t, w, "Transfers")
	switchLayout()
	a.openMappings(peer.ID)
	switchLayout()
	if a.current.Peek().mappingFilter.Peek() != peer.ID || a.runs[rule.ID] != run || !run.live.Listening.Load() {
		t.Fatal("mapping restarted or filter lost")
	}
	a.queue.SetLimit(0)
	mappingWait(t, w, func() bool { return a.queue.Snapshot()[0].State == transfer.Completed })
	tasks := a.queue.Snapshot()
	meter.Lock()
	written := meter.payloadWrite
	meter.Unlock()
	if len(tasks) != 1 || tasks[0].ID != task.ID || written != size || peer.sessions.Load() != sessions {
		t.Fatal("transfer replay or SFTP reconnect", len(tasks), written, peer.sessions.Load(), sessions)
	}
	if len(a.tabs) != 5 || peer.shells.Load() != 1 || sshTab.generation != generation || sshTab.term != sshTerm || sshTab.failed.Peek() || local.term != localTerm || local.output.terminalStream != process || local.failed.Peek() {
		t.Fatal("session changed across layout switch")
	}
	t.Logf("SSH shells=%d, SFTP sessions=%d, local shell retained, mapping retained, uploads=%d, bytes written=%d", peer.shells.Load(), sessions, len(tasks), written)
}

func TestWorkspaceLayoutSplit(t *testing.T) {
	a, w := fixtureWindow(t)
	w.Resize(800, 520)
	for i := range 45 {
		a.data = a.data.With(profile.Profile{ID: fmt.Sprint(i), Name: fmt.Sprintf("Row %02d", i), Group: "open"}, false)
	}
	a.data.Groups = append(a.data.Groups, profile.Group{Path: "closed", Folded: true})
	a.selected.Set("15")
	bump(a.treeRev)
	w.Frame()
	r, ok := w.Find("Row 00")
	if !ok {
		t.Fatal("missing tree")
	}
	w.Scroll(r.Center(), 0, 350)
	w.Frame()
	row, ok := w.Find("Row 15")
	if !ok || row.Y < 100 || row.Y > 480 {
		t.Fatal("tree did not scroll")
	}
	search := a.search
	divider, ok := w.Find("Divider")
	if !ok || divider.W != 6 || a.sidebarWidth.Peek() != 248 {
		t.Fatal("missing Islands split", divider)
	}
	from := divider.Center()
	w.Drag(from, ui.Point{X: from.X + 30, Y: from.Y})
	w.Frame()
	dragged := a.sidebarWidth.Peek()
	if dragged <= 248 {
		t.Fatal("divider did not drag")
	}
	w.Key(0, ui.KeyRight)
	w.Frame()
	if a.sidebarWidth.Peek() != dragged+10 {
		t.Fatal("divider keyboard resize")
	}
	chooseWorkspaceLayout(t, a, w, "Classic", "Cancel")
	if !a.islands.Peek() || a.data.Settings.WorkspaceLayout != "Islands" {
		t.Fatal("cancel applied layout")
	}
	chooseWorkspaceLayout(t, a, w, "Classic", "Apply")
	if a.islands.Peek() || a.data.Settings.WorkspaceLayout != "Classic" {
		t.Fatal("layout was not applied")
	}
	if d, ok := w.Find("Divider"); !ok || d.W != 1 {
		t.Fatal("missing Classic divider")
	}
	jumpClick(t, w, "Connections")
	if _, ok := w.Find("Divider"); ok {
		t.Fatal("hidden sidebar left a splitter")
	}
	// A restored preference snapshot comes through the same preferences hook.
	a.data.Settings.WorkspaceLayout = "Islands"
	a.data.Settings.Theme = "dark"
	a.preferences()
	w.Frame()
	jumpClick(t, w, "Connections")
	if r, ok := w.Find("Row 15"); !ok || r.Y != row.Y || a.search != search || a.selected.Peek() != "15" || !a.data.Groups[1].Folded || a.sidebarWidth.Peek() != dragged+10 {
		t.Fatal("layout changed tree state", row, r)
	}
}

func TestWorkspaceLayoutRestart(t *testing.T) {
	a, w := fixtureWindow(t)
	chooseWorkspaceLayout(t, a, w, "Classic", "Apply")
	a.sidebar.Set(false)
	a.sidebarWidth.Set(280)
	a.shutdown()
	<-a.shutdownDone
	if a.shutdownErr != nil {
		t.Fatal(a.shutdownErr)
	}
	dir := t.TempDir()
	raw, err := os.ReadFile(filepath.Join(a.dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "profiles.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	data, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	next := newApp(dir, "", data)
	win := ui.NewTester(next.mount, 800, 520)
	defer win.Close()
	defer func() { next.shutdown(); next.jobs.Wait() }()
	win.Frame()
	if next.islands.Peek() || next.sidebar.Peek() || next.sidebarWidth.Peek() != 280 {
		t.Fatal("lost layout on restart")
	}
}

func TestWorkspaceLayoutTerminal(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	a, w := fixtureWindow(t)
	tab, ctx := a.newTab(profile.Profile{ID: "stream"}, nil)
	conn, peer := net.Pipe()
	defer peer.Close()
	a.attach(ctx, tab, findTestStream{conn})
	w.Frame()
	w.Frame()
	term, view := tab.term, tab.view
	if term == nil {
		t.Fatal("terminal unavailable")
	}
	term.Feed([]byte("selection-fixture\r\n"))
	w.Frame()
	r := view.Bounds()
	w.Drag(ui.Point{X: r.X + 7, Y: r.Y + 12}, ui.Point{X: r.X + 55, Y: r.Y + 12})
	w.Frame()
	chooseWorkspaceLayout(t, a, w, "Classic", "Apply")
	if !w.Focused("Terminal") || tab.term != term || tab.view != view || tab.failed.Peek() {
		t.Fatal("lost terminal view or focus")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyC)
	w.Frame()
	if text := w.Clipboard(); text == "" || !strings.HasPrefix("selection-fixture", text) {
		t.Fatal("lost terminal selection")
	}
	term.Feed([]byte("needle\r\n" + strings.Repeat("row\r\n", 130) + "needle\r\n"))
	w.Frame()
	w.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	w.Frame()
	w.Type("needle")
	mappingWait(t, w, func() bool { return term.SearchStatus().Total == 2 })
	w.Key(0, ui.KeyEnter)
	w.Frame()
	before := term.SearchStatus()
	chooseWorkspaceLayout(t, a, w, "Islands", "Apply")
	if !w.Focused("Find in terminal") || !tab.find.Peek() || term.SearchStatus() != before || tab.view != view {
		t.Fatal("lost find focus, matches or active view")
	}
	jumpClick(t, w, "Connections")
	w.Frame()
	if view.Bounds().X != toolbarWidth || term.SearchStatus() != before || tab.view != view {
		t.Fatal("collapsed sidebar left space or reset search")
	}
	jumpClick(t, w, "Connections")
	w.Frame()
	if term.SearchStatus() != before {
		t.Fatal("lost active match after expanding sidebar")
	}
	w.Key(0, ui.KeyEnter)
	w.Frame()
	first := term.SearchStatus()
	if first.Selected != 1 {
		t.Fatal("next match failed after reflow")
	}
	jumpClick(t, w, "Connections")
	w.Frame()
	if term.SearchStatus() != first {
		t.Fatal("lost first match on resize")
	}
	jumpClick(t, w, "Connections")
	w.Frame()
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if !w.Focused("Terminal") || len(exactRows(term, "needle")) != 2 {
		t.Fatal("lost focus or history")
	}
	for _, z := range []int{75, 100, 150, 200} {
		w.Resize(800, 520)
		a.data.Settings.Zoom = z
		a.preferences()
		w.Frame()
		w.Frame()
		if r, ok := w.Find("Terminal"); !ok || r.Empty() || r.X+r.W > 800 || r.Y+r.H > 520 || tab.view != view {
			t.Fatal("terminal out of bounds at zoom", z, r)
		}
		if r, ok := w.Find("Settings"); !ok || r.Y+r.H > 520-float32(z)*statusHeight/100 {
			t.Fatal("settings unreachable at zoom", z, r)
		}
	}
}

func TestWorkspaceLayoutWelcome(t *testing.T) {
	for _, layout := range []string{layoutIslands, layoutClassic} {
		t.Run(layout, func(t *testing.T) {
			a, w := fixtureWindow(t)
			a.data.Settings.WorkspaceLayout = layout
			a.preferences()
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := w.Find(label)
				if !ok {
					t.Fatal("missing", label)
				}
				return r
			}
			resize := func(width, height float32) {
				w.Resize(width, height)
				w.Frame()
				w.Frame()
			}

			// The welcome group should share any additional height equally
			// above and below, independent of the font and platform.
			resize(800, 520)
			small := find("Quick connect").Center()
			resize(800, 820)
			large := find("Quick connect").Center()
			if dy := large.Y - small.Y; dy < 149 || dy > 151 {
				t.Errorf("adding 300 DIP moved quick connect by %v", dy)
			}
			w.Scroll(large, 0, 500)
			w.Frame()
			if find("Quick connect").Center() != large {
				t.Fatal("welcome scrolled despite fitting in the workspace")
			}

			a.data.Settings.Zoom = 200
			a.preferences()
			resize(800, 520)
			area := find("Divider")
			at := ui.Point{X: find("Quick connect").Center().X, Y: area.Center().Y}
			w.Scroll(at, 0, -500)
			w.Frame()
			start := find("Quick connect")
			w.Scroll(at, 0, 500)
			w.Frame()
			if find("Quick connect").Y >= start.Y {
				t.Fatal("short workspace did not scroll")
			}
			// The sidebar also has a New connection action.
			var last ui.Rect
			for _, item := range w.AccessAll() {
				if item.Name == "New connection" && item.Role == ui.RoleButton && item.Bounds.X > area.X {
					last = item.Bounds
				}
			}
			if last.Empty() {
				t.Fatal("last welcome action is unreachable")
			}
			a.data.Settings.Zoom = 100
			a.preferences()
			resize(800, 820)
			if find("Quick connect").Center() != large {
				t.Fatal("welcome did not recenter after scrolling")
			}
		})
	}
}
