package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func TestEditIdentityAndQuietPeriod(t *testing.T) {
	target := remote.Target{ID: "A", Host: "loopback", CredentialRef: "private-reference"}
	l := transfer.Lease{HostKey: "pin"}
	key := editKey(target, l, "/document.exe")
	for _, other := range []remote.Target{{ID: "B", Host: "loopback", CredentialRef: target.CredentialRef}, {ID: "A", Host: "other", CredentialRef: target.CredentialRef}, {ID: "A", Host: "loopback"}} {
		if key == editKey(other, l, key.Remote) {
			t.Fatal("identity crossed routes")
		}
	}
	if key == editKey(target, transfer.Lease{HostKey: "different"}, key.Remote) || key == editKey(target, l, "/other") {
		t.Fatal("identity crossed keys or paths")
	}
	r := editRecord{editIdentity: key}
	if filepath.Ext(r.filename(t.TempDir())) != ".txt" {
		t.Fatal("launcher extension")
	}
	c := &editCopy{record: r}
	c.activate(target)
	defer c.stop()
	now := time.Now()
	if c.observed("one", now) || c.observed("two", now.Add(600*time.Millisecond)) || c.observed("two", now.Add(time.Second)) ||
		!c.observed("two", now.Add(2*time.Second)) {
		t.Fatal("saves not coalesced")
	}
	c.offered = "two"
	if c.observed("two", now.Add(3*time.Second)) {
		t.Fatal("duplicate prompt")
	}
}

func TestEditQueueAndRecovery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, w := fixtureWindow(t)
	peer := loopbackFiles(t, a.dir)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(a.initFiles())
	a.data = a.data.With(peer.Profile, false)
	target := destination(a.data, peer.Profile)
	name := path.Join(peer.root, "file.txt")
	write := func(name, data string) { t.Helper(); must(os.WriteFile(name, []byte(data), 0600)) }
	check := func(name, data string) {
		t.Helper()
		b, err := os.ReadFile(name)
		must(err)
		if string(b) != data {
			t.Fatal("unexpected file content")
		}
	}
	write(name, "initial")
	session, err := a.filePool.Open(t.Context(), target, remote.Prompts{})
	must(err)
	defer session.Release()
	l := transfer.Lease(session)
	key := editKey(target, l, name)
	dir := filepath.Join(a.edits.root, editHash(key))
	info, err := l.Client.Lstat(name)
	must(err)
	entry := fileEntry{info, name}
	r, err := downloadEdit(t.Context(), l.Client, dir, key, entry)
	must(err)
	local := r.filename(dir)
	check(local, "initial")
	if changed, err := checkEditOrigin(t.Context(), l, r); changed || err != nil {
		t.Fatal("fresh download conflicted", err)
	}
	c := &editCopy{dir: dir, record: r, latest: r.Original}
	c.activate(target)
	a.edits.copies[key] = c
	wait := func(ok func() bool) {
		t.Helper()
		for end := time.Now().Add(7 * time.Second); time.Now().Before(end); time.Sleep(8 * time.Millisecond) {
			w.Frame()
			if ok() {
				return
			}
			a.pollEdits(a.queue.Snapshot())
		}
		t.Fatalf("edit timed out, busy=%v, modal=%v, tasks=%d, warned=%v", c.busy, a.modal.Peek(), len(a.queue.Snapshot()), c.warned)
	}
	write(local, "unconfirmed")
	if _, err := downloadEdit(t.Context(), l.Client, dir, key, entry); err == nil {
		t.Fatal("replaced previously opened copy")
	}
	check(local, "unconfirmed")
	wait(func() bool { return w.HasText("Upload edited copy") })
	if len(a.queue.Snapshot()) != 0 {
		t.Fatal("uploaded without consent")
	}
	write(local, "another save")
	must(w.Click("Save as on server"))
	wait(func() bool {
		return w.HasText("Upload edited copy") && c.offered == fmt.Sprintf("%x", sha256.Sum256([]byte("another save")))
	})
	if len(a.queue.Snapshot()) != 0 {
		t.Fatal("stale approval uploaded newer bytes")
	}
	// Same length and time must not hide a competing remote save.
	write(name, "changed")
	must(os.Chtimes(name, info.ModTime(), info.ModTime()))
	must(w.Click("Save as on server"))
	wait(func() bool {
		return w.HasText("Conflict. The original changed or disappeared. Automatic uploads stopped.")
	})
	if len(a.queue.Snapshot()) != 0 {
		t.Fatal("conflict bypassed")
	}
	must(w.Click("Save as on server"))
	wait(func() bool {
		return len(a.queue.Snapshot()) == 1 && a.queue.Snapshot()[0].State == transfer.Completed && c.taskID == "" && !c.busy
	})
	check(name, "changed")
	check(path.Join(peer.root, "file-edited.txt"), "another save")
	wait(func() bool { return a.pendingEdits() == 0 })
	write(local, "not uploaded")
	wait(func() bool { return a.modal.Peek() })
	must(w.Click("Save as on server")) // Destination exists. Keep both copies.
	wait(func() bool {
		return len(a.queue.Snapshot()) == 2 && a.queue.Snapshot()[1].State == transfer.Conflict && c.warned
	})
	// Even if the original disappears, queue conflict actions must
	// never turn a Save As approval into a write to its old name.
	must(os.Rename(name, name+".moved"))
	if err := a.queue.Action(c.taskID, "rename", path.Base(name), false); err == nil {
		t.Fatal("queue accepted original edit name")
	}
	check(local, "not uploaded")
	check(path.Join(peer.root, "file-edited.txt"), "another save")
	restarted := &app{dir: a.dir}
	must(restarted.initEdits())
	restarted.recoverEditTasks(a.queue.Snapshot())
	got := restarted.edits.copies[key]
	if got == nil || got.ctx != nil || got.autoName != "" || got.taskID != c.taskID || restarted.pendingEdits() != 1 {
		t.Fatal("failed to restore dormant edit")
	}
	check(got.record.filename(got.dir), "not uploaded")
}

