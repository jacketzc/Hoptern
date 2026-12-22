package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/jacketzc/Hoptern/internal/storage"
)

// MyGo's StateKey preserves normal bounds when maximized, including physical
// pixels for mixed-DPI monitors. Let it fit saved bounds to today's displays.
// Geometry is local to this machine and separate from portable preferences.
func (a *app) LoadWindowStates() (map[string]mygo.WindowState, error) {
	if !a.data.Settings.RestoreWindow {
		return nil, nil
	}
	b, err := os.ReadFile(filepath.Join(a.dir, "window-state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var states map[string]mygo.WindowState
	if err := json.Unmarshal(b, &states); err != nil {
		return nil, err
	}
	return states, nil
}

func (a *app) SaveWindowStates(states map[string]mygo.WindowState) error {
	if !a.data.Settings.RestoreWindow {
		return nil
	}
	b, err := json.Marshal(states)
	if err != nil {
		return err
	}
	return storage.Write(filepath.Join(a.dir, "window-state.json"), b)
}

// A monitor can disappear while the window is hidden. Leave a reachable
// title bar alone, even if the user intentionally spans two displays.
func reachableBounds(r mygo.Rectangle, displays []mygo.Display) mygo.Rectangle {
	var primary mygo.Rectangle
	for _, display := range displays {
		work := display.WorkArea
		if work.Width <= 0 || work.Height <= 0 {
			continue
		}
		visible := min(r.X+r.Width, work.X+work.Width) - max(r.X, work.X)
		if visible >= min(r.Width, 100) && r.Y >= work.Y && r.Y+min(r.Height, 32) <= work.Y+work.Height {
			return r
		}
		if display.Primary || primary.Width == 0 {
			primary = work
		}
	}
	if primary.Width > 0 && r.Width > 0 && r.Height > 0 {
		r.Width, r.Height = min(r.Width, primary.Width), min(r.Height, primary.Height)
		r.X = primary.X + (primary.Width-r.Width)/2
		r.Y = primary.Y + (primary.Height-r.Height)/2
	}
	return r
}

func (a *app) checkDisplay() {
	if a.closing || !a.w.IsVisible() || a.w.IsMaximized() || a.w.IsMinimized() || a.w.IsFullScreen() {
		return
	}
	r := a.w.Bounds()
	if next := reachableBounds(r, mygo.Screen.Displays()); next != r {
		a.w.SetBounds(next)
	}
}
