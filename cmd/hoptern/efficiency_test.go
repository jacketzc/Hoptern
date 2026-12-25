package main

import (
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/localpty"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestBindings(t *testing.T) {
	if err := validateKeys(nil); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Ctrl+Shift+T", "Ctrl+Shift+C", "Ctrl+C", "Ctrl+D", "Ctrl+Z"} {
		if validateKeys(map[string]string{"local": key}) == nil {
			t.Fatal("accepted reserved or duplicate", key)
		}
	}
	a, w := fixtureWindow(t)
	a.settings()
	w.Frame()
	if err := w.Click("Shortcuts"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if err := w.Click("Restore defaults"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if err := w.Click("Apply"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if a.modal.Peek() {
		t.Fatal("settings refused default bindings")
	}
}

func TestFindAndRestoreFocus(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	a, w := fixtureWindow(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ENV", "")
	t.Setenv("HISTFILE", os.DevNull)
	// Use a stable stream for synthetic history. ConPTY can repaint the
	// entire visible screen on resize. TestWorkspaceLocal exercises the
	// same focus handoff and command against an interactive shell.
	tab, foreground := a.newTab(profile.Profile{ID: "fixture"}, nil)
	conn, peer := net.Pipe()
	defer peer.Close()
	a.attach(foreground, tab, findTestStream{conn})
	w.Frame()
	wait := func(ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond * 4) {
			w.Frame()
			if ok() {
				return
			}
		}
		t.Fatal("find timeout")
	}
	wait(func() bool { return a.current.Peek().term != nil })
	term := tab.term
	background, ctx := a.newTab(profile.Profile{}, nil)
	background.local = &localConfig{path: testShell(), dir: home}
	w.Frame()
	a.current.Set(tab)
	w.Frame()
	term.Feed([]byte("\r\nALPHA\r\n" + strings.Repeat("padding\r\n", 90) + "alpha\r\n"))
	if rows := exactRows(term, "ALPHA"); len(rows) != 1 {
		t.Fatalf("exact case history: %v, viewport %+v", rows, term.Viewport())
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	wait(func() bool { return tab.find.Peek() && w.Focused("Find in terminal") })
	w.Type("alp")
	sh, err := localpty.Start(testShell(), home, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	a.attach(ctx, background, sh)
	w.Frame()
	w.Frame()
	if !tab.find.Peek() || w.Focused("Terminal") {
		t.Fatal("background open stole find focus")
	}
	w.Type("ha")
	wait(func() bool { return term.SearchStatus().Total == 2 })
	before := term.SearchStatus().Selected
	w.Key(0, ui.KeyEnter)
	w.Frame()
	if term.SearchStatus().Selected == before {
		t.Fatal("next")
	}
	w.Key(ui.Shift, ui.KeyEnter)
	w.Frame()
	if term.SearchStatus().Selected != before {
		t.Fatal("previous")
	}
	if err := w.Click("Aa"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	w.Frame()
	if !tab.exactFind || tab.matches.Peek() != "1 / 1" {
		t.Fatal("native search overwrote exact count")
	}
	if err := w.Click("Next match"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if tab.matches.Peek() != "1 / 1" {
		t.Fatal("exact navigation")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	w.Frame()
	if tab.find.Peek() || !w.Focused("Terminal") {
		t.Fatal("focus")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	wait(func() bool { return tab.find.Peek() && w.Focused("Find in terminal") })
	w.Type("second")
	w.Key(0, ui.KeyEscape)
	w.Frame()
	w.Frame()
	if tab.find.Peek() || !w.Focused("Terminal") {
		t.Fatal("escape in text field")
	}
	w.Type("exit 4")
	w.Key(0, ui.KeyEnter)
	const command = "exit 4\r"
	buf := make([]byte, len(command))
	if err := peer.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(peer, buf); err != nil || string(buf) != command {
		t.Fatal("search leaked to terminal or command lost", err)
	}
}

func TestFreshEditorProbe(t *testing.T) {
	a, w := fixtureWindow(t)
	p := mixedPeer(t)
	p.ID = ""
	a.editor(p)
	w.Frame()
	if err := w.Click("Test"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		w.Frame()
		if w.HasText("Trust and connect") {
			if err := w.Click("Trust and connect"); err != nil {
				t.Fatal(err)
			}
		}
		if w.HasText("Continue") {
			w.Type("fixture")
			if err := w.Click("Continue"); err != nil {
				t.Fatal(err)
			}
		}
		if w.HasText("Connection test succeeded") && w.HasText("Connect once") {
			if len(a.tabs) != 0 || len(a.data.Profiles) != 0 || len(a.data.Recent) != 0 || a.testing != nil {
				t.Fatal("probe leaked state")
			}
			return
		}
	}
	t.Fatal("probe did not return to editor")
}

func TestBatchActions(t *testing.T) {
	a, w := fixtureWindow(t)
	for i := range 3 {
		p := profile.Profile{ID: strconv.Itoa(i), Name: "fixture", Host: "fixture.invalid", User: "tester", Port: 22}
		a.data = a.data.With(p, false)
		a.newTab(p, nil)
	}
	a.data = a.data.AddGroup("top").AddGroup("bottom")
	a.profileDrop("1", "top", "")
	a.groupDrop("bottom", 0)
	if a.data.Groups[0].Path != "bottom" || a.data.Profiles[1].Group != "top" {
		t.Fatal("drag")
	}
	w.Frame()
	a.closeMany(a.tabs[0], true)
	w.Frame()
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if len(a.tabs) != 3 {
		t.Fatal("cancelled close")
	}
	a.closeMany(a.tabs[1], false)
	w.Frame()
	if err := w.Click("Close"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if len(a.tabs) != 1 || a.current.Peek().p.ID != "1" {
		t.Fatal("close others")
	}
	a.deleteProfiles(map[string]bool{"0": true, "2": true}, "")
	w.Frame()
	if err := w.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if len(a.data.Profiles) != 1 || a.data.Profiles[0].ID != "1" {
		t.Fatal("batch delete")
	}
}

func TestTerminalPreferencesAndPastePolicy(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	a, w := fixtureWindow(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	t.Setenv("ENV", "")
	t.Setenv("HISTFILE", os.DevNull)
	a.data.Settings.LocalShell = testShell()
	a.data.Settings.TerminalCtrlK = true
	a.data.Settings.Keys = map[string]string{"close": "Ctrl+K", "tree": "Ctrl+Shift+G"}
	a.localTerminal()
	tab := a.current.Peek()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline) && tab.term == nil; time.Sleep(time.Millisecond * 5) {
		w.Frame()
	}
	if tab.term == nil {
		t.Fatal("local terminal missing")
	}
	w.Frame()
	w.Key(ui.Ctrl, ui.KeyK)
	w.Frame()
	w.Frame()
	if a.search.FocusWithin() || a.current.Peek() != tab {
		t.Fatal("terminal Ctrl+K intercepted")
	}
	w.SetClipboard("exit 10\n")
	if !w.Command("paste") {
		t.Fatal("no paste handler")
	}
	w.Frame()
	w.Frame()
	if !a.modal.Peek() {
		t.Fatal("missing paste guard")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	before := tab.term
	a.data.Settings.Terminal = profile.Terminal{LineHeight: 130, Palette: "light"}
	tab.p.Terminal = profile.Terminal{LineHeight: 110, Palette: "dark"}
	a.preferences()
	w.Frame()
	if tab.term != before || a.fontFor(tab).LineHeight != 1.1 || tab.failed.Peek() {
		t.Fatal("preferences affected lifetime or ignored override")
	}
	a.data.Settings.Language = "zh"
	a.data.Settings.Theme = "dark"
	a.preferences()
	w.Frame()
	if !w.HasText("文件") || a.current.Peek() != tab {
		t.Fatal("lost session on language switch")
	}
}

func TestProbeCancelSurvivesNotifications(t *testing.T) {
	a, w := fixtureWindow(t)
	p := stalledProbe(t)
	a.editor(p)
	w.Frame()
	jumpClick(t, w, "Test")
	a.notice.Set(message{text: "fixture notice"})
	w.Frame()
	if a.testing == nil || w.HasText("Testing · Cancel") || !w.HasText("Stop test") {
		t.Fatal("test control must stay in the editor")
	}
	jumpClick(t, w, "Stop test")
	if a.testing != nil || !w.HasText("Test cancelled") || a.notice.Peek().text != "fixture notice" {
		t.Fatal("stopping the test affected the workspace notice")
	}
}
