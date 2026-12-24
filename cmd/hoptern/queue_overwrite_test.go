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
				a.queueDetails(tasks[2].ID)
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
			}
			j := a.queue.Snapshot()[0]
			a.queueDetails(j.ID)
			if kind == "recheck" {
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
			click("Close")
			if a.queue.Snapshot()[0].State != transfer.Conflict {
				t.Fatal("close resolved conflict")
			}
			a.queueDetails(j.ID)
			wait(func() bool { return w.HasText("Overwrite file") })
			click("Overwrite file")
			wait(func() bool { return w.HasText("Overwrite only this file.") })
			click("Back")
			wait(func() bool { return w.HasText("Overwrite file") })
			if kind == "batch" {
				click("Apply within this batch (rename affects this item)")
			}
			click("Overwrite file")
			wait(func() bool { return w.HasText("Confirm and overwrite") })
			if kind == "batch" && !w.HasText("Overwrite eligible regular files in this batch on this host and jump route, including files found later.") {
				t.Fatal("missing batch scope")
			}
			original, err := os.ReadFile(j.Destination)
			if err != nil || string(original) != "original" {
				t.Fatal("wrote before confirmation")
			}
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