func TestEditAutomaticSnapshot(t *testing.T) {
	a, w := fixtureWindow(t)
	peer := loopbackFiles(t, a.dir)
	if err := a.initFiles(); err != nil {
		t.Fatal(err)
	}
	a.data = a.data.With(peer.Profile, false)
	target := destination(a.data, peer.Profile)
	name := path.Join(peer.root, "text.md")
	if err := os.WriteFile(name, []byte("remote"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := a.filePool.Open(t.Context(), target, remote.Prompts{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	l := transfer.Lease(s)
	k := editKey(target, l, name)
	dir := filepath.Join(a.edits.root, editHash(k))
	st, err := s.Client.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	r, err := downloadEdit(t.Context(), l.Client, dir, k, fileEntry{st, name})
	if err != nil {
		t.Fatal(err)
	}
	c := &editCopy{dir: dir, record: r, latest: r.Uploaded}
	a.edits.copies[k] = c
	c.activate(target)
	c.autoName = "review.md"
	a.queue.SetLimit(128 * 1024)
	first := bytes.Repeat([]byte("1"), 256*1024)
	second := []byte("last save")
	if err := os.WriteFile(r.filename(dir), first, 0600); err != nil {
		t.Fatal(err)
	}
	modified := false
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(8 * time.Millisecond) {
		w.Frame()
		tasks := a.queue.Snapshot()
		if len(tasks) == 1 && tasks[0].Offset > 0 && tasks[0].Offset < tasks[0].Size && !modified {
			page := &tab{actual: target, files: &filePage{ctx: t.Context(), online: true, lease: l}}
			a.confirmReloadEdit(page, c)
			if a.modal.Peek() || c.taskID != tasks[0].ID || c.record != r {
				t.Fatal("reload admitted during upload")
			}
			if err := os.WriteFile(r.filename(dir), second, 0600); err != nil {
				t.Fatal(err)
			}
			modified = true
		}
		if len(tasks) > 1 && tasks[0].State != transfer.Completed {
			t.Fatal("overlapping saves")
		}
		if len(tasks) == 2 && tasks[1].State == transfer.Completed && c.taskID == "" && !c.busy {
			for i, want := range [][]byte{first, second} {
				got, err := os.ReadFile(tasks[i].Destination)
				if err != nil || !bytes.Equal(got, want) || !strings.HasPrefix(path.Base(tasks[i].Destination), "review-") {
					t.Fatal("wrong upload", i, err)
				}
			}
			a.stopEdits(target.ID)
			if c.autoName != "" || c.ctx != nil {
				t.Fatal("authorization survived disconnect")
			}
			return
		}
		a.pollEdits(tasks)
	}
	t.Fatalf("automatic saves did not settle, changed=%v tasks=%d", modified, len(a.queue.Snapshot()))
}

func TestEditFailureRetainsWorkingCopy(t *testing.T) {
	a, w := fixtureWindow(t)
	if err := a.initFiles(); err != nil {
		t.Fatal(err)
	}
	target := remote.Target{ID: "profile", Host: "loopback"}
	k := editKey(target, transfer.Lease{HostKey: "pin"}, "/remote.txt")
	dir := filepath.Join(a.edits.root, editHash(k))
	if err := privateEditDir(dir); err != nil {
		t.Fatal(err)
	}
	r := editRecord{editIdentity: k, Uploaded: editHash("original"), Original: editHash("original")}
	if err := r.save(dir); err != nil {
		t.Fatal(err)
	}
	local := r.filename(dir)
	if err := os.WriteFile(local, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("changed")))
	snap, err := freezeEdit(t.Context(), dir, r, sum)
	if err != nil {
		t.Fatal(err)
	}
	task := transfer.Task{Request: transfer.Request{Source: snap, Upload: true, Target: target, ExpectedDigest: sum, HostKey: k.HostKey}, ID: "job", State: transfer.Paused}
	if err := a.initEdits(); err != nil {
		t.Fatal(err)
	}
	a.recoverEditTasks([]transfer.Task{task})
	c := a.edits.copies[k]
	if c == nil || c.ctx != nil || c.taskID != "job" {
		t.Fatal("restored copy unexpectedly active or not bound")
	}
	c.activate(target)
	c.autoName = "out.txt"
	task.State = transfer.Failed
	a.pollEdits([]transfer.Task{task})
	if c.autoName != "" || c.taskID == "" || !c.warned {
		t.Fatal("failure did not suspend automatic saves")
	}
	if err := os.WriteFile(local, []byte("newer"), 0600); err != nil {
		t.Fatal(err)
	}
	task.State = transfer.Canceled
	a.pollEdits([]transfer.Task{task})
	for end := time.Now().Add(2 * time.Second); c.busy && time.Now().Before(end); time.Sleep(time.Millisecond) {
		w.Frame()
	}
	if _, err := os.Stat(snap); !os.IsNotExist(err) {
		t.Fatal("canceled snapshot left behind")
	}
	got, err := os.ReadFile(local)
	if c.busy || c.taskID != "" || err != nil || string(got) != "newer" || a.pendingEdits() != 1 {
		t.Fatal("lost changed working copy after failed upload", err)
	}
}

func TestEditReloadRemote(t *testing.T) {
	a, w := fixtureWindow(t)
	peer := loopbackFiles(t, a.dir)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(a.initFiles())
	a.data = a.data.With(peer.Profile, false)
	target := destination(a.data, peer.Profile)
	name := path.Join(peer.root, "reload.txt")
	must(os.WriteFile(name, []byte("before"), 0600))
	session, err := a.filePool.Open(t.Context(), target, remote.Prompts{})
	must(err)
	defer session.Release()
	lease := transfer.Lease(session)
	key := editKey(target, lease, name)
	dir := filepath.Join(a.edits.root, editHash(key))
	info, err := lease.Client.Lstat(name)
	must(err)
	r, err := downloadEdit(t.Context(), lease.Client, dir, key, fileEntry{info, name})
	must(err)
	old := r.filename(dir)
	must(os.WriteFile(name, []byte("latest"), 0600))
	must(os.Chtimes(name, info.ModTime(), info.ModTime()))
	must(a.initEdits())
	c := a.edits.copies[key]
	if c == nil || c.ctx != nil {
		t.Fatal("missing dormant copy")
	}
	if changed, err := checkEditOrigin(t.Context(), lease, c.record); err != nil || !changed {
		t.Fatal("same-metadata change undetected", err)
	}
	page := &tab{actual: target, files: &filePage{ctx: t.Context(), online: true, lease: lease}}
	click := func(active *editCopy, button string) {
		t.Helper()
		w.Frame()
		must(w.Click(button))
		for end := time.Now().Add(4 * time.Second); active.busy && time.Now().Before(end); time.Sleep(time.Millisecond) {
			w.Frame()
		}
		if active.busy {
			t.Fatal("reload did not settle")
		}
	}
	check := func(name, want string) {
		t.Helper()
		got, err := os.ReadFile(name)
		must(err)
		if string(got) != want {
			t.Fatalf("%s contains %q, want %q", filepath.Base(name), got, want)
		}
	}
	page.files.lease.HostKey = "other"
	a.confirmReloadEdit(page, c)
	if c.busy || a.modal.Peek() {
		t.Fatal("reload crossed host keys")
	}
	page.files.lease = lease
	a.confirmReloadEdit(page, c)
	click(c, "Cancel")
	if c.record != r {
		t.Fatal("canceled reload changed copy")
	}
	// Dirty the file after the prompt. A cached clean state cannot authorize reload.
	a.confirmReloadEdit(page, c)
	must(os.WriteFile(old, []byte("unsent"), 0600))
	click(c, "Reload")
	check(old, "unsent")
	if c.record != r || a.pendingEdits() != 1 {
		t.Fatal("lost pending edit")
	}
	must(os.WriteFile(old, []byte("before"), 0600))
	c.activate(target)
	c.autoName = "auto.txt"
	a.confirmReloadEdit(page, c)
	click(c, "Reload")
	check(old, "before")
	check(c.record.filename(dir), "latest")
	if c.autoName != "" || c.ctx != nil || a.pendingEdits() != 0 || len(a.queue.Snapshot()) != 0 {
		t.Fatal("reload carried over approval or started upload")
	}
	if changed, err := checkEditOrigin(t.Context(), lease, c.record); err != nil || changed {
		t.Fatal("stale baseline", err)
	}
	must(a.initEdits())
	recovered := a.edits.copies[key]
	if recovered == nil || recovered.record != c.record || recovered.ctx != nil {
		t.Fatal("reloaded copy was not recovered")
	}
	check(recovered.record.filename(dir), "latest")
	// A late save from the old editor must not touch the new working file.
	must(os.WriteFile(old, []byte("late save"), 0600))
	a.confirmReloadEdit(page, recovered)
	click(recovered, "Reload")
	if recovered.record != c.record {
		t.Fatal("unchanged original created another working file")
	}
	check(old, "late save")
	check(recovered.record.filename(dir), "latest")
	must(os.Remove(name))
	a.confirmReloadEdit(page, recovered)
	click(recovered, "Reload")
	if recovered.record != c.record || a.pendingEdits() != 0 {
		t.Fatal("failed reload changed baseline or pending count")
	}
	check(recovered.record.filename(dir), "latest")
}
