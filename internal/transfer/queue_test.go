package transfer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/sftptest"
	"github.com/pkg/sftp"
)

func TestDirectories(t *testing.T) {
	both(t, func(t *testing.T, up bool) {
		dir := t.TempDir()
		m := queue(t, dir, fixture)
		root := t.TempDir()
		src, dst := filepath.Join(root, "source"), filepath.Join(root, "dest")
		must(t, os.MkdirAll(filepath.Join(src, "inner", "empty"), 0700))
		must(t, os.MkdirAll(filepath.Join(dst, "inner"), 0700))
		odd := "file ; & <b> \n"
		if filepath.Separator == '\\' {
			odd = "文件 ; & 中文"
		}
		good := filepath.Join(dst, odd)
		bad := filepath.Join(src, "loop")
		existing := filepath.Join(dst, "inner", "name")
		must(t, os.WriteFile(filepath.Join(src, odd), []byte("first"), 0600))
		must(t, os.WriteFile(filepath.Join(src, "inner", "name"), []byte("new"), 0600))
		must(t, os.WriteFile(existing, []byte("old"), 0600))
		must(t, os.Symlink(src, bad))
		r := Request{Target: remote.Target{ID: "test"}, Upload: up, SourceDir: true, Source: src, Destination: dst, HostKey: "test"}
		badSource, conflictDest := bad, existing
		if up {
			r.Destination, conflictDest = sftptest.Path(dst), sftptest.Path(existing)
		} else {
			r.Source, badSource = sftptest.Path(src), sftptest.Path(bad)
		}
		must(t, m.Enqueue([]Request{r}))
		deadline := time.Now().Add(5 * time.Second)
		var conflict, failed string
		for {
			settled := true
			for _, j := range m.Snapshot() {
				if j.State == Failed && j.Source == badSource {
					failed = j.ID
				}
				if j.State == Conflict && j.Destination == conflictDest {
					conflict = j.ID
				}
				if !j.Directory && active(j.State) {
					settled = false
				}
			}
			if settled && conflict != "" && failed != "" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("scan failed")
			}
			time.Sleep(time.Millisecond * 5)
		}
		checkFile(t, good, []byte("first"))
		checkFile(t, existing, []byte("old"))
		st, err := os.Stat(filepath.Join(dst, "inner", "empty"))
		must(t, err)
		if !st.IsDir() {
			t.Fatal("empty directory lost")
		}
		if _, err := os.Lstat(filepath.Join(dst, "loop")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("followed link")
		}
		m.Clear()
		shutdown(t, m)
		must(t, os.WriteFile(good, []byte("keep"), 0600))
		must(t, os.Remove(bad))
		must(t, os.WriteFile(bad, []byte("fixed"), 0600))
		m = queue(t, dir, fixture)
		m.Reconnect(r.Target)
		if up {
			must(t, m.Action(conflict, "rename", "incoming", false))
			checkFile(t, existing, []byte("old"))
			existing = filepath.Join(dst, "inner", "incoming")
		} else {
			must(t, m.Action(conflict, "overwrite", "", false))
		}
		must(t, m.Action(failed, "retry", "", false))
		parent := await(t, m, 0, state(Completed))
		if parent.Size != 13 || parent.Offset != 13 {
			t.Fatalf("bad directory summary %d/%d", parent.Offset, parent.Size)
		}
		checkFile(t, good, []byte("keep"))
		checkFile(t, existing, []byte("new"))
		checkFile(t, filepath.Join(dst, "loop"), []byte("fixed"))
		m.Clear()
		if len(m.Snapshot()) != 0 {
			t.Fatal("completed subtree retained")
		}
	})
}

