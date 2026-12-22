package transfer

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/sftptest"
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
	if root.Scanned || !done.RecheckLocal || done.State != Paused || done.Destination != filepath.Join(dir, "已改名") || done.Temp != "" ||
		pending.State != Paused || !pending.NameConflict || !m.snapshotForDisk().validRecords() {
		t.Fatal("relocation lost completed name, conflict or checkpoint consistency")
	}
}

// Exercise the actual on-disk destinations, including a conflict-renamed
// child. A snapshot alone cannot prove that a download was published.
func TestRelocateDownloadRestart(t *testing.T) {
	for _, kind := range []string{"empty", "absent", "different", "identical"} {
		t.Run(kind, func(t *testing.T) {
			src, a, b, data := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
			if kind == "absent" {
				b = filepath.Join(b, "new")
			}
			first := []byte("original")
			for _, name := range []string{"one", "two"} {
				must(t, os.WriteFile(filepath.Join(src, name), first, 0600))
				must(t, os.WriteFile(filepath.Join(a, name), []byte("old"), 0600))
			}
			m := queue(t, data, fixture)
			req := Request{Target: remote.Target{ID: "test"}, HostKey: "test", SourceDir: true, Source: sftptest.Path(src), Destination: a}
			must(t, m.Enqueue([]Request{req}))
			one, two := await(t, m, 1, state(Conflict)), await(t, m, 2, state(Conflict))
			if filepath.Base(one.Destination) != "one" {
				one, two = two, one
			}
			must(t, m.Action(one.ID, "rename", "renamed", false))
			index := 1
			if m.Snapshot()[1].ID != one.ID {
				index = 2
			}
			await(t, m, index, state(Completed))
			checkFile(t, filepath.Join(a, "renamed"), first)
			root := m.Snapshot()[0]
			// Start the second download and pause after the first byte.
			m.SetLimit(1)
			must(t, m.Action(two.ID, "overwrite", "", false))
			await(t, m, 3-index, func(j Task) bool { return j.State == Running && j.Offset > 0 && j.Offset < j.Size })
			must(t, m.Action(root.ID, "pause", "", false))
			shutdown(t, m)
			m = queue(t, data, fixture)
			m.SetLimit(0)
			if task := m.Snapshot()[3-index]; task.State != Paused || task.Offset == 0 {
				t.Fatal("missing paused checkpoint")
			}
			partial := m.jobs[3-index].Temp
			must(t, m.Relocate(root.ID, b))
			shutdown(t, m)
			name := filepath.Join(b, "renamed")
			var existing os.FileInfo
			switch kind {
			case "different":
				must(t, os.WriteFile(name, []byte("modified"), 0600))
			case "identical":
				must(t, os.WriteFile(name, first, 0600))
				var err error
				existing, err = os.Stat(name)
				must(t, err)
			}
			m = queue(t, data, fixture)
			m.RestoreTargets(map[string]remote.Target{"test": req.Target})
			m.Reconnect(req.Target)
			if tasks := m.Snapshot(); len(tasks) != 3 || tasks[index].State != Paused || tasks[3-index].ID != two.ID || tasks[3-index].State != Paused {
				t.Fatal("lost paused children")
			}
			must(t, m.Action(root.ID, "resume", "", false))
			await(t, m, 3-index, state(Completed))
			checkFile(t, filepath.Join(b, "two"), first)
			switch kind {
			case "different":
				await(t, m, index, state(Conflict))
				checkFile(t, name, []byte("modified"))
				must(t, m.Action(one.ID, "overwrite", "", false))
			case "identical":
				await(t, m, index, state(Completed))
				now, err := os.Stat(name)
				must(t, err)
				if !os.SameFile(existing, now) {
					t.Fatal("republished identical file")
				}
			default:
				await(t, m, index, func(task Task) bool { return task.State == Paused && task.Reason == errMissingLocal.Error() })
				if m.Snapshot()[0].State == Completed {
					t.Fatal("false completion")
				}
				if _, err := os.Stat(name); !os.IsNotExist(err) {
					t.Fatal("downloaded without confirmation")
				}
				must(t, m.Action(one.ID, "resume", "", false))
			}
			finished := await(t, m, 0, state(Completed))
			if finished.Offset != int64(2*len(first)) || len(m.Snapshot()) != 3 {
				t.Fatal("incorrect directory totals")
			}
			checkFile(t, name, first)
			checkFile(t, filepath.Join(a, "renamed"), first)
			checkFile(t, filepath.Join(a, "one"), []byte("old"))
			checkFile(t, filepath.Join(a, "two"), []byte("old"))
			if st, err := os.Stat(partial); err != nil || st.Size() == 0 {
				t.Fatal("old partial removed")
			}
		})
	}
}

