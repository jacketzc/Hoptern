//go:build hoptern_enter_probe

package main

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Manual, isolated desktop probe. Run once per session with GDK_BACKEND
// set to x11 or wayland. The tag keeps TestMain out of normal test runs.
//
//	GDK_BACKEND=x11 go test -tags mygo_noinspector,hoptern_enter_probe -count=1 -v -run '^TestTerminalEnterDesktop$' ./cmd/hoptern
//
// Use a second empty window as the focus target. No shell, clipboard,
// profiles or simulated key events. Only the decision to copy is stubbed.
var enterProbeErr error

func TestMain(m *testing.M) {
	// MyGo requires the process's original main thread.
	switch os.Getenv("GDK_BACKEND") {
	case "x11", "wayland":
		enterProbeErr = runEnterProbe()
	default:
		enterProbeErr = errors.New("set GDK_BACKEND to x11 or wayland")
	}
	os.Exit(m.Run())
}

func TestTerminalEnterDesktop(t *testing.T) {
	if enterProbeErr != nil {
		t.Fatal(enterProbeErr)
	}
}

func runEnterProbe() error {
	keys := enterKeys{inMenu: func() bool { return false }}
	var started, blurred, returned, evidence, released, next, done, stopped bool
	var failure error
	var win *mygo.Window
	mygo.App.WhenReady(func() {
		win = mygo.NewWindow(mygo.WindowOptions{
			Title: "Hoptern Enter focus probe", Width: 740, Height: 160,
			Content: ui.View(func() {
				// Observe before the application's capture hook. X11 sends
				// the repeat flag on the press. With local Wayland repeat
				// stopped, the next UI event may be the physical release.
				target := ui.Text("Hold main Enter. Switch away and back while holding it.\nWait for repeat, release, then tap Enter once.").Focusable()
				target.ObserveInput(func(e ui.InputEvent) {
					if enterFor(e.Key, e.Code) != mainEnter || !returned || released {
						return
					}
					if e.Kind == ui.InputKeyDown || e.Kind == ui.InputKeyUp {
						evidence = evidence || keys.resumed&mainEnter != 0
						released = e.Kind == ui.InputKeyUp
					}
				})
				keys.watchWindow(ui.Current())
				target.OnKey(func(e ui.KeyEvent) bool {
					if enterFor(e.Key, e.Code) != mainEnter {
						return false
					}
					switch {
					case !started && !e.Repeat:
						started = true
						keys.held, keys.text = mainEnter, mainEnter
					case released && !e.Repeat && !next:
						next = true
					default:
						failure = errors.New("unexpected Enter reached the focused control")
					}
					return true
				}).OnKeyUp(func(e ui.KeyEvent) bool {
					if enterFor(e.Key, e.Code) != mainEnter {
						return false
					}
					done = next && keys.held == 0 && keys.resumed == 0
					win.Destroy()
					return true
				}).Focus()
			}),
		})
		win.OnBlur(func() { blurred = started && keys.held != 0 })
		win.OnFocus(func() { returned = blurred })
		stop, err := nativeEnterGTK().watch(&keys, win.NativeHandle())
		if err != nil {
			failure = err
			win.Destroy()
			mygo.App.Quit()
			return
		}
		win.OnClosed(func() {
			stop()
			stop() // teardown must be idempotent
			stopped = true
			mygo.App.Quit()
		})
	})
	if err := mygo.App.Run(); err != nil {
		return err
	}
	if failure != nil {
		return failure
	}
	if !returned || !evidence || !done || !stopped {
		return fmt.Errorf("focus return=%t native evidence=%t independent Enter=%t cleanup=%t", returned, evidence, done, stopped)
	}
	return nil
}
