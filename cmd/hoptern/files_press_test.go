package main

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestFilesInterruptedPress(t *testing.T) {
	for _, reason := range []string{"cancel", "window blur", "window inactive", "other pane"} {
		t.Run(reason, func(t *testing.T) {
			a, v, w := activationWindow(t)
			pt := filePoint(t, w, "local.bin")
			w.PressButton(pt, 0, 1)
			if reason == "cancel" {
				w.CancelPress()
			} else {
				w.ReleaseButton(pt, 0)
				switch reason {
				case "window blur":
					w.SetFocused(false)
					w.SetFocused(true)
				case "window inactive":
					w.SetWindowActive(false)
					w.SetWindowActive(true)
				case "other pane":
					v.files.remote.table.Focus()
					if !v.files.remote.table.FocusWithin() {
						t.Fatal("focus did not move to the remote pane")
					}
				}
			}
			w.ClickCount(pt, 2)
			a.jobs.Wait()
			w.Frame()
			if len(a.queue.Snapshot()) != 0 {
				t.Fatal("interrupted double click queued a transfer")
			}

			// A fresh double click on a selected row still sends just that row.
			w.Key(ui.Ctrl, ui.KeyA)
			if v.files.local.selected.PeekLen() != 2 {
				t.Fatal("expected both local files selected")
			}
			w.ClickCount(pt, 1)
			w.ClickCount(pt, 2)
			a.jobs.Wait()
			w.Frame()
			tasks := a.queue.Snapshot()
			if len(tasks) != 1 || !tasks[0].Upload || tasks[0].Source != filepath.Join(v.files.local.dir, "local.bin") {
				t.Fatal("fresh double click should upload only the clicked file")
			}
		})
	}
}