func TestUnsafePaths(t *testing.T) {
	m := queue(t, t.TempDir(), fixture)
	r := request(t, false, []byte("payload"))
	for _, name := range []string{"relative", "/parent/../other", "/", "/path//file", "/parent/./bad", "/bad\x00name"} {
		bad := r
		bad.Destination = name
		if m.Enqueue([]Request{r, bad}) == nil || len(m.Snapshot()) != 0 {
			t.Fatal("invalid batch accepted")
		}
	}
	outside := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	must(t, os.Symlink(outside, link))
	r.Destination = filepath.Join(link, "bad")
	must(t, m.Enqueue([]Request{r}))
	await(t, m, 0, state(Failed))
	if _, err := os.Stat(path.Join(outside, "bad")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("escaped destination")
	}
}

func TestSchedulerAndClose(t *testing.T) {
	started := make(chan string, 12)
	stop := make(chan struct{})
	m := queue(t, t.TempDir(), func(ctx context.Context, t remote.Target) (Lease, error) {
		started <- t.ID
		<-stop // Simulate an acquire that returns after cancellation.
		return fixture(ctx, t)
	})
	var requests []Request
	for i := range 12 {
		r := request(t, true, nil)
		r.Target.ID = fmt.Sprint(i / 4)
		requests = append(requests, r)
	}
	must(t, m.Enqueue(requests))
	counts := map[string]int{}
	for range 4 {
		select {
		case id := <-started:
			counts[id]++
		case <-time.After(time.Second):
			t.Fatal("unused worker slots")
		}
	}
	for _, n := range counts {
		if n > 2 {
			t.Fatal("host limit exceeded")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	err := m.Close(ctx)
	close(stop)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("close ignored deadline")
	}
	shutdown(t, m)
	if len(started) != 0 {
		t.Fatal("excess lease acquisition")
	}
	for _, j := range m.Snapshot() {
		if j.State != Disconnected {
			t.Fatal("late lease revived task")
		}
	}
}

func TestConflictChoices(t *testing.T) {
	m := queue(t, t.TempDir(), fixture)
	var batch []Request
	for range 6 {
		r := request(t, true, []byte("new"))
		must(t, os.WriteFile(r.Destination, []byte("old"), 0600))
		batch = append(batch, r)
	}
	must(t, m.Enqueue(batch[:5]))
	must(t, m.Enqueue(batch[5:]))
	j := await(t, m, 0, state(Conflict))
	if m.Action(j.ID, "rename", "../escape", false) == nil {
		t.Fatal("unsafe rename accepted")
	}
	must(t, m.Action(j.ID, "skip", "", true))
	for i := range 5 {
		await(t, m, i, state(Canceled))
		checkFile(t, batch[i].Destination, []byte("old"))
	}
	j = await(t, m, 5, state(Conflict))
	must(t, m.Action(j.ID, "cancel", "", false))
	checkFile(t, batch[5].Destination, []byte("old"))
}

func TestNoAtomicOverwrite(t *testing.T) {
	must(t, sftp.SetSFTPExtensions())
	defer sftp.SetSFTPExtensions("hardlink@openssh.com", "posix-rename@openssh.com", "statvfs@openssh.com")
	m := queue(t, t.TempDir(), fixture)
	r := request(t, true, []byte("new"))
	must(t, os.WriteFile(r.Destination, []byte("old"), 0600))
	must(t, m.Enqueue([]Request{r}))
	j := await(t, m, 0, state(Conflict))
	if j.FirstWriteOffset != -1 || m.Action(j.ID, "overwrite", "", false) == nil {
		t.Fatal("unsafe overwrite")
	}
	must(t, m.Action(j.ID, "rename", "safe", false))
	await(t, m, 0, state(Completed))
	checkFile(t, r.Destination, []byte("old"))
	checkFile(t, path.Join(path.Dir(r.Destination), "safe"), []byte("new"))

	folder := request(t, true, nil)
	folder.Source = t.TempDir()
	folder.SourceDir = true
	must(t, os.WriteFile(path.Join(folder.Source, "nested"), []byte("data"), 0600))
	must(t, m.Enqueue([]Request{folder}))
	await(t, m, 1, state(Completed))
	checkFile(t, path.Join(folder.Destination, "nested"), []byte("data"))

	download := request(t, false, []byte("still available"))
	must(t, m.Enqueue([]Request{download}))
	await(t, m, 3, state(Completed))
	checkFile(t, download.Destination, []byte("still available"))

	// A competing creation after initial admission must not be displaced.
	l, err := fixture(t.Context(), r.Target)
	must(t, err)
	defer l.Release()
	fs := filesystem{l.Client}
	staged := record{Task: Task{Request: r, Size: 3}}
	staged.Destination = path.Join(path.Dir(r.Destination), "race")
	must(t, fs.conflict(t.Context(), &staged))
	f, err := fs.newRemotePartial(&staged)
	must(t, err)
	_, err = f.WriteAt([]byte("new"), 0)
	must(t, err)
	must(t, f.Close())
	must(t, fs.seal(t.Context(), &staged))
	must(t, os.WriteFile(staged.Destination, []byte("competitor"), 0600))
	if !errors.Is(fs.commit(t.Context(), &staged, func() error { return nil }, func() error { return nil }), errConflict) {
		t.Fatal("publication must fail closed")
	}
	checkFile(t, staged.Destination, []byte("competitor"))
	checkFile(t, staged.Temp, []byte("new"))
}

func TestNetworkRetryLimit(t *testing.T) {
	var calls atomic.Int32
	m := queue(t, t.TempDir(), func(context.Context, remote.Target) (Lease, error) {
		calls.Add(1)
		return Lease{}, net.ErrClosed
	})
	must(t, m.Enqueue([]Request{request(t, true, nil)}))
	await(t, m, 0, state(Disconnected))
	if calls.Load() != 4 {
		t.Fatal("incorrect retry limit")
	}
}

func TestLateConflict(t *testing.T) {
	both(t, func(t *testing.T, up bool) {
		m := queue(t, t.TempDir(), fixture)
		m.SetLimit(10000)
		r := request(t, up, make([]byte, 100000))
		must(t, m.Enqueue([]Request{r}))
		await(t, m, 0, mid)
		must(t, os.WriteFile(r.Destination, []byte("other"), 0600))
		m.SetLimit(0)
		j := await(t, m, 0, state(Conflict))
		checkFile(t, r.Destination, []byte("other"))
		if up {
			temp := m.snapshotForDisk().Records[0].Temp
			if m.Action(j.ID, "rename", path.Base(path.Dir(temp)), false) == nil {
				t.Fatal("accepted staging directory")
			}
			must(t, m.save())
			saved, err := readManifest(path.Join(m.dir, "tasks.json"))
			must(t, err)
			if saved.Records[0].Destination != r.Destination {
				t.Fatal("invalid rename changed destination")
			}
		}
		must(t, m.Action(j.ID, "rename", "safe", false))
		await(t, m, 0, state(Completed))
		checkFile(t, r.Destination, []byte("other"))
	})
}

func TestDecisionBeforeLaterConflict(t *testing.T) {
	for _, choice := range []string{"overwrite", "skip"} {
		t.Run(choice, func(t *testing.T) {
			wait := make(chan struct{})
			m := queue(t, t.TempDir(), func(ctx context.Context, t remote.Target) (Lease, error) {
				if t.ID == "later" {
					select {
					case <-wait:
					case <-ctx.Done():
						return Lease{}, ctx.Err()
					}
				}
				return fixture(ctx, t)
			})
			a, b := request(t, false, []byte("first")), request(t, false, []byte("second"))
			b.Target.ID = "later"
			for _, r := range []Request{a, b} {
				must(t, os.WriteFile(r.Destination, []byte("old"), 0600))
			}
			must(t, m.Enqueue([]Request{a, b}))
			j := await(t, m, 0, state(Conflict))
			must(t, m.Action(j.ID, choice, "", true))
			close(wait)
			if choice == "skip" {
				await(t, m, 1, state(Canceled))
				checkFile(t, b.Destination, []byte("old"))
			} else {
				await(t, m, 1, state(Completed))
				checkFile(t, b.Destination, []byte("second"))
			}
		})
	}
}

func TestRouteChangedDuringPause(t *testing.T) {
	m := queue(t, t.TempDir(), fixture)
	r := request(t, false, make([]byte, 10000))
	m.SetLimit(1000)
	must(t, m.Enqueue([]Request{r}))
	j := await(t, m, 0, mid)
	must(t, m.Action(j.ID, "pause", "", false))
	other := r.Target
	other.User = "changed"
	m.Reconnect(other)
	if m.Action(j.ID, "resume", "", false) == nil {
		t.Fatal("stale route accepted")
	}
	m.Reconnect(r.Target)
	if m.Snapshot()[0].State != Paused {
		t.Fatal("user pause lost")
	}
	m.SetLimit(0)
	must(t, m.Action(j.ID, "resume", "", false))
	await(t, m, 0, state(Completed))
}

func TestStorageFailurePreventsCommit(t *testing.T) {
	dir := t.TempDir()
	m := queue(t, dir, fixture)
	r := request(t, false, make([]byte, 10000))
	m.SetLimit(1000)
	must(t, m.Enqueue([]Request{r}))
	await(t, m, 0, mid)
	// Block the atomic rename while leaving the previous destination untouched.
	store := path.Join(dir, "transfers")
	must(t, os.Rename(store, store+"-backup"))
	must(t, os.WriteFile(store, nil, 0600))
	m.SetLimit(0)
	j := await(t, m, 0, state(Failed))
	if !strings.Contains(j.Reason, "save") {
		t.Fatal("missing persistence error")
	}
	if _, err := os.Stat(r.Destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("published without intent")
	}
	must(t, os.Remove(store))
	must(t, os.Rename(store+"-backup", store))
	must(t, m.Action(j.ID, "retry", "", false))
	await(t, m, 0, state(Completed))
}

func TestInvalidManifests(t *testing.T) {
	dir := t.TempDir()
	m := queue(t, dir, fixture)
	shutdown(t, m)
	for _, name := range []string{"tasks.json", "tasks.json.bak"} {
		must(t, os.WriteFile(path.Join(dir, "transfers", name), []byte(`{"Version":1,"Limit":12}`), 0600))
	}
	if m, err := New(dir, fixture); err == nil {
		shutdown(t, m)
		t.Fatal("corrupt queue silently accepted")
	}
}

func TestCancelKeepsPartial(t *testing.T) {
	both(t, func(t *testing.T, up bool) {
		m := queue(t, t.TempDir(), fixture)
		r := request(t, up, make([]byte, 50000))
		m.SetLimit(20000)
		must(t, m.Enqueue([]Request{r}))
		j := await(t, m, 0, mid)
		must(t, m.Action(j.ID, "cancel", "", false))
		shutdown(t, m)
		if m.Snapshot()[0].State != Canceled {
			t.Fatal("late worker revived canceled task")
		}
		if _, err := os.Stat(r.Destination); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("canceled task published")
		}
		part, err := os.Stat(m.jobs[0].Temp)
		must(t, err)
		if part.Size() < j.Offset {
			t.Fatal("discarded partial file")
		}
	})
}

