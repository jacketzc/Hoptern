package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"github.com/pkg/sftp"
	"net"
	"os"
	"path"
	"testing"
	"time"
)

func TestSubstitutedPartial(t *testing.T) {
	for _, kind := range []string{"replacement", "hardlink", "cloned-trailer", "insecure-directory"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			m := queue(t, dir, fixture)
			data := bytes.Repeat([]byte("same prefix"), 9000)
			req := request(t, true, data)
			m.SetLimit(10000)
			must(t, m.Enqueue([]Request{req}))
			await(t, m, 0, mid)
			shutdown(t, m)
			r := m.jobs[0].record
			d, err := os.Stat(path.Dir(r.Temp))
			must(t, err)
			if !d.IsDir() || d.Mode().Perm() != 0700 || path.Dir(path.Dir(r.Temp)) != path.Dir(req.Destination) {
				t.Fatal("staging is not private and adjacent")
			}
			original, err := os.ReadFile(r.Temp)
			must(t, err)
			foreign := path.Join(path.Dir(req.Destination), "foreign")
			replacement := bytes.Clone(original)
			if kind == "insecure-directory" {
				must(t, os.Chmod(path.Dir(r.Temp), 0755))
			} else {
				must(t, os.Rename(r.Temp, r.Temp+".old"))
				if kind != "cloned-trailer" {
					// Match size, owner, mode and the entire confirmed prefix.
					for i := r.Offset; i < int64(len(replacement)); i++ {
						replacement[i] = '!'
					}
				}
				if kind == "replacement" {
					must(t, os.WriteFile(r.Temp, replacement, 0600))
				} else {
					must(t, os.WriteFile(foreign, replacement, 0600))
					must(t, os.Link(foreign, r.Temp))
				}
			}
			m = queue(t, dir, fixture)
			m.SetLimit(0)
			m.Reconnect(req.Target)
			j := await(t, m, 0, state(Failed))
			if j.FirstWriteOffset != -1 {
				t.Fatal("wrote to a substituted object")
			}
			checkFile(t, r.Temp, replacement)
			if kind == "hardlink" || kind == "cloned-trailer" {
				checkFile(t, foreign, replacement)
			}
			if _, err := os.Stat(req.Destination); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("published substituted file")
			}
		})
	}
}

func TestOverwriteConsent(t *testing.T) {
	for _, when := range []string{"before approval", "during copy", "new local inode"} {
		t.Run(when, func(t *testing.T) {
			run := func(t *testing.T, up bool) {
				m := queue(t, t.TempDir(), fixture)
				data := bytes.Repeat([]byte("data"), 10000)
				r := request(t, up, data)
				m.SetLimit(10000)
				old := []byte("old")
				must(t, os.WriteFile(r.Destination, old, 0600))
				must(t, m.Enqueue([]Request{r}))
				j := await(t, m, 0, state(Conflict))
				if when != "before approval" {
					must(t, m.Action(j.ID, "overwrite", "", false))
					await(t, m, 0, mid)
				}
				changed := []byte("new")
				if when == "new local inode" {
					changed = old
					must(t, os.Rename(r.Destination, r.Destination+".old"))
				}
				must(t, os.WriteFile(r.Destination, changed, 0600))
				must(t, os.Chtimes(r.Destination, j.ExistingModified, j.ExistingModified))
				if when == "before approval" {
					must(t, m.Action(j.ID, "overwrite", "", false))
				}
				m.SetLimit(0)
				await(t, m, 0, state(Conflict))
				checkFile(t, r.Destination, changed)
				must(t, m.Action(j.ID, "overwrite", "", false))
				await(t, m, 0, state(Completed))
				checkFile(t, r.Destination, data)
			}
			if when == "new local inode" {
				run(t, false)
			} else {
				both(t, run)
			}
		})
	}
}

