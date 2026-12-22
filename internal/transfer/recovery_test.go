package transfer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func mid(j Task) bool { return j.State == Running && j.Offset > 0 && j.Offset < j.Size }

func both(t *testing.T, fn func(*testing.T, bool)) {
	t.Helper()
	t.Run("upload", func(t *testing.T) { fn(t, true) })
	t.Run("download", func(t *testing.T) { fn(t, false) })
}

func TestTransportLoss(t *testing.T) {
	both(t, func(t *testing.T, up bool) {
		leases := make(chan Lease, 5)
		m := queue(t, t.TempDir(), func(ctx context.Context, t remote.Target) (Lease, error) {
			l, err := fixture(ctx, t)
			leases <- l
			return l, err
		})
		data := bytes.Repeat([]byte("bridge"), 140000)
		r := request(t, up, data)
		m.SetLimit(512 << 10)
		must(t, m.Enqueue([]Request{r}))
		first := await(t, m, 0, func(j Task) bool { return mid(j) && j.Offset > 65536 })
		old := <-leases
		must(t, old.Client.Close())
		lost := await(t, m, 0, state(Waiting))
		if lost.Offset < first.Offset || lost.Offset >= lost.Size {
			t.Fatal("invalid checkpoint")
		}
		m.SetLimit(0)
		last := await(t, m, 0, state(Completed))
		if last.ID != first.ID || last.VerifiedOffset != lost.Offset || last.FirstWriteOffset != lost.Offset || len(leases) != 1 || (<-leases).Client == old.Client {
			t.Fatal("unexpected restart or extra lease")
		}
		checkFile(t, r.Destination, data)
		t.Logf("task=%s checkpoint=%d verified=%d firstWrite=%d bytes=%d", last.ID, lost.Offset, last.VerifiedOffset, last.FirstWriteOffset, last.Size)
	})
}

func TestRestore(t *testing.T) {
	both(t, func(t *testing.T, up bool) {
		dir := t.TempDir()
		var calls atomic.Int32
		acquire := func(ctx context.Context, t remote.Target) (Lease, error) {
			calls.Add(1)
			l, err := fixture(ctx, t)
			l.JumpKey = "jump"
			return l, err
		}
		data := bytes.Repeat([]byte("sample"), 45000)
		r := request(t, up, data)
		r.Target.CredentialRef = "sensitive-target"
		r.Target.Jump = remote.Endpoint{ID: "proxy", CredentialRef: "sensitive-proxy"}
		r.JumpKey = "jump"
		m := queue(t, dir, acquire)
		m.SetLimit(256 << 10)
		must(t, m.Enqueue([]Request{r}))
		await(t, m, 0, mid)
		shutdown(t, m)
		saved := m.Snapshot()[0]
		for _, file := range []string{"tasks.json", "tasks.json.bak"} {
			name := path.Join(dir, "transfers", file)
			b, err := os.ReadFile(name)
			must(t, err)
			st, err := os.Stat(name)
			must(t, err)
			if bytes.Contains(b, []byte("sensitive-")) || os.PathSeparator == '/' && st.Mode().Perm() != 0600 {
				t.Fatal("credential reference or insecure permissions")
			}
		}
		must(t, os.WriteFile(path.Join(dir, "transfers", "tasks.json"), []byte("{"), 0600))
		m = queue(t, dir, acquire)
		if m.Limit() != 256<<10 || m.Snapshot()[0].State != Disconnected {
			t.Fatal("not waiting for user")
		}
		m.SetLimit(0)
		wrong := r.Target
		wrong.User = "changed"
		m.Reconnect(wrong)
		wrong = r.Target
		wrong.Jump.ID = "different"
		m.Reconnect(wrong)
		wrong = r.Target
		wrong.ID = "new-id"
		m.Reconnect(wrong)
		if calls.Load() != 1 || m.Snapshot()[0].State != Disconnected {
			t.Fatal("changed route woke task")
		}
		m.Reconnect(r.Target)
		last := await(t, m, 0, state(Completed))
		if calls.Load() != 2 || last.VerifiedOffset != saved.Offset || last.FirstWriteOffset != saved.Offset {
			t.Fatal("incorrect resume position")
		}
		checkFile(t, r.Destination, data)
		shutdown(t, m)
		if len(queue(t, dir, acquire).Snapshot()) != 0 {
			t.Fatal("completed tasks persisted")
		}
	})
}