func TestRelocateDirectoryConflict(t *testing.T) {
	for _, action := range []string{"skip", "cancel", "batch-skip", "restore-skipped"} {
		t.Run(action, func(t *testing.T) {
			src, old, next, data := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
			nested := filepath.Join("branch", "deep")
			must(t, os.MkdirAll(filepath.Join(src, nested), 0700))
			must(t, os.WriteFile(filepath.Join(src, nested, "part"), []byte("payload"), 0600))
			must(t, os.WriteFile(filepath.Join(old, "original"), []byte("keep"), 0600))
			req := Request{Target: remote.Target{ID: "test"}, HostKey: "test", SourceDir: true, Source: sftptest.Path(src), Destination: old}
			m := queue(t, data, fixture)
			m.SetLimit(1)
			must(t, m.Enqueue([]Request{req}))
			await(t, m, 3, func(j Task) bool { return j.State == Running && j.Offset > 0 && j.Offset < j.Size })
			root := m.Snapshot()[0].ID
			must(t, m.Action(root, "pause", "", false))
			shutdown(t, m)
			partial := m.jobs[3].Temp
			before, err := os.ReadFile(partial)
			must(t, err)
			if len(before) == 0 {
				t.Fatal("no partial")
			}
			m = queue(t, data, fixture)
			m.SetLimit(0)
			must(t, m.Relocate(root, next))
			must(t, os.WriteFile(filepath.Join(next, "branch"), []byte("collision"), 0600))
			must(t, os.WriteFile(filepath.Join(src, "sibling"), []byte("ok"), 0600))
			shutdown(t, m)
			m = queue(t, data, fixture)
			m.RestoreTargets(map[string]remote.Target{"test": req.Target})
			must(t, m.Action(root, "resume", "", false))
			conflict := await(t, m, 1, state(Conflict))
			await(t, m, 4, state(Completed))
			if action == "restore-skipped" {
				// Recreate a pre-fix checkpoint with a canceled rescan and queued descendants.
				image := m.snapshotForDisk()
				image.Records[1].State = Canceled
				shutdown(t, m)
				saved := Manager{dir: m.dir}
				for _, r := range image.Records {
					saved.jobs = append(saved.jobs, &job{record: r})
				}
				must(t, saved.save())
				m = queue(t, data, fixture)
			} else {
				op := action
				if op == "batch-skip" {
					op = "skip"
				}
				must(t, m.Action(conflict.ID, op, "", action == "batch-skip"))
			}
			tasks := m.Snapshot()
			for _, j := range tasks[1:4] {
				if j.State != Canceled {
					t.Fatalf("after %s, %s is %s", action, filepath.Base(j.Destination), j.State)
				}
			}
			if tasks[0].State != Completed || tasks[4].State != Completed {
				t.Fatal("unrelated sibling or ancestor did not settle")
			}
			checkFile(t, filepath.Join(next, "sibling"), []byte("ok"))
			checkFile(t, filepath.Join(next, "branch"), []byte("collision"))
			checkFile(t, filepath.Join(old, "original"), []byte("keep"))
			checkFile(t, partial, before)
			shutdown(t, m)
			if len(queue(t, data, fixture).Snapshot()) != 0 {
				t.Fatal("canceled subtree returned after restart")
			}
		})
	}
}