func TestCanceledTreeCommitBarrier(t *testing.T) {
	for _, boundary := range []string{"before trim", "after trim", "after publication"} {
		t.Run(boundary, func(t *testing.T) {
			// Stand in for the writer at the real worker barrier so cancellation
			// occurs after the intent is published and before the snapshot is taken.
			dir := t.TempDir()
			store := path.Join(dir, "transfers")
			must(t, os.Mkdir(store, 0700))
			data := []byte("child")
			req := request(t, true, data)
			parentReq := req
			parentReq.Source = path.Dir(req.Source)
			parentReq.Destination = path.Dir(req.Destination)
			parent := newJob(parentReq, newID(), "", fingerprint(req.Target))
			parent.Directory, parent.Scanned, parent.State = true, true, Running
			child := newJob(req, parent.Batch, parent.ID, parent.Route)
			m := &Manager{dir: store, acquire: fixture, jobs: []*job{parent, child}, barrier: make(chan chan error)}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			child.cancel = cancel
			done := make(chan struct{})
			go func() { defer close(done); m.run(ctx, child, child.record) }()
			var ack chan error
			select {
			case ack = <-m.barrier:
			case <-time.After(3 * time.Second):
				t.Fatal("missing barrier")
			}
			must(t, m.Action(parent.ID, "cancel", "", false))
			m.Clear()
			must(t, m.save())
			saved, err := readManifest(path.Join(store, "tasks.json"))
			must(t, err)
			if len(saved.Records) != 2 || saved.Records[0].State != Canceled || !saved.Records[1].Committing {
				t.Fatal("commit intent lost with parent")
			}
			stage := saved.Records[1]
			if boundary == "after publication" {
				ack <- nil
			} else {
				cancel()
			}
			<-done
			if boundary == "after trim" {
				must(t, os.Truncate(stage.Temp, stage.Size))
			}
			if boundary == "after publication" {
				checkFile(t, req.Destination, data)
				must(t, os.Remove(req.Source))
			}
			// Reopen the persisted image without letting the old worker save again.
			restored := queue(t, dir, fixture)
			restored.Reconnect(req.Target)
			j := await(t, restored, 1, state(Completed))
			if j.FirstWriteOffset != -1 || restored.Snapshot()[0].State != Canceled {
				t.Fatal("replayed child or revived parent")
			}
			checkFile(t, req.Destination, data)
			shutdown(t, restored)
			saved, err = readManifest(path.Join(store, "tasks.json"))
			must(t, err)
			if len(saved.Records) != 0 {
				t.Fatal("settled canceled subtree retained")
			}
		})
	}
}

func TestOverwriteChangedAtBarrier(t *testing.T) {
	both(t, func(t *testing.T, up bool) {
		req := request(t, up, []byte("payload"))
		must(t, os.WriteFile(req.Destination, []byte("old"), 0600))
		l, err := fixture(t.Context(), req.Target)
		must(t, err)
		defer l.Release()
		dst := filesystem{}
		if up {
			dst.client = l.Client
		}
		j := newJob(req, newID(), "", fingerprint(req.Target))
		if err := dst.conflict(t.Context(), &j.record); !errors.Is(err, errConflict) {
			t.Fatal(err)
		}
		j.Replace = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		j.cancel = cancel
		m := &Manager{acquire: fixture, jobs: []*job{j}, barrier: make(chan chan error)}
		done := make(chan struct{})
		go func() { defer close(done); m.run(ctx, j, j.record) }()
		select {
		case ack := <-m.barrier:
			must(t, os.WriteFile(req.Destination, []byte("new"), 0600))
			must(t, os.Chtimes(req.Destination, j.ExistingModified, j.ExistingModified))
			ack <- nil
		case <-time.After(3 * time.Second):
			t.Fatal("missing barrier")
		}
		<-done
		if j.State != Conflict || j.Replace {
			t.Fatalf("expected renewed consent, got %s", j.State)
		}
		checkFile(t, req.Destination, []byte("new"))
	})
}

func TestPosixRenameAloneCannotAuthorizeStage(t *testing.T) {
	must(t, sftp.SetSFTPExtensions("posix-rename@openssh.com"))
	defer sftp.SetSFTPExtensions("hardlink@openssh.com", "posix-rename@openssh.com", "statvfs@openssh.com")
	req := request(t, true, []byte("synthetic"))
	must(t, os.WriteFile(req.Destination, []byte("old"), 0600))
	l, err := fixture(t.Context(), req.Target)
	must(t, err)
	defer l.Release()
	dst := filesystem{l.Client}
	r := record{Task: Task{Request: req}}
	if !errors.Is(dst.conflict(t.Context(), &r), errConflict) {
		t.Fatal("missing conflict")
	}
	r.Replace = true
	if !errors.Is(dst.conflict(t.Context(), &r), errConflict) {
		t.Fatal("posix-only overwrite accepted")
	}
	if _, err := dst.newRemotePartial(&r); !errors.Is(err, errNoReplace) {
		t.Fatal(err)
	}
	// Even an older checkpoint with a cloned matching trailer is unusable.
	r.Nonce = newID()
	r.Temp = remotePartial(req.Destination, newID())
	must(t, os.Mkdir(path.Dir(r.Temp), 0700))
	must(t, os.WriteFile(r.Temp, []byte(r.Nonce), 0600))
	st, err := l.Client.Lstat(r.Temp)
	must(t, err)
	r.Owner, err = identity(st)
	must(t, err)
	if _, err := dst.remoteHandle(&r); !errors.Is(err, errStage) {
		t.Fatal("accepted clone without independent witness", err)
	}
	checkFile(t, req.Destination, []byte("old"))
}

