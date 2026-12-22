package transfer

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

func TestMigrateAndRelocate(t *testing.T) {
	old, data := t.TempDir(), t.TempDir()
	_, lock, err := profile.Load(old)
	must(t, err)
	defer lock.Close()
	req := request(t, false, []byte("fixture"))
	req.Destination = `D:\旧位置\文档.txt`
	if os.PathSeparator == '\\' {
		req.Destination = "/old/文档.txt"
	}
	j := newJob(req, newID(), "", fingerprint(req.Target))
	dir := filepath.Join(old, "transfers")
	must(t, os.Mkdir(dir, 0700))
	image := Manager{dir: dir, jobs: []*job{j}}
	must(t, image.save())
	main := filepath.Join(dir, "tasks.json")
	must(t, os.WriteFile(main, []byte("{"), 0600))
	place := "places-id-false.json"
	must(t, os.WriteFile(filepath.Join(old, place), []byte("{}"), 0600))
	held, err := profile.PrepareData(old, data)
	must(t, err)
	defer held.Close()
	if other, err := profile.PrepareData(t.TempDir(), data); err == nil {
		other.Close()
		t.Fatal("data directory unlocked")
	}
	checkFile(t, filepath.Join(data, place), []byte("{}"))
	var calls atomic.Int32
	m := queue(t, data, func(ctx context.Context, target remote.Target) (Lease, error) {
		calls.Add(1)
		return fixture(ctx, target)
	})
	m.RestoreTargets(map[string]remote.Target{req.Target.ID: req.Target})
	m.Reconnect(req.Target)
	if tasks := m.Snapshot(); len(tasks) != 1 || tasks[0].State != Paused || tasks[0].ID != j.ID || calls.Load() != 0 {
		t.Fatal("foreign task lost or started")
	}
	if m.Action(j.ID, "resume", "", false) == nil {
		t.Fatal("foreign path resumed")
	}
	dest := filepath.Join(t.TempDir(), "新位置.txt")
	must(t, m.Relocate(j.ID, dest))
	must(t, m.Action(j.ID, "resume", "", false))
	await(t, m, 0, state(Completed))
	shutdown(t, m)
	checkFile(t, dest, []byte("fixture"))
	checkFile(t, main, []byte("{"))
	must(t, held.Close())
	again, err := profile.PrepareData(old, data)
	must(t, err)
	defer again.Close()
	if len(queue(t, data, fixture).Snapshot()) != 0 || calls.Load() != 1 {
		t.Fatal("replayed migrated transfer")
	}
}

func TestMigrationFailure(t *testing.T) {
	old, data := t.TempDir(), t.TempDir()
	dir := filepath.Join(old, "transfers")
	must(t, os.MkdirAll(filepath.Join(dir, "tasks.json.bak"), 0700))
	src := filepath.Join(dir, "tasks.json")
	must(t, os.WriteFile(src, []byte("original"), 0600))
	if lock, err := profile.PrepareData(old, data); err == nil {
		lock.Close()
		t.Fatal("unsafe backup accepted")
	}
	checkFile(t, src, []byte("original"))
	if _, err := os.Stat(filepath.Join(data, "transfers")); !os.IsNotExist(err) {
		t.Fatal("incomplete migration published")
	}
}

func TestRelocatePartiallyCompletedTree(t *testing.T) {
	req := request(t, false, []byte("fixture"))
	req.SourceDir = true
	root := newJob(req, newID(), "", fingerprint(req.Target))
	root.Directory, root.Scanned, root.State = true, true, Paused
	child := func(name string) *job {
		r := req
		r.SourceDir = false
		r.Source = Paths(true).Join(req.Source, name)
		r.Destination = filepath.Join(req.Destination, name)
		return newJob(r, root.Batch, root.ID, root.Route)
	}
	done, pending := child("one"), child("two")
	done.Destination = filepath.Join(req.Destination, "已改名")
	done.Temp = Paths(false).partial(done.Destination, newID())
	done.Size, done.Offset, done.State = 10, 10, Completed
	done.Committing, done.Digest = true, fingerprint("fixture")
	pending.State, pending.NameConflict = Paused, true
	m := Manager{jobs: []*job{root, done, pending}}
	dir := t.TempDir()
	pending.Committing = true
	if m.Relocate(root.ID, dir) == nil || root.Destination != req.Destination {
		t.Fatal("partially relocated during commit")
	}
	pending.Committing = false
	must(t, m.Relocate(root.ID, dir))
	if done.State != Completed || done.Destination != filepath.Join(dir, "已改名") || done.Temp != "" ||
		pending.State != Paused || !pending.NameConflict || !m.snapshotForDisk().validRecords() {
		t.Fatal("relocation lost completed name, conflict or checkpoint consistency")
	}
}
