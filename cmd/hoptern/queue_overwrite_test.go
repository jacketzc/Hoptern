package main

import (
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
)

func TestQueueUploadOverwrite(t *testing.T) {
	for _, kind := range []string{"single", "batch", "unsupported", "recheck"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "unsupported" {
				if err := sftp.SetSFTPExtensions("hardlink@openssh.com"); err != nil {
					t.Fatal(err)
				}
				defer sftp.SetSFTPExtensions("hardlink@openssh.com", "posix-rename@openssh.com", "statvfs@openssh.com")
			}
			a, w := fixtureWindow(t)
			peer := loopbackFiles(t, a.dir)
			meter := &fileMeter{}
			peer.meter.Store(meter)
			a.data = a.data.With(peer.Profile, false)
			if err := a.initFiles(); err != nil {
				t.Fatal(err)
			}
			if kind != "recheck" {
				a.watchQueue()
			}
			dest := peer.root
			if kind == "single" {
				dest = path.Join(peer.root, "dst")
				if err := os.Mkdir(dest, 0700); err != nil {
					t.Fatal(err)
				}
			}
			var batch []transfer.Request
			for _, name := range []string{"one", "two"} {
				r := transfer.Request{Target: destination(a.data, peer.Profile), Upload: true, Source: filepath.Join(t.TempDir(), name), Destination: path.Join(dest, name)}
				if err := os.WriteFile(r.Source, []byte("upload"), 0600); err != nil {
					t.Fatal(err)
				}
				if kind == "recheck" && name == "one" {
					// Persist a conflict with neither eligibility flag, as
					// in a pre-overwrite manifest. Recheck a regular file.
					if err := os.Mkdir(r.Destination, 0700); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(r.Destination, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
				batch = append(batch, r)
			}
			wait := func(condition func() bool) {
				t.Helper()
				for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
					w.Frame()
					if condition() {
						return
					}
				}
				for _, j := range a.queue.Snapshot() {
					t.Log(j.State, j.Reason)
				}
				t.Fatal("queue interaction timed out")
			}
			click := func(text string) {
				t.Helper()
				if err := w.Click(text); err != nil {
					t.Fatal(err)
				}
				w.Frame()
				w.Frame()
			}
			if kind == "single" {
				home := t.TempDir()
				t.Setenv("HOME", home)
				t.Setenv("USERPROFILE", home)
				a.post(func() { a.openFiles(peer.Profile) })
				w.Frame()
				page := a.current.Peek()
				wait(func() bool {
					return page.files.online && page.files.remote.ready() && len(page.files.remote.rows.Peek()) == 1
				})
				w.Frame()
				area, ok := w.Find("dst")
				if !ok || !w.DropFiles(ui.Point{X: area.X + 3, Y: area.Y + 3}, batch[0].Source, batch[1].Source) {
					t.Fatal("drop failed")
				}
			} else if err := a.queue.Enqueue(batch); err != nil {
				t.Fatal(err)
			}
			wait(func() bool {
				tasks := a.queue.Snapshot()
				return len(tasks) == 2 && tasks[0].State == transfer.Conflict && tasks[1].State == transfer.Conflict
			})
			if kind == "single" {
				// Both dropped files need their own decision. Neither should
				// reappear when closed or stack behind the other.
				for range 2 {
					wait(func() bool { return w.HasText("Overwrite file") })
					if len(a.dialogs) != 1 {
						t.Fatal("stacked conflict prompts")
					}
					click("Close")
				}
				for _, task := range a.queue.Snapshot() {
					if task.PromptUpload || task.State != transfer.Conflict {
						t.Fatal("missing or resolved conflict on close")
					}
				}
				// A second drop is a new batch. Only the original conflict
				// can offer overwrite while it reserves this destination.
				area, ok := w.Find("dst")
				if !ok || !w.DropFiles(ui.Point{X: area.X + 3, Y: area.Y + 3}, batch[0].Source) {
					t.Fatal("second drop failed")
				}
				wait(func() bool {
					tasks := a.queue.Snapshot()
					return len(tasks) == 3 && tasks[2].State == transfer.Conflict
				})
				tasks := a.queue.Snapshot()
				if tasks[2].Batch == tasks[0].Batch || tasks[2].Destination != tasks[0].Destination ||
					!tasks[2].NameConflict || tasks[2].CanOverwrite || !tasks[0].CanOverwrite {
					t.Fatal("second drop bypassed the pending upload reservation")
				}
				wait(func() bool { return w.HasText("Skip") && w.HasText("Rename") })
				if w.HasText("Overwrite file") {
					t.Fatal("duplicate drop offered overwrite")
				}
				click("Skip")
			}
			if kind == "recheck" {
				if err := a.queue.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(batch[0].Destination); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(batch[0].Destination, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
				q, err := transfer.New(a.storageDir(), a.acquireFiles)
				if err != nil {
					t.Fatal(err)
				}
				a.queue = q
				q.RestoreTargets(a.savedRoutes())
				a.watchQueue()
				a.openTransfers()
			}
			j := a.queue.Snapshot()[0]
			if kind == "batch" {
				stale := j
				stale.ExistingSize++
				if a.queue.TakeUploadConflict(stale) {
					t.Fatal("outdated snapshot consumed a newer conflict")
				}
				a.openTransfers()
				wait(func() bool { return w.HasText("Overwrite file") })
			} else {
				a.queueDetails(j.ID)
			}
			if kind == "recheck" {
				if j.PromptUpload {
					t.Fatal("restored conflict prompted on startup")
				}
				wait(func() bool { return w.HasText("Recheck destination") })
				if w.HasText("Overwrite file") || j.CanOverwrite {
					t.Fatal("offered overwrite before refresh")
				}
				click("Recheck destination")
			}
			wait(func() bool { return w.HasText("Overwrite file") })
			meter.Lock()
			reads := meter.payloadRead
			meter.Unlock()
			if reads != 0 {
				t.Fatal("read remote payload before review")
			}
			if kind == "unsupported" {
				if !j.UploadUnavailable || j.CanOverwrite || !w.HasText("Server lacks posix-rename@openssh.com. Rename or skip this file.") {
					t.Fatal("missing extension warning")
				}
				click("Skip")
				if a.queue.Snapshot()[0].State != transfer.Canceled {
					t.Fatal("skip failed")
				}
				a.queueDetails(a.queue.Snapshot()[1].ID)
				wait(func() bool { return w.HasText("Overwrite file") })
				click("Cancel transfer")
				if a.queue.Snapshot()[1].State != transfer.Canceled {
					t.Fatal("cancel failed")
				}
				return
			}
			if kind != "batch" {
				click("Close")
				if a.queue.Snapshot()[0].State != transfer.Conflict {
					t.Fatal("close resolved conflict")
				}
				a.queueDetails(j.ID)
				wait(func() bool { return w.HasText("Overwrite file") })
			}
			click("Overwrite file")
			wait(func() bool { return w.HasText("Overwrite only this file.") })
			click("Back")
			wait(func() bool { return w.HasText("Overwrite file") })
			if kind == "batch" {
				click("Apply within this batch (rename affects this item)")
			}
			click("Overwrite file")
			if kind == "batch" {
				a.promptUploadConflict(a.queue.Snapshot())
			}
			wait(func() bool { return w.HasText("Confirm and overwrite") })
			if kind == "batch" && !w.HasText("Overwrite eligible regular files in this batch on this host and jump route, including files found later.") {
				t.Fatal("missing batch scope")
			}
			original, err := os.ReadFile(j.Destination)
			if err != nil || string(original) != "original" {
				t.Fatal("wrote before confirmation")
			}
			pending := a.queue.Snapshot()
			click("Confirm and overwrite")
			wait(func() bool {
				tasks := a.queue.Snapshot()
				return tasks[0].State == transfer.Completed && (kind != "batch" || tasks[1].State == transfer.Completed)
			})
			if kind != "batch" && a.queue.Snapshot()[1].State != transfer.Conflict {
				t.Fatal("default batch consent")
			}
			for i, r := range batch {
				got, err := os.ReadFile(r.Destination)
				want := "upload"
				if i == 1 && kind != "batch" {
					want = "original"
				}
				if err != nil || string(got) != want {
					t.Fatal("wrong remote contents", i)
				}
			}
			if kind == "batch" {
				a.promptUploadConflict(pending)
				if len(a.dialogs) != 0 {
					t.Fatal("stale snapshot reopened a batch conflict")
				}
				fresh := batch[0]
				fresh.Destination = path.Join(dest, "fresh")
				if err := os.WriteFile(fresh.Source, make([]byte, meterSize), 0600); err != nil {
					t.Fatal(err)
				}
				traffic := &fileMeter{}
				peer.meter.Store(traffic)
				if err := a.queue.Enqueue([]transfer.Request{fresh}); err != nil {
					t.Fatal(err)
				}
				wait(func() bool { return a.queue.Snapshot()[2].State == transfer.Completed })
				traffic.Lock()
				defer traffic.Unlock()
				t.Logf("ordinary upload DATA=%d WRITE=%d marker DATA=%d", traffic.payloadRead, traffic.payloadWrite, traffic.markerRead)
				if traffic.payloadRead != 0 || traffic.payloadWrite != meterSize || traffic.markerRead > 128 {
					t.Fatal("unexpected ordinary upload traffic")
				}
			}
		})
	}
}