type duringRead struct {
	context.Context
	n    int
	swap func()
}

func (c *duringRead) Err() error {
	c.n++
	if c.n == 2 {
		c.swap()
	}
	return c.Context.Err()
}
func TestPublishRechecksNames(t *testing.T) {
	req := request(t, true, []byte("payload"))
	l, err := fixture(t.Context(), req.Target)
	must(t, err)
	defer l.Release()
	dst := filesystem{l.Client}
	old := make([]byte, 65536)
	must(t, os.WriteFile(req.Destination, old, 0600))
	r := newJob(req, newID(), "", fingerprint(req.Target)).record
	r.Size = 7
	r.HostKey = "fixture"
	if !errors.Is(dst.conflict(t.Context(), &r), errConflict) {
		t.Fatal("missing conflict")
	}
	r.Replace = true
	f, err := dst.newRemotePartial(&r)
	must(t, err)
	_, err = f.WriteAt([]byte("payload"), 0)
	must(t, err)
	must(t, f.Close())
	h := sha256.New()
	h.Write([]byte("payload"))
	r.Digest = digest(h)
	r.Offset = r.Size
	must(t, dst.seal(t.Context(), &r))
	ctx := &duringRead{Context: t.Context(), swap: func() {
		must(t, os.Rename(req.Destination, req.Destination+".previous"))
		old[0] = 1
		must(t, os.WriteFile(req.Destination, old, 0600))
		must(t, os.Chtimes(req.Destination, r.ExistingModified, r.ExistingModified.Add(-time.Second)))
	}}
	if err := dst.guardOverwrite(ctx, &r); !errors.Is(err, errConflict) {
		t.Fatalf("overwrite approval reused: %v", err)
	}
	checkFile(t, req.Destination, old)
	if _, err := os.Stat(r.guardName()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("guard retained on conflict")
	}
	if !errors.Is(dst.conflict(t.Context(), &r), errConflict) {
		t.Fatal("missing replacement conflict")
	}
	r.Replace, r.Committing = true, true
	// Simulate loss of transport just after the probe. Only the durable
	// pre-probe commit record and the on-disk link survive.
	must(t, l.Client.Link(r.Destination, r.guardName()))
	must(t, l.Client.Chtimes(r.guardName(), r.ExistingModified, r.ExistingModified.Add(-time.Second)))
	l.Release()
	r.State = Disconnected
	store := t.TempDir()
	m := &Manager{dir: store, jobs: []*job{{record: r}}}
	if m.Action(r.ID, "cancel", "", false) == nil {
		t.Fatal("discarded guard")
	}
	m.Clear()
	must(t, m.save())
	restarted := &Manager{dir: store}
	must(t, restarted.load())
	if len(restarted.jobs) != 1 {
		t.Fatal("lost journal")
	}
	r = restarted.jobs[0].record
	next, err := fixture(t.Context(), req.Target)
	must(t, err)
	defer next.Release()
	dst = filesystem{next.Client}
	if done, err := dst.recoverCommit(t.Context(), &r); err != nil || done {
		t.Fatalf("guard recovery: %v", err)
	}
	st, err := dst.stat(r.Destination)
	must(t, err)
	if !st.ModTime().Equal(r.ExistingModified) {
		t.Fatal("guard timestamp left behind")
	}
	if _, err := os.Stat(r.guardName()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("guard leaked")
	}
	old[1]++
	must(t, os.WriteFile(req.Destination, old, 0600))
	if err := dst.guardOverwrite(t.Context(), &r); !errors.Is(err, errConflict) || r.Replace {
		t.Fatal("stale approval", err)
	}
	if _, err := os.Stat(r.guardName()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale guard")
	}
	r.Replace = true
	edit := &swapDuringGuard{Context: t.Context(), guard: r.guardName(), swap: func() {
		old[2]++
		must(t, os.WriteFile(r.Destination, old, 0600))
		must(t, os.Chtimes(r.Destination, r.ExistingModified, r.ExistingModified))
	}}
	if err := dst.commit(edit, &r); !errors.Is(err, errConflict) || edit.swap != nil || r.Replace {
		t.Fatal("missed same timestamp edit during rehash", err)
	}
	checkFile(t, r.Destination, old)
	r.Replace, r.Committing = true, true
	mutate := &swapDuringGuard{Context: t.Context(), guard: r.guardName(), swap: func() {
		must(t, os.WriteFile(r.Temp, []byte("changed"), 0600))
	}}
	if err := dst.commit(mutate, &r); err == nil || mutate.swap != nil {
		t.Fatal("published changed payload", err)
	}
	checkFile(t, req.Destination, old)
	checkFile(t, r.guardName(), old)
	if done, err := dst.recoverCommit(t.Context(), &r); err == nil || done || r.Committing {
		t.Fatal("damaged stage still locked", err)
	}
	r.State = Failed
	failed := &Manager{jobs: []*job{{record: r}}}
	must(t, failed.Action(r.ID, "cancel", "", false))
	if failed.jobs[0].State != Canceled {
		t.Fatal("cannot cancel reconciled failure")
	}
	must(t, os.WriteFile(r.Temp, []byte("payload"), 0600))
	// Replace the sealed name with a link to the real witness. Following
	// it would pass handle checks but publish the link instead of its data.
	swapCtx := &swapDuringGuard{Context: t.Context(), guard: r.guardName(), swap: func() {
		must(t, os.Rename(r.Temp, r.Temp+".saved"))
		must(t, os.Symlink(path.Join(path.Dir(r.Temp), r.Witness), r.Temp))
	}}
	if err := dst.commit(swapCtx, &r); err == nil || swapCtx.swap != nil {
		t.Fatal("did not reject mid-guard symlink", err)
	}
	checkFile(t, req.Destination, old)
	if info, err := os.Lstat(req.Destination); err != nil || !info.Mode().IsRegular() {
		t.Fatal("published a symlink")
	}
	must(t, os.Remove(r.Temp))
	must(t, os.Rename(r.Temp+".saved", r.Temp))
	must(t, os.Rename(r.Temp, r.Temp+".original"))
	must(t, os.WriteFile(r.Temp, []byte("changed"), 0600))
	r.Replace = true
	if err := dst.commit(t.Context(), &r); err == nil {
		t.Fatal("substitute published")
	}
	checkFile(t, req.Destination, old)
}