func TestCrashCheckpoint(t *testing.T) {
	both(t, func(t *testing.T, up bool) {
		data := bytes.Repeat([]byte("data"), 100000)
		r := request(t, up, data)
		dir := t.TempDir()
		m := queue(t, dir, fixture)
		m.SetLimit(256 << 10)
		must(t, m.Enqueue([]Request{r}))
		await(t, m, 0, mid)
		must(t, m.flush(t.Context()))
		name := path.Join(dir, "transfers", "tasks.json")
		d, err := readManifest(name)
		must(t, err)
		b, err := os.ReadFile(name)
		must(t, err)
		n := d.Records[0].Offset
		await(t, m, 0, func(j Task) bool { return j.Offset > n })
		shutdown(t, m)
		// Inject a crash image from before a later acknowledged write.
		must(t, os.WriteFile(name, b, 0600))
		m = queue(t, dir, fixture)
		if m.Snapshot()[0].State != Disconnected {
			t.Fatal("unexpected automatic start")
		}
		m.SetLimit(0)
		m.Reconnect(r.Target)
		j := await(t, m, 0, state(Completed))
		if j.VerifiedOffset != n || j.FirstWriteOffset != n {
			t.Fatal("used unconfirmed tail")
		}
		checkFile(t, r.Destination, data)
		// Recreate the manifest immediately after publication, before completion
		// was recorded. The former partial name is gone and only the final exists.
		m.mu.Lock()
		intent := m.jobs[0].record
		m.mu.Unlock()
		shutdown(t, m)
		intent.State = Verifying
		fake := Manager{dir: path.Dir(name), jobs: []*job{{record: intent}}}
		must(t, fake.save())
		must(t, os.Remove(r.Source))
		m = queue(t, dir, fixture)
		m.Reconnect(r.Target)
		j = await(t, m, 0, state(Completed))
		if j.FirstWriteOffset != -1 {
			t.Fatal("recommitted an already published file")
		}
		checkFile(t, r.Destination, data)
	})
}

func TestTamper(t *testing.T) {
	for _, what := range []string{"source", "partial", "missing", "short", "link", "replacement"} {
		t.Run(what, func(t *testing.T) {
			both(t, func(t *testing.T, up bool) {
				dir := t.TempDir()
				m := queue(t, dir, fixture)
				data := bytes.Repeat([]byte("untouched"), 50000)
				r := request(t, up, data)
				if !up {
					must(t, os.WriteFile(r.Destination, []byte("old"), 0600))
				}
				m.SetLimit(100000)
				must(t, m.Enqueue([]Request{r}))
				var j Task
				if !up {
					j = await(t, m, 0, state(Conflict))
					must(t, m.Action(j.ID, "overwrite", "", false))
				}
				await(t, m, 0, mid)
				shutdown(t, m)
				name := m.jobs[0].Temp
				if up {
					must(t, os.WriteFile(r.Destination, []byte("old"), 0600))
				}
				switch what {
				case "source", "partial":
					if what == "source" {
						name = r.Source
					}
					st, err := os.Stat(name)
					must(t, err)
					f, err := os.OpenFile(name, os.O_WRONLY, 0)
					must(t, err)
					_, err = f.WriteAt([]byte("!"), 0)
					must(t, err)
					must(t, f.Close())
					must(t, os.Chtimes(name, st.ModTime(), st.ModTime()))
				case "missing":
					must(t, os.Remove(name))
				case "short":
					must(t, os.Truncate(name, 1))
				case "link":
					must(t, os.Remove(name))
					must(t, os.Symlink(r.Source, name))
				case "replacement":
					if up && os.PathSeparator == '\\' {
						t.Skip("requires real POSIX mode substitution")
					}
					b, err := os.ReadFile(name)
					must(t, err)
					must(t, os.Rename(name, name+".previous"))
					must(t, os.WriteFile(name, b, 0644))
				}
				m = queue(t, dir, fixture)
				m.SetLimit(0)
				m.Reconnect(r.Target)
				if up {
					j = await(t, m, 0, state(Conflict))
					checkFile(t, r.Destination, []byte("old"))
					must(t, m.Action(j.ID, "rename", "alternate", false))
				}
				j = await(t, m, 0, state(Failed))
				if j.FirstWriteOffset != -1 || j.Reason == "" {
					t.Fatal("unsafe resume")
				}
				checkFile(t, r.Destination, []byte("old"))
				must(t, m.Action(j.ID, "rename", "fresh", false))
				await(t, m, 0, state(Completed))
				checkFile(t, r.Destination, []byte("old"))
			})
		})
	}
}