func TestRepeatedUploadPrompts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, w := fixtureWindow(t)
	peer := loopbackFiles(t, a.dir)
	meter := &fileMeter{}
	peer.meter.Store(meter)
	a.data = a.data.With(peer.Profile, false)
	if err := a.initFiles(); err != nil {
		t.Fatal(err)
	}
	a.watchQueue()
	a.openFiles(peer.Profile)
	page := a.current.Peek()
	mappingWait(t, w, func() bool { return page.files.online && page.files.remote.ready() })
	src := filepath.Join(home, "repeat.txt")
	upload := func(body string) {
		t.Helper()
		if err := os.WriteFile(src, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		a.enqueueFiles(page, true, []string{src}, peer.root)
	}
	upload("first")
	mappingWait(t, w, func() bool {
		jobs := a.queue.Snapshot()
		return len(jobs) == 1 && jobs[0].State == transfer.Completed
	})
	upload("second")
	mappingWait(t, w, func() bool { return w.HasText("Resolve transfer conflict") && w.HasText("Overwrite file") })
	check := func(want string) {
		t.Helper()
		b, err := os.ReadFile(path.Join(peer.root, "repeat.txt"))
		if err != nil || string(b) != want {
			t.Fatal("wrong remote contents", err)
		}
	}
	check("first")
	jumpClick(t, w, "Close")
	w.Frame()
	task := a.queue.Snapshot()[1]
	if task.State != transfer.Conflict || task.PromptUpload {
		t.Fatal("close must defer the conflict without repeating the prompt")
	}
	// Closing leaves the conflict available through the existing manual path.
	a.queueDetails(task.ID)
	w.Frame()
	// Delay the SFTP review until a non-file tab has focus.
	func() {
		meter.Lock()
		defer meter.Unlock()
		jumpClick(t, w, "Overwrite file")
		a.newTab(peer.Profile, nil)
		w.Frame()
	}()
	mappingWait(t, w, func() bool { return a.uploadReviews == 0 })
	if len(a.dialogs) != 0 || a.modal.Peek() {
		t.Fatal("delayed review interrupted another tab")
	}
	a.current.Set(page)
	mappingWait(t, w, func() bool { return w.HasText("Confirm and overwrite") })
	check("first")
	jumpClick(t, w, "Confirm and overwrite")
	mappingWait(t, w, func() bool { return a.queue.Snapshot()[1].State == transfer.Completed })
	check("second")

	// A dialog already in use must finish before another prompt opens.
	upload("third")
	a.settings()
	w.Frame()
	mappingWait(t, w, func() bool { return a.queue.Snapshot()[2].State == transfer.Conflict })
	a.promptUploadConflict(a.queue.Snapshot())
	if len(a.dialogs) != 1 || !w.HasText("Workspace layout") {
		t.Fatal("conflict interrupted preferences")
	}
	jumpClick(t, w, "Cancel")
	mappingWait(t, w, func() bool { return w.HasText("Resolve transfer conflict") })
	jumpClick(t, w, "Skip")
	check("second")
}