func TestInterruptedScan(t *testing.T) {
	both(t, func(t *testing.T, up bool) {
		root := t.TempDir()
		src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
		if up {
			dst = sftptest.Path(dst)
		} else {
			src = sftptest.Path(src)
		}
		must(t, os.Mkdir(src, 0700))
		must(t, os.Mkdir(dst, 0700))
		r := Request{Target: remote.Target{ID: "test"}, Upload: up, SourceDir: true, Source: src, Destination: dst, HostKey: "test"}
		// Inject a persisted scan after its first group of names. Terminal
		// children must survive until the entire directory is finished.
		dir := t.TempDir()
		q := queue(t, dir, fixture)
		shutdown(t, q)
		parent := newJob(r, newID(), "", fingerprint(r.Target))
		parent.Directory, parent.State = true, Verifying
		q.jobs = append(q.jobs, parent)
		for i := range 65 {
			name := fmt.Sprint(i)
			c := r
			c.SourceDir = false
			c.Source, c.Destination = Paths(!up).Join(src, name), Paths(up).Join(dst, name)
			must(t, os.WriteFile(c.Source, []byte("data"), 0600))
			if i < 64 {
				must(t, os.WriteFile(c.Destination, []byte("keep"), 0600))
				child := newJob(c, parent.Batch, parent.ID, parent.Route)
				child.State = Completed
				q.jobs = append(q.jobs, child)
			}
		}
		parent.State = Conflict
		test := &Manager{jobs: q.jobs}
		if test.Action(parent.ID, "rename", "other", false) == nil {
			t.Fatal("renamed interrupted parent")
		}
		must(t, q.save())
		_, err := readManifest(path.Join(q.dir, "tasks.json"))
		must(t, err)
		parent.State = Verifying
		must(t, q.save())
		q = queue(t, dir, fixture)
		q.Reconnect(r.Target)
		await(t, q, 0, state(Completed))
		if len(q.Snapshot()) != 66 {
			t.Fatal("duplicate or missing entries")
		}
		for i := range 64 {
			checkFile(t, path.Join(dst, fmt.Sprint(i)), []byte("keep"))
		}
		checkFile(t, path.Join(dst, "64"), []byte("data"))
	})
}