type swapDuringGuard struct {
	context.Context
	guard string
	swap  func()
}

func (c *swapDuringGuard) Err() error {
	if c.swap != nil {
		if _, err := os.Lstat(c.guard); err == nil {
			c.swap()
			c.swap = nil
		}
	}
	return c.Context.Err()
}

func TestRepeatedDisconnectAfterLink(t *testing.T) {
	req := request(t, true, []byte("payload"))
	r := newJob(req, newID(), "", fingerprint(req.Target)).record
	r.Size = 7
	first, err := fixture(t.Context(), req.Target)
	must(t, err)
	dst := filesystem{first.Client}
	f, err := dst.newRemotePartial(&r)
	must(t, err)
	_, err = f.WriteAt([]byte("payload"), 0)
	must(t, err)
	must(t, f.Close())
	h := sha256.New()
	h.Write([]byte("payload"))
	r.Digest, r.Offset, r.Committing = digest(h), 7, true
	must(t, dst.seal(t.Context(), &r))
	must(t, first.Client.Link(r.Temp, r.Destination))
	first.Release()
	for _, at := range []int{0, 1} {
		l, err := fixture(t.Context(), req.Target)
		must(t, err)
		ctx := &duringRead{Context: t.Context(), n: at, swap: func() { l.Client.Close() }}
		done, err := (filesystem{l.Client}).recoverCommit(ctx, &r)
		l.Release()
		if done || !networkError(err) || !r.Committing {
			t.Fatal("lost intent during verification", at, err)
		}
	}
	// Mirror the lease Done watcher while the client is still readable.
	lease, err := fixture(t.Context(), req.Target)
	must(t, err)
	lost, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	duringFinal := &duringRead{Context: lost, swap: func() { cancel(net.ErrClosed) }}
	done, err := (filesystem{lease.Client}).recoverCommit(duringFinal, &r)
	lease.Release()
	if done || !errors.Is(err, context.Canceled) || !r.Committing {
		t.Fatal("lease loss discarded intent", err)
	}
	last, err := fixture(t.Context(), req.Target)
	must(t, err)
	defer last.Release()
	if done, err := (filesystem{last.Client}).recoverCommit(t.Context(), &r); !done || err != nil {
		t.Fatal("unrecognized publication", err)
	}
	checkFile(t, req.Destination, []byte("payload"))
}
