package main

import (
	"bytes"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestWindowStateStore(t *testing.T) {
	a := &app{dir: t.TempDir()}
	a.data.Settings.RestoreWindow = true
	if got, err := a.LoadWindowStates(); err != nil || got != nil {
		t.Fatalf("new user: %v, %v", got, err)
	}
	states := map[string]mygo.WindowState{"main": {
		X: -1200, Y: 30, Width: 1000, Height: 700, Maximized: true,
		PixelX: -1800, PixelY: 45, PixelWidth: 1500, PixelHeight: 1050,
	}}
	if err := a.SaveWindowStates(states); err != nil {
		t.Fatal(err)
	}
	a.data.Settings.RestoreWindow = false
	if got, err := a.LoadWindowStates(); err != nil || got != nil {
		t.Fatalf("restore disabled: %v, %v", got, err)
	}
	if err := a.SaveWindowStates(nil); err != nil {
		t.Fatal(err)
	}
	a.data.Settings.RestoreWindow = true
	if got, err := a.LoadWindowStates(); err != nil || !maps.Equal(got, states) {
		t.Fatalf("lost normal bounds, DPI or maximized state: %v, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(a.dir, "window-state.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := a.LoadWindowStates(); err == nil || got != nil {
		t.Fatalf("accepted damaged geometry: %v", got)
	}
}

func TestWindowDisplayChange(t *testing.T) {
	primary := mygo.Display{Primary: true, WorkArea: mygo.Rectangle{Y: 32, Width: 1200, Height: 800}}
	left := mygo.Display{WorkArea: mygo.Rectangle{X: -1920, Width: 1920, Height: 1080}}
	r := mygo.Rectangle{X: -1500, Y: 120, Width: 1000, Height: 700}
	if got := reachableBounds(r, []mygo.Display{primary, left}); got != r {
		t.Fatalf("moved a reachable window: %v", got)
	}
	if got := reachableBounds(r, []mygo.Display{primary}); got != (mygo.Rectangle{X: 100, Y: 82, Width: 1000, Height: 700}) {
		t.Fatalf("lost monitor: %v", got)
	}
	r = mygo.Rectangle{X: -5, Y: -200, Width: 2560, Height: 1400}
	if got := reachableBounds(r, []mygo.Display{primary}); got != primary.WorkArea {
		t.Fatalf("inaccessible title bar: %v", got)
	}
	if got := reachableBounds(r, nil); got != r {
		t.Fatalf("no display data: %v", got)
	}
}

func TestTrayActionsAndFallback(t *testing.T) {
	a := &app{language: ui.NewSignal("en"), modal: ui.NewSignal(false)}
	a.data.Settings.Tray, a.data.Settings.HideOnClose = true, true
	if a.hideToTray() {
		t.Fatal("hid window with no tray host")
	}
	a.tabs = []*tab{{failed: ui.NewSignal(false)}}
	a.closeWindow()
	if !a.modal.Peek() || a.closing || len(a.dialogs) != 1 {
		t.Fatal("unavailable tray bypassed normal quit confirmation")
	}
	a.dialogs[0].cancel()
	a.desktop.supported = ui.NewSignal(true)
	if a.hideToTray() {
		t.Fatal("hid window after icon creation failed")
	}
	data, err := trayIcon()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	items := a.trayMenu().Items()
	want := []string{"Show main window", "View transfers", "Port mappings", "Quit"}
	if len(items) != len(want) {
		t.Fatalf("unexpected menu length %d", len(items))
	}
	for i, label := range want {
		if items[i].Label != label || items[i].Click == nil {
			t.Fatalf("tray item %d: %q", i, items[i].Label)
		}
	}
}
