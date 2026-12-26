package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func TestFeedbackLayoutAndFocus(t *testing.T) {
	a, w := fixtureWindow(t)
	rect := func(label string) ui.Rect {
		t.Helper()
		r, ok := w.Find(label)
		if !ok {
			t.Fatalf("missing %q", label)
		}
		return r
	}
	for _, islands := range []bool{true, false} {
		a.islands.Set(islands)
		w.Frame()
		if err := w.Focus("Find connections"); err != nil {
			t.Fatal(err)
		}
		version := "v" + hoptern.Version()
		before, zoom, canvas := rect(version), rect("UI  100%"), a.canvas.Bounds()
		a.notice.Set(failure("Synthetic failure"))
		w.Frame()
		body, closeButton := rect("Synthetic failure"), rect("Dismiss notification")
		if body.Y+body.H > 720-statusHeight || body.X < 550 || closeButton.X+closeButton.W > 1100 || !w.Focused("Find connections") {
			t.Fatalf("misplaced notification or lost focus: %v %v", body, closeButton)
		}
		if _, ok := w.AccessByRole(ui.RoleButton, "Dismiss notification"); !ok {
			t.Fatal("missing accessible dismiss button")
		}
		w.ClickAt(body.Center())
		w.Frame()
		if !w.HasText("Synthetic failure") || !w.Focused("Find connections") || rect(version) != before || rect("UI  100%") != zoom || a.canvas.Bounds() != canvas {
			t.Fatal("body click dismissed feedback, moved the workspace or took focus")
		}
		jumpClick(t, w, "Dismiss notification")
		if w.HasText("Synthetic failure") || !w.Focused("Find connections") || rect(version) != before || rect("UI  100%") != zoom {
			t.Fatal("dismiss changed focus or status")
		}
	}
	a.language.Set("zh")
	w.Resize(310, 240)
	long := strings.Repeat("文件路径/abc", 28)
	a.notice.Set(message{text: long})
	w.Frame()
	body, button := rect(long), rect("关闭提示")
	if body.X < 0 || body.Y < 0 || body.H < 28 || body.X+body.W > button.X || button.X+button.W > 310 || button.Y < 0 || button.Y+button.H > 240-statusHeight {
		t.Fatalf("long message did not wrap within viewport: %v %v", body, button)
	}
	if _, ok := w.AccessByRole(ui.RoleButton, "关闭提示"); !ok {
		t.Fatal("missing localized dismiss button")
	}
	jumpClick(t, w, "关闭提示")
}

func TestFeedbackLifetime(t *testing.T) {
	a, w := fixtureWindow(t)
	check := func(d time.Duration, want string) {
		t.Helper()
		w.Advance(d)
		if a.notice.Peek().text != want || (want != "" && !w.HasText(want)) {
			t.Fatalf("after %v want %q, got %q", d, want, a.notice.Peek().text)
		}
	}
	a.notice.Set(message{text: "First"})
	check(2*time.Second, "First")
	a.notice.Set(failure("Replacement"))
	check(7*time.Second, "Replacement")
	check(time.Second, "")
	for _, kind := range []messageKind{info, passed} {
		a.notice.Set(message{"Repeated", kind})
		check(2*time.Second, "Repeated")
		a.notice.Set(message{"Repeated", kind})
		check(2*time.Second, "Repeated")
		check(time.Second, "")
	}
	a.notice.Set(message{text: "Pause"})
	check(2*time.Second, "Pause")
	r, ok := w.Find("Pause")
	if !ok {
		t.Fatal("notification missing")
	}
	w.MoveTo(r.Center())
	check(4*time.Second, "Pause")
	if err := w.Focus("Dismiss notification"); err != nil {
		t.Fatal(err)
	}
	w.MoveTo(ui.Point{X: 10, Y: 10})
	check(4*time.Second, "Pause")
	if err := w.Focus("Find connections"); err != nil {
		t.Fatal(err)
	}
	check(500*time.Millisecond, "Pause")
	check(600*time.Millisecond, "")
}

