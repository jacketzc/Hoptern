package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"os"
	"path"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

func TestSubstitutedPartial(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("requires real POSIX mode and inode substitutions")
	}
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
				if up {
					if m.Action(j.ID, "overwrite", "", false) == nil {
						t.Fatal("unconditional remote overwrite")
					}
					checkFile(t, r.Destination, old)
					return
				}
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
			parentReq.Source = Paths(false).Dir(req.Source)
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
				select {
				case cleanup := <-m.barrier:
					cleanup <- nil
				case <-time.After(3 * time.Second):
					t.Fatal("missing cleanup barrier")
				}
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
		if up {
			if !errors.Is(dst.conflict(t.Context(), &j.record), errRemoteReplace) {
				t.Fatal("unsafe overwrite")
			}
			return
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

func TestUnmarkedLegacyStageCannotResume(t *testing.T) {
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
	// Substitute the destination before the final publication check.
	ctx := &duringRead{Context: t.Context(), n: 1, swap: func() {
		must(t, os.Rename(req.Destination, req.Destination+".old"))
		must(t, os.WriteFile(req.Destination, []byte("substitute"), 0600))
	}}
	if err := dst.commit(ctx, &r, func() error { return nil }, func() error { return nil }); !errors.Is(err, errConflict) || ctx.n != 2 {
		t.Fatal("remote overwrite not refused", err, ctx.n)
	}
	checkFile(t, req.Destination, []byte("substitute"))
	r.Replace = false
	if err := dst.commit(t.Context(), &r, func() error { return nil }, func() error { return nil }); !errors.Is(err, errConflict) {
		t.Fatal("rename displaced existing name", err)
	}
	checkFile(t, req.Destination, []byte("substitute"))
}

func TestLocalMutationDuringDestinationScan(t *testing.T) {
	req := request(t, false, []byte("payload"))
	dst := filesystem{}
	must(t, os.WriteFile(req.Destination, make([]byte, 65536), 0600))
	r := record{Task: Task{Request: req, Size: 7}}
	if !errors.Is(dst.conflict(t.Context(), &r), errConflict) {
		t.Fatal("missing conflict")
	}
	r.Replace = true
	f, err := dst.openPartial(&r)
	must(t, err)
	_, err = f.WriteAt([]byte("payload"), 0)
	must(t, err)
	must(t, f.Close())
	h := sha256.New()
	h.Write([]byte("payload"))
	r.Digest = digest(h)
	ctx := &duringRead{Context: t.Context(), swap: func() { must(t, os.WriteFile(r.Temp, []byte("changed"), 0600)) }}
	must(t, dst.conflict(ctx, &r))
	if dst.commit(t.Context(), &r, func() error { return nil }, func() error { return nil }) == nil {
		t.Fatal("modified payload published")
	}
	checkFile(t, req.Destination, make([]byte, 65536))
}

func TestConflictDoesNotAuthorizeDirectory(t *testing.T) {
	both(t, func(t *testing.T, up bool) {
		dir := t.TempDir()
		m := queue(t, dir, fixture)
		req := request(t, up, []byte("selected"))
		must(t, os.WriteFile(req.Destination, []byte("old"), 0600))
		must(t, m.Enqueue([]Request{req}))
		j := await(t, m, 0, state(Conflict))
		shutdown(t, m)
		must(t, os.Rename(req.Source, req.Source+".old"))
		must(t, os.Mkdir(req.Source, 0700))
		must(t, os.WriteFile(path.Join(req.Source, "unexpected"), []byte("other"), 0600))
		m = queue(t, dir, fixture)
		m.Reconnect(req.Target)
		must(t, m.Action(j.ID, "rename", "other", false))
		failed := await(t, m, 0, state(Failed))
		if failed.Directory || len(m.Snapshot()) != 1 {
			t.Fatal("unexpected recursive transfer")
		}
		if _, err := os.Stat(failed.Destination); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("destination created")
		}
	})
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
	// Reconstruct an M4 upload after Link, before its acknowledgement.
	r.RenameStage = false
	r.Witness = newID()
	must(t, first.Client.Link(r.Temp, path.Join(path.Dir(r.Temp), r.Witness)))
	must(t, first.Client.Link(r.Temp, r.Destination))
	first.Release()
	for _, at := range []int{0, 1} {
		l, err := fixture(t.Context(), req.Target)
		must(t, err)
		ctx := &duringRead{Context: t.Context(), n: at, swap: func() { l.Client.Close() }}
		done, err := (filesystem{l.Client}).recoverCommit(ctx, &r, func() error { return nil })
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
	done, err := (filesystem{lease.Client}).recoverCommit(duringFinal, &r, func() error { return nil })
	lease.Release()
	if done || !errors.Is(err, context.Canceled) || !r.Committing {
		t.Fatal("lease loss discarded intent", err)
	}
	// After payload removal, lose the lease while checking the witness.
	interrupted, err := fixture(t.Context(), req.Target)
	must(t, err)
	cleanup := &duringRead{Context: t.Context(), n: -2, swap: func() { interrupted.Client.Close() }}
	done, err = (filesystem{interrupted.Client}).recoverCommit(cleanup, &r, func() error { return nil })
	interrupted.Release()
	if done || !networkError(err) || !r.Committing {
		t.Fatal("lost cleanup obligation", err)
	}
	if _, err := os.Stat(r.Temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("payload was not removed")
	}
	if _, err := os.Stat(path.Join(path.Dir(r.Temp), r.Witness)); err != nil {
		t.Fatal("expected remaining witness", err)
	}
	last, err := fixture(t.Context(), req.Target)
	must(t, err)
	defer last.Release()
	if done, err := (filesystem{last.Client}).recoverCommit(t.Context(), &r, func() error { return nil }); !done || err != nil {
		t.Fatal("unrecognized publication", err)
	}
	if _, err := os.Stat(path.Dir(r.Temp)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("recovered staging leaked", err)
	}
	checkFile(t, req.Destination, []byte("payload"))
}

func TestLocalMutationDuringFinalDigest(t *testing.T) {
	data := make([]byte, 65536)
	req := request(t, false, data)
	dst := filesystem{}
	must(t, os.WriteFile(req.Destination, []byte("original"), 0600))
	r := record{Task: Task{Request: req, Size: int64(len(data))}}
	if !errors.Is(dst.conflict(t.Context(), &r), errConflict) {
		t.Fatal("missing conflict")
	}
	r.Replace = true
	f, err := dst.openPartial(&r)
	must(t, err)
	_, err = f.WriteAt(data, 0)
	must(t, err)
	defer f.Close()
	h := sha256.New()
	h.Write(data)
	r.Digest = digest(h)
	st, err := f.Stat()
	must(t, err)
	ctx := &duringRead{Context: t.Context(), swap: func() {
		time.Sleep(5 * time.Millisecond)
		_, err := f.WriteAt([]byte("!"), 0)
		must(t, err)
		must(t, os.Chtimes(r.Temp, st.ModTime(), st.ModTime()))
	}}
	if err := dst.commit(ctx, &r, func() error { return nil }, func() error { return nil }); err == nil || ctx.n != 2 {
		t.Fatal("accepted modified first chunk", err)
	}
	checkFile(t, req.Destination, []byte("original"))
}

func TestPublishedCleanupAfterMove(t *testing.T) {
	req := request(t, true, []byte("payload"))
	dir := t.TempDir()
	store := path.Join(dir, "transfers")
	must(t, os.Mkdir(store, 0700))
	j := newJob(req, newID(), "", fingerprint(req.Target))
	m := &Manager{dir: store, acquire: fixture, jobs: []*job{j}, barrier: make(chan chan error)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	j.cancel = cancel
	done := make(chan struct{})
	go func() { defer close(done); m.run(ctx, j, j.record) }()
	for phase := range 2 {
		select {
		case ack := <-m.barrier:
			must(t, m.save())
			if phase == 0 {
				ack <- nil
			} else {
				ack <- net.ErrClosed
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing publication barrier", phase)
		}
	}
	<-done
	shutdownTimer := j.retry
	if shutdownTimer != nil {
		shutdownTimer.Stop()
	}
	saved, err := readManifest(path.Join(store, "tasks.json"))
	must(t, err)
	if len(saved.Records) != 1 || !saved.Records[0].Published {
		t.Fatal("cleanup phase missing")
	}
	temp := saved.Records[0].Temp
	if _, err := os.Lstat(temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rename left payload behind", err)
	}
	checkFile(t, req.Destination, []byte("payload"))
	must(t, os.Rename(req.Destination, req.Destination+".moved"))
	restored := queue(t, dir, fixture)
	restored.Reconnect(req.Target)
	await(t, restored, 0, state(Failed))
	checkFile(t, req.Destination+".moved", []byte("payload"))
	if _, err := os.Stat(req.Destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("republished moved file")
	}
	if _, err := os.Stat(path.Dir(temp)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("private links retained")
	}
}

func TestLegacyPublishedUploadRestart(t *testing.T) {
	dir := t.TempDir()
	data := []byte("legacy")
	req := request(t, true, data)
	must(t, os.WriteFile(req.Destination, data, 0600))
	must(t, os.Chmod(path.Dir(req.Destination), 0755))
	l, err := fixture(t.Context(), req.Target)
	must(t, err)
	st, err := l.Client.Lstat(req.Destination)
	must(t, err)
	l.Release()
	j := newJob(req, newID(), "", fingerprint(req.Target))
	j.Owner, err = identity(st)
	must(t, err)
	h := sha256.New()
	h.Write(data)
	j.State, j.Temp, j.Digest, j.Size, j.Offset, j.Committing = Verifying, Paths(true).partial(req.Destination, newID()), digest(h), st.Size(), st.Size(), true
	store := path.Join(dir, "transfers")
	must(t, os.Mkdir(store, 0700))
	image := &Manager{dir: store, jobs: []*job{j}}
	must(t, image.save())
	j.Published, j.Sealed = true, true
	if image.save() == nil {
		t.Fatal("invalid legacy record accepted")
	}
	for _, name := range []string{"tasks.json", "tasks.json.bak"} {
		snap, err := readManifest(path.Join(store, name))
		must(t, err)
		if len(snap.Records) != 1 || snap.Records[0].Published {
			t.Fatal("legacy checkpoint overwritten")
		}
	}
	m := queue(t, dir, fixture)
	m.Reconnect(req.Target)
	await(t, m, 0, state(Completed))
	shutdown(t, m)
	reopened := queue(t, dir, fixture)
	if len(reopened.Snapshot()) != 0 {
		t.Fatal("completed legacy task still present")
	}
	checkFile(t, req.Destination, data)
}

// Race an editor Save As after the last destination check. An ordinary
// replacing rename would silently discard the other writer's file here.
func TestEditExclusivePublication(t *testing.T) {
	for _, race := range []bool{true, false} {
		t.Run(map[bool]string{true: "collision", false: "lost-ack"}[race], func(t *testing.T) {
			data := []byte("approved edit")
			req := request(t, true, data)
			req.EditOriginal = req.Destination + ".original"
			h := sha256.New()
			h.Write(data)
			req.ExpectedDigest = digest(h)
			l, err := fixture(t.Context(), req.Target)
			must(t, err)
			defer l.Release()
			dst := filesystem{l.Client}
			r := newJob(req, newID(), "", fingerprint(req.Target)).record
			r.Size = int64(len(data))
			f, err := dst.newRemotePartial(&r)
			must(t, err)
			_, err = f.WriteAt(data, 0)
			must(t, err)
			must(t, f.Close())
			r.Digest, r.Offset, r.Committing = req.ExpectedDigest, r.Size, true
			must(t, dst.seal(t.Context(), &r))
			var intent record
			persist := func() error {
				if !r.LinkCommit || !r.valid() {
					t.Fatal("missing durable link state")
				}
				if r.Published {
					return net.ErrClosed
				}
				intent = r
				if race {
					must(t, os.WriteFile(req.Destination, []byte("other"), 0600))
				}
				return nil
			}
			noop := func() error { return nil }
			err = dst.commit(t.Context(), &r, persist, noop)
			if race {
				if !errors.Is(err, errConflict) || r.Committing || r.LinkCommit || r.Published {
					t.Fatal("no conflict", err)
				}
				checkFile(t, req.Destination, []byte("other"))
				checkFile(t, r.Temp, data)
				return
			}
			if !errors.Is(err, net.ErrClosed) || !r.Published || !intent.LinkCommit {
				t.Fatal("missing intent or acknowledgement", err)
			}
			must(t, os.Rename(req.Destination, req.Destination+".moved"))
			if done, err := dst.recoverCommit(t.Context(), &intent, noop); done || !errors.Is(err, errLinkUnconfirmed) {
				t.Fatal("ambiguous link was replayable", err)
			}
			checkFile(t, r.Temp, data)
			if done, err := dst.recoverCommit(t.Context(), &r, noop); done || err == nil {
				t.Fatal("accepted moved destination")
			}
			for _, name := range []string{path.Dir(r.Temp), req.Destination} {
				if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("replayed publication or missed cleanup", err)
				}
			}
			checkFile(t, req.Destination+".moved", data)
		})
	}
}

func TestEditSaveAsAfterRestart(t *testing.T) {
	dir := t.TempDir()
	data := []byte("edit")
	req := request(t, true, data)
	req.EditOriginal = req.Destination + ".original"
	h := sha256.New()
	h.Write(data)
	req.ExpectedDigest = digest(h)
	must(t, os.WriteFile(req.Destination, []byte("other"), 0600))
	m, err := New(dir, fixture)
	must(t, err)
	id, err := m.EnqueueTracked(req)
	must(t, err)
	await(t, m, 0, state(Conflict))
	shutdown(t, m)
	m = queue(t, dir, fixture)
	if m.Action(id, "rename", path.Base(req.EditOriginal), false) == nil {
		t.Fatal("accepted original path after restart")
	}
	must(t, m.Action(id, "rename", "new.txt", false))
	await(t, m, 0, state(Completed))
	checkFile(t, path.Join(path.Dir(req.Destination), "new.txt"), data)
	checkFile(t, req.Destination, []byte("other"))
	if _, err := os.Stat(req.EditOriginal); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote original path", err)
	}
}