func TestTrustAndPermanentErrors(t *testing.T) {
	for _, kind := range []string{"host", "jump", "credential", "permission"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			m := queue(t, t.TempDir(), func(ctx context.Context, t remote.Target) (Lease, error) {
				calls.Add(1)
				if kind == "credential" {
					return Lease{}, errors.New("secret-reference")
				}
				if kind == "permission" {
					return Lease{}, os.ErrPermission
				}
				l, e := fixture(ctx, t)
				l.JumpKey = "jump"
				if kind == "host" {
					l.HostKey = "bad"
				} else {
					l.JumpKey = "bad"
				}
				return l, e
			})
			r := request(t, true, nil)
			r.Target.Jump.ID = "proxy"
			r.JumpKey = "jump"
			must(t, m.Enqueue([]Request{r}))
			j := await(t, m, 0, state(Failed))
			if calls.Load() != 1 || strings.Contains(j.Reason, "secret-reference") {
				t.Fatal("unsafe error handling")
			}
		})
	}
}

func TestPauseAndDisconnect(t *testing.T) {
	var calls atomic.Int32
	m := queue(t, t.TempDir(), func(ctx context.Context, t remote.Target) (Lease, error) { calls.Add(1); return fixture(ctx, t) })
	data := bytes.Repeat([]byte("x"), 100000)
	a, b := request(t, true, data), request(t, false, data)
	m.SetLimit(50000)
	must(t, m.Enqueue([]Request{a, b}))
	j := await(t, m, 0, mid)
	await(t, m, 1, mid)
	must(t, m.Action(j.ID, "pause", "", false))
	m.Disconnect(a.Target.ID)
	time.Sleep(650 * time.Millisecond)
	if calls.Load() != 2 || m.Snapshot()[1].State != Disconnected {
		t.Fatal("background retry during disconnect")
	}
	m.SetLimit(0)
	m.Reconnect(a.Target)
	await(t, m, 1, state(Completed))
	if calls.Load() != 3 || m.Snapshot()[0].State != Paused {
		t.Fatal("manual pause lost")
	}
	must(t, m.Action(j.ID, "resume", "", false))
	await(t, m, 0, state(Completed))
	checkFile(t, a.Destination, data)
	checkFile(t, b.Destination, data)
}

func TestLegacyWitnessResume(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("legacy"), 20000)
	req := request(t, true, data)
	m := queue(t, dir, fixture)
	m.SetLimit(64 << 10)
	must(t, m.Enqueue([]Request{req}))
	await(t, m, 0, mid)
	shutdown(t, m)
	// M4 stored an independent hard link and no RenameStage field.
	r := m.jobs[0].record
	r.RenameStage = false
	r.Witness = newID()
	must(t, os.Link(r.Temp, path.Join(path.Dir(r.Temp), r.Witness)))
	old := Manager{dir: m.dir, jobs: []*job{{record: r}}}
	must(t, old.save())
	restored := queue(t, dir, fixture)
	restored.Reconnect(req.Target)
	finished := await(t, restored, 0, state(Completed))
	if finished.ID != r.ID || finished.VerifiedOffset != r.Offset || finished.FirstWriteOffset != r.Offset || r.Offset <= 0 {
		t.Fatal("lost legacy checkpoint")
	}
	checkFile(t, req.Destination, data)
	if _, err := os.Lstat(path.Dir(r.Temp)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy staging retained", err)
	}
}