// Hold actual leases at admission, then allow a real SFTP upload to finish.
// Lowering either cap must not revoke a lease or refill an excess slot.
func TestLowerConcurrencyDuringUploads(t *testing.T) {
	started := make(chan string, 8)
	gates := map[string]chan struct{}{"a": make(chan struct{}, 4), "b": make(chan struct{}, 4)}
	m := queue(t, t.TempDir(), func(ctx context.Context, target remote.Target) (Lease, error) {
		started <- target.ID
		select {
		case <-gates[target.ID]:
			return fixture(ctx, target)
		case <-ctx.Done():
			return Lease{}, ctx.Err()
		}
	})
	var batch []Request
	for _, id := range []string{"a", "a", "a", "a", "b", "b", "b"} {
		r := request(t, true, []byte("keep"))
		r.Target.ID = id
		batch = append(batch, r)
	}
	take := func() string {
		t.Helper()
		select {
		case id := <-started:
			return id
		case <-time.After(3 * time.Second):
			t.Fatal("missing worker")
			return ""
		}
	}
	must(t, m.Enqueue(batch))
	counts := map[string]int{}
	for range 4 {
		counts[take()]++
	}
	if counts["a"] != 2 || counts["b"] != 2 {
		t.Fatal(counts)
	}
	m.SetConcurrency(2, 1)
	for range 2 {
		gates["a"] <- struct{}{}
	}
	for _, i := range []int{0, 1} {
		await(t, m, i, state(Completed))
	}
	if m.Snapshot()[2].State != Queued {
		t.Fatal("global limit not enforced")
	}
	for range 2 {
		gates["b"] <- struct{}{}
	}
	for _, i := range []int{4, 5} {
		await(t, m, i, state(Completed))
	}
	if take() != "a" || take() != "b" || m.Snapshot()[3].State != Queued {
		t.Fatal("host limit not enforced")
	}
	m.SetConcurrency(3, 2)
	if take() != "a" {
		t.Fatal("raised cap did not wake queue")
	}
	for _, id := range []string{"a", "a", "b"} {
		gates[id] <- struct{}{}
	}
	for i := range batch {
		await(t, m, i, state(Completed))
	}
}