func TestFeedbackPendingTransfers(t *testing.T) {
	dir := t.TempDir()
	d, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	d.Settings.Language = "en"
	a := newApp(dir, "", d)
	q, err := transfer.New(dir, func(ctx context.Context, _ remote.Target) (transfer.Lease, error) {
		<-ctx.Done()
		return transfer.Lease{}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	req := transfer.Request{Target: remote.Target{ID: "offline"}, Source: "/fixture", Destination: filepath.Join(dir, "download")}
	if err := q.Enqueue([]transfer.Request{req}); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.initFiles(); err != nil {
		t.Fatal(err)
	}
	w := ui.NewTester(a.mount, 1100, 720)
	defer func() { a.shutdown(); a.jobs.Wait(); w.Close() }()
	w.Frame()
	a.notice.Set(message{text: "Transient"})
	w.Advance(10 * time.Second)
	if button, ok := w.AccessByRole(ui.RoleButton, "Transfers"); !ok || button.Description != "1 pending in Transfers" {
		t.Fatal("missing pending count on the Transfers action")
	}
	jumpClick(t, w, "Transfers")
	if !a.current.Peek().globalQueue() || a.pendingTasks("") != 1 {
		t.Fatal("pending transfer lost")
	}
	if err := a.queue.Action(a.queue.Snapshot()[0].ID, "cancel", "", false); err != nil {
		t.Fatal(err)
	}
	mappingWait(t, w, func() bool {
		button, ok := w.AccessByRole(ui.RoleButton, "Transfers")
		return ok && button.Description == "Transfers"
	})
}

func TestFeedbackWarningAcknowledgement(t *testing.T) {
	a, w := fixtureWindow(t)
	a.warn("First warning")
	a.warn("Second warning")
	a.warn("Second warning")
	w.Advance(time.Minute)
	if !w.HasText("Second warning") || w.HasText("First warning") {
		t.Fatal("expected the latest warning alone")
	}
	a.notice.Set(message{text: "Temporary"})
	w.Frame()
	jumpClick(t, w, "Dismiss notification")
	if !w.HasText("Second warning") {
		t.Fatal("dismissed a covered warning")
	}
	if err := w.Focus("Dismiss notification"); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyEnter)
	w.Frame()
	if !w.HasText("First warning") || w.HasText("Second warning") {
		t.Fatal("did not acknowledge exactly one warning")
	}
	jumpClick(t, w, "Dismiss notification")
	if _, ok := w.Find("Dismiss notification"); ok {
		t.Fatal("duplicate warning")
	}
}

func TestFeedbackTerminalInput(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	keys := func() string {
		w.Key(0, ui.KeyEscape)
		w.Key(0, ui.KeyEnter)
		return p.delta(t)
	}
	control := keys()
	before := p.view.Bounds()
	a.notice.Set(message{text: "Synthetic feedback"})
	w.Frame()
	if !w.Focused("Terminal") || p.view.Bounds() != before || control == "" || keys() != control || !w.HasText("Synthetic feedback") {
		t.Fatal("notification interrupted terminal input or changed the grid")
	}
	jumpClick(t, w, "Dismiss notification")
	if !w.Focused("Terminal") || p.view.Bounds() != before || p.delta(t) != "" {
		t.Fatal("dismissal affected terminal")
	}
}

func TestFeedbackRecordingStatus(t *testing.T) {
	a, w := fixtureWindow(t)
	page, _ := a.newTab(profile.Profile{ID: "fixture", Host: "127.0.0.1", Port: 22}, nil)
	page.size.Set("80 × 24")
	page.points = 12
	page.output = &loggedStream{}
	page.recording = ui.NewSignal(true)
	bump(a.revision)
	w.Frame()
	const stop = "● Logging · Stop"
	const metrics = "UTF-8    80 × 24    12 pt"
	button, ok := w.Find(stop)
	size, found := w.Find(metrics)
	if !ok || !found {
		t.Fatal("missing recording or terminal status")
	}
	a.notice.Set(failure("Synthetic error"))
	w.Frame()
	if r, ok := w.Find(stop); !ok || r != button {
		t.Fatal("recording control moved")
	}
	if r, ok := w.Find(metrics); !ok || r != size {
		t.Fatal("terminal metrics moved")
	}
	jumpClick(t, w, stop)
	if page.recording.Peek() || !w.HasText("Synthetic error") {
		t.Fatal("recording action and notification interfered")
	}
}

func TestFeedbackTimerCleanup(t *testing.T) {
	a := &app{notice: ui.NewSignal(message{text: "Still pending"})}
	mounted := ui.NewSignal(true)
	w := ui.NewTester(func() {
		a.c = ui.Current()
		ui.Show(mounted, func() { a.feedbackTimer(func() bool { return false }) })
	}, 320, 240)
	defer w.Close()
	w.Frame()
	mounted.Set(false)
	w.Advance(10 * time.Second)
	if a.notice.Peek().text == "" {
		t.Fatal("timer outlived its owner")
	}
}

func TestFeedbackDismissReplacement(t *testing.T) {
	const closeLabel = "Dismiss notification"
	for _, input := range []string{"pointer", "space"} {
		for _, replacement := range []string{"warning", "identical notice", "identical warning"} {
			t.Run(input+"/"+replacement, func(t *testing.T) {
				a, w := fixtureWindow(t)
				const text = "Original"
				if replacement == "identical warning" {
					a.warn(text)
				} else {
					a.notice.Set(message{text: text})
				}
				w.Frame()
				r, ok := w.Find(closeLabel)
				if !ok {
					t.Fatal("missing close button")
				}
				if input == "pointer" {
					w.Press(r.Center(), 0)
				} else {
					if err := w.Focus(closeLabel); err != nil {
						t.Fatal(err)
					}
					w.KeyPress(0, ui.KeySpace)
				}
				want := text
				switch replacement {
				case "warning":
					want = "Check listener"
					a.warn(want)
				case "identical notice":
					a.notice.Set(message{text: text})
				case "identical warning":
					a.warn(text)
				}
				w.Frame()
				if input == "pointer" {
					w.Release(r.Center())
				} else {
					w.KeyRelease(0, ui.KeySpace)
				}
				if !w.HasText(want) {
					t.Fatal("release dismissed the replacement")
				}
				if input == "pointer" {
					jumpClick(t, w, closeLabel)
				} else {
					if !w.Focused(closeLabel) {
						t.Fatal("keyboard focus lost on replacement")
					}
					w.Key(0, ui.KeySpace)
				}
				if w.HasText(want) {
					t.Fatal("fresh activation did not dismiss replacement")
				}
			})
		}
	}
}

func TestFeedbackEnterRepeat(t *testing.T) {
	a, w := fixtureWindow(t)
	a.warn("Check listener")
	a.notice.Set(message{text: "Temporary"})
	w.Frame()
	if err := w.Focus("Dismiss notification"); err != nil {
		t.Fatal(err)
	}
	w.KeyPress(0, ui.KeyEnter)
	w.KeyRepeat(0, ui.KeyEnter)
	w.KeyRelease(0, ui.KeyEnter)
	if !w.HasText("Check listener") || w.HasText("Temporary") {
		t.Fatal("held Enter did not dismiss exactly one message")
	}
	w.Key(0, ui.KeyEnter)
	if w.HasText("Check listener") {
		t.Fatal("new Enter did not acknowledge warning")
	}
}

func TestFeedbackHeldEnterAcrossFocus(t *testing.T) {
	a, w := terminalFixture(t)
	p := attachProbe(t, a, w, false, nil)
	p.term.Feed([]byte("\x1b[>11u")) // Report releases as well as presses.
	w.Key(0, ui.KeyEnter)
	control := p.delta(t)
	if control == "" {
		t.Fatal("missing Enter control")
	}
	a.notice.Set(message{text: "Temporary"})
	w.Frame()
	if err := w.Focus("Dismiss notification"); err != nil {
		t.Fatal(err)
	}
	w.KeyPress(0, ui.KeyEnter)
	if w.HasText("Temporary") {
		t.Fatal("Enter did not dismiss the notice on press")
	}
	if err := w.Focus("Terminal"); err != nil {
		t.Fatal(err)
	}
	w.KeyRepeat(0, ui.KeyEnter)
	a.notice.Set(message{text: "Replacement"})
	w.Frame()
	w.KeyRepeat(0, ui.KeyEnter)
	w.Type("\r")
	w.KeyRelease(0, ui.KeyEnter)
	if p.delta(t) != "" {
		t.Fatal("held dismissal Enter reached the terminal")
	}
	w.Key(0, ui.KeyEnter)
	if p.delta(t) != control || !w.Focused("Terminal") || !w.HasText("Replacement") {
		t.Fatal("independent Enter or replacement notice changed")
	}
}

func TestFeedbackFileWarnings(t *testing.T) {
	a, w := fixtureWindow(t)
	for _, id := range []string{"one", "two", "two"} {
		target := remote.Target{ID: id, Host: id + ".invalid", Port: 22, User: "tester"}
		task := transfer.Task{ID: id}
		task.Target, task.Destination = target, "/same.txt"
		a.comparisonResult(task, false, nil)
		c := &editCopy{target: target, dir: id}
		c.record.Remote = task.Destination
		a.editError(c, context.Canceled)
	}
	w.Advance(time.Minute)
	for _, host := range []string{"two.invalid", "one.invalid"} {
		for _, reason := range []string{"Edit copy kept", "SHA-256 differs"} {
			if !w.HasText(host) || !w.HasText(reason) {
				t.Fatal("missing warning", host, reason)
			}
			jumpClick(t, w, "Dismiss notification")
			w.Frame()
		}
	}
	if len(a.warnings.Peek()) != 0 {
		t.Fatal("duplicate warnings")
	}
}
