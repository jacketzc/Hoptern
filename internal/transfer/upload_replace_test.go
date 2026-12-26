package transfer

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/pkg/sftp"
)

// Keep one filesystem across independent loopback connections. Intercept the
// actual extension request so the client never receives the lost STATUS.
type replacementServer struct {
	sftp.Handlers
	modes  sync.Map
	calls  atomic.Int32
	fault  atomic.Pointer[string]
	before func()
	chmod  func(string)
}

type replacementConn struct {
	*replacementServer
	net.Conn
}

func (s *replacementServer) inject(fault string) { s.fault.Store(&fault) }
func (s *replacementServer) fail(fault string) bool {
	p := s.fault.Load()
	return p != nil && *p == fault && s.fault.CompareAndSwap(p, nil)
}

func (s *replacementServer) acquire(ctx context.Context, target remote.Target) (Lease, error) {
	return s.connect(nil)
}

func (s *replacementServer) connect(filter func(io.Reader) io.Reader) (Lease, error) {
	a, b := net.Pipe()
	h := s.Handlers
	h.FileCmd = &replacementConn{s, a}
	h.FileList = s
	srv := sftp.NewRequestServer(a, h)
	done := make(chan struct{})
	go func() { defer close(done); defer srv.Close(); _ = srv.Serve() }()
	var responses io.Reader = b
	if filter != nil {
		responses = filter(b)
	}
	c, err := sftp.NewClientPipe(responses, b)
	if err != nil {
		b.Close()
		return Lease{}, err
	}
	return Lease{Client: c, HostKey: "test", Done: done, Release: func() { c.Close(); <-done }}, nil
}

func (s *replacementConn) PosixRename(r *sftp.Request) error {
	s.calls.Add(1)
	if s.before != nil {
		s.before()
	}
	if s.fail("reject") {
		return sftp.ErrSSHFxPermissionDenied
	}
	if s.fail("failure") {
		return sftp.ErrSSHFxFailure
	}
	if s.fail("disconnect") {
		s.Close()
		return net.ErrClosed
	}
	err := s.FileCmd.(sftp.PosixRenameFileCmder).PosixRename(r)
	if err == nil {
		mode, _ := s.modes.LoadAndDelete(r.Filepath)
		s.modes.Store(r.Target, mode)
		if s.fail("lost") {
			s.Close()
		}
	}
	return err
}

func (s *replacementConn) Filecmd(r *sftp.Request) error {
	if r.Method == "Setstat" && r.AttrFlags().Permissions {
		mode := r.Attributes().FileMode().Perm()
		if mode == 0751 && s.fail("chmod") {
			return sftp.ErrSSHFxPermissionDenied
		}
		s.modes.Store(r.Filepath, mode)
		if mode == 0751 && s.chmod != nil {
			s.chmod(r.Filepath)
		}
		return nil
	}
	if r.Method == "Rmdir" && s.fail("cleanup") {
		return os.ErrPermission
	}
	err := s.FileCmd.Filecmd(r)
	if err == nil && r.Method == "Rename" {
		if mode, ok := s.modes.LoadAndDelete(r.Filepath); ok {
			s.modes.Store(r.Target, mode)
		}
	}
	return err
}

type replacementInfo struct {
	os.FileInfo
	mode os.FileMode
}

func (i replacementInfo) Mode() os.FileMode { return i.FileInfo.Mode().Type() | i.mode }
func (i replacementInfo) ListAt(dst []os.FileInfo, offset int64) (int, error) {
	if offset != 0 {
		return 0, io.EOF
	}
	dst[0] = i
	return 1, io.EOF
}
func (s *replacementServer) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	l, err := s.FileList.(sftp.LstatFileLister).Lstat(r)
	return s.withMode(r, l, err)
}
func (s *replacementServer) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	l, err := s.FileList.Filelist(r)
	if r.Method == "List" {
		return l, err
	}
	return s.withMode(r, l, err)
}
func (s *replacementServer) withMode(r *sftp.Request, l sftp.ListerAt, err error) (sftp.ListerAt, error) {
	mode, ok := s.modes.Load(r.Filepath)
	if err != nil || !ok {
		return l, err
	}
	var one [1]os.FileInfo
	if n, e := l.ListAt(one[:], 0); n != 1 {
		return nil, e
	}
	return replacementInfo{one[0], mode.(os.FileMode)}, nil
}

func replacementFixture(t *testing.T) (*replacementServer, Request, *sftp.Client) {
	t.Helper()
	s := &replacementServer{Handlers: sftp.InMemHandler()}
	r := request(t, true, []byte("payload"))
	r.Destination = "/item"
	l, err := s.acquire(t.Context(), r.Target)
	must(t, err)
	t.Cleanup(l.Release)
	putReplacement(t, l.Client, r.Destination, "original")
	s.modes.Store(r.Destination, os.FileMode(0751)|os.ModeSetuid|os.ModeSetgid|os.ModeSticky)
	return s, r, l.Client
}

func putReplacement(t *testing.T, c *sftp.Client, name, data string) {
	t.Helper()
	f, err := c.Create(name)
	must(t, err)
	_, err = f.Write([]byte(data))
	must(t, err)
	must(t, f.Close())
}
func checkReplacement(t *testing.T, c *sftp.Client, name, data string) {
	t.Helper()
	f, err := c.Open(name)
	must(t, err)
	got, err := io.ReadAll(f)
	must(t, err)
	must(t, f.Close())
	if string(got) != data {
		t.Fatal("unexpected remote contents")
	}
}

func reviewReplacement(t *testing.T, m *Manager, j Task) Task {
	t.Helper()
	ch, err := m.ReviewUpload(j.ID)
	must(t, err)
	select {
	case reviewed := <-ch:
		if reviewed.ReviewID == "" {
			t.Fatal("review failed", reviewed.State, reviewed.Reason)
		}
		return reviewed
	case <-time.After(5 * time.Second):
		t.Fatal("review timed out")
	}
	return Task{}
}

func approveReplacement(t *testing.T, m *Manager, j Task, batch bool) {
	t.Helper()
	reviewed := reviewReplacement(t, m, j)
	must(t, m.Action(j.ID, "overwrite", reviewed.ReviewID, batch))
}

func TestUploadReplacementRecovery(t *testing.T) {
	for _, fault := range []string{"lost", "disconnect", "cleanup", "reject", "failure", "ambiguous"} {
		t.Run(fault, func(t *testing.T) {
			s, r, c := replacementFixture(t)
			dir := t.TempDir()
			m := queue(t, dir, s.acquire)
			s.before = func() {
				for _, name := range []string{"tasks.json", "tasks.json.bak"} {
					d, err := readManifest(filepath.Join(m.dir, name))
					if err != nil || len(d.Records) != 1 || d.Records[0].Replacement == nil || !d.Records[0].Replacement.Attempted || d.Records[0].Policy != "" || d.Records[0].Replace {
						t.Error("missing durable intent or persisted permission", err)
					}
				}
			}
			if fault == "ambiguous" {
				s.inject("lost")
			} else {
				s.inject(fault)
			}
			must(t, m.Enqueue([]Request{r}))
			approveReplacement(t, m, await(t, m, 0, state(Conflict)), true)
			j := await(t, m, 0, func(j Task) bool {
				return j.State == Failed || j.State == Waiting && j.InCommit || j.State == Disconnected
			})
			shutdown(t, m)
			if s.calls.Load() != 1 {
				t.Fatal("replacement requests", s.calls.Load(), j.Reason)
			}
			switch fault {
			case "cleanup":
				if !j.ReplacementDone || j.State != Failed {
					t.Fatal("cleanup failure not differentiated", j.State, j.Reason)
				}
			case "reject", "failure":
				if j.ReplacementPending || j.State != Failed {
					t.Fatal("server rejection not differentiated")
				}
				if (j.Reason == UploadDenied) != (fault == "reject") {
					t.Fatal("only a definite permission refusal should offer another folder", j.Reason)
				}
			default:
				if !j.ReplacementPending {
					t.Fatal("lost intent on disconnect")
				}
			}
			if fault == "ambiguous" {
				putReplacement(t, c, r.Destination, "changed")
			}
			if fault == "lost" || fault == "cleanup" {
				must(t, os.Remove(r.Source))
			}
			restored := queue(t, dir, s.acquire)
			restored.Reconnect(r.Target)
			if j.State == Failed {
				must(t, restored.Action(j.ID, "retry", "", false))
			}
			switch fault {
			case "disconnect", "reject", "failure":
				j = await(t, restored, 0, state(Conflict))
				checkReplacement(t, c, r.Destination, "original")
				if s.calls.Load() != 1 || j.InCommit {
					t.Fatal("replayed or locked")
				}
				approveReplacement(t, restored, j, false)
				await(t, restored, 0, state(Completed))
				if s.calls.Load() != 2 {
					t.Fatal("missing confirmed retry")
				}
			case "ambiguous":
				j = await(t, restored, 0, state(Failed))
				if !j.InCommit || restored.Action(j.ID, "cancel", "", false) == nil || s.calls.Load() != 1 {
					t.Fatal("lost pending evidence")
				}
				checkReplacement(t, c, r.Destination, "changed")
				return
			default:
				j = await(t, restored, 0, state(Completed))
				if s.calls.Load() != 1 || j.FirstWriteOffset != -1 {
					t.Fatal("replayed publication")
				}
			}
			checkReplacement(t, c, r.Destination, "payload")
			st, err := c.Lstat(r.Destination)
			must(t, err)
			if st.Mode() != 0751 {
				t.Fatalf("wrong permissions %v", st.Mode())
			}
			entries, err := c.ReadDir("/")
			must(t, err)
			if len(entries) != 1 {
				t.Fatal("leaked staging")
			}
			t.Logf("POSIX requests=%d, final mode=%o, stage removed", s.calls.Load(), st.Mode())
		})
	}
}

func TestUploadReplacementChanges(t *testing.T) {
	for _, what := range []string{"permissions", "digest", "symlink", "missing", "chmod", "staging", "source", "late source"} {
		t.Run(what, func(t *testing.T) {
			s, r, c := replacementFixture(t)
			m := queue(t, t.TempDir(), s.acquire)
			at := make(chan string, 1)
			proceed := make(chan struct{})
			release := sync.OnceFunc(func() { close(proceed) })
			defer release()
			s.chmod = func(name string) { at <- name; <-proceed }
			must(t, m.Enqueue([]Request{r}))
			j := await(t, m, 0, state(Conflict))
			if !j.CanOverwrite || m.Action(j.ID, "overwrite", "", true) == nil {
				t.Fatal("expected two separate actions")
			}
			checked := reviewReplacement(t, m, j)
			if what == "source" {
				must(t, os.WriteFile(r.Source, []byte("changed"), 0600))
				must(t, os.Chtimes(r.Source, j.Modified, j.Modified))
			}
			if what == "chmod" {
				s.inject("chmod")
			}
			must(t, m.Action(j.ID, "overwrite", checked.ReviewID, true))
			want, contents := Conflict, "original"
			switch what {
			case "source":
			case "chmod":
				want = Failed
			default:
				var temp string
				select {
				case temp = <-at:
				case <-time.After(6 * time.Second):
					t.Fatal("did not reach permission change")
				}
				switch what {
				case "permissions":
					s.modes.Store(r.Destination, os.FileMode(0640))
				case "late source":
					must(t, os.WriteFile(r.Source, []byte("changed"), 0600))
					must(t, os.Chtimes(r.Source, j.Modified, j.Modified))
				case "digest":
					contents = "modified"
					putReplacement(t, c, r.Destination, contents)
					st, err := c.Lstat(r.Destination)
					must(t, err)
					if !st.ModTime().Equal(checked.ExistingModified) || st.Size() != checked.ExistingSize {
						t.Fatal("fixture changed metadata")
					}
				case "symlink":
					must(t, c.Rename(r.Destination, "/other"))
					must(t, c.Symlink("/other", r.Destination))
				case "missing":
					must(t, c.Remove(r.Destination))
					want, contents = Completed, "payload"
				case "staging":
					putReplacement(t, c, temp, "changed")
					want = Failed
				}
				release()
			}
			got := await(t, m, 0, state(want))
			if what == "chmod" && got.Reason != UploadDenied {
				t.Fatal("staging permission refusal did not offer another folder", got.Reason)
			}
			if what == "symlink" && got.CanOverwrite {
				t.Fatal("symlink eligible")
			}
			if s.calls.Load() != 0 || m.Action(j.ID, "overwrite", checked.ReviewID, false) == nil {
				t.Fatal("stale approval used")
			}
			checkReplacement(t, c, r.Destination, contents)
		})
	}
}

func TestUploadBatchScope(t *testing.T) {
	s, r, c := replacementFixture(t)
	later := r
	later.Source, later.SourceDir, later.Destination = t.TempDir(), true, "/folder"
	must(t, os.WriteFile(filepath.Join(later.Source, "child"), []byte("nested"), 0600))
	must(t, c.Mkdir("/folder"))
	putReplacement(t, c, "/folder/child", "old")
	other := func(dest string) Request {
		x := r
		x.Destination = dest
		putReplacement(t, c, dest, "old")
		return x
	}
	diff := other("/route")
	diff.Target.Jump.ID = "via"
	diff.JumpKey = "jump"
	entered := make(chan struct{})
	scan := make(chan struct{})
	var calls atomic.Int32
	m := queue(t, t.TempDir(), func(ctx context.Context, target remote.Target) (Lease, error) {
		if calls.Add(1) == 2 {
			close(entered)
			select {
			case <-scan:
			case <-ctx.Done():
				return Lease{}, ctx.Err()
			}
		}
		l, err := s.acquire(ctx, target)
		if target.Jump.ID != "" {
			l.JumpKey = "jump"
		}
		return l, err
	})
	m.SetConcurrency(1, 1)
	must(t, m.Enqueue([]Request{r, later, other("/same"), diff}))
	must(t, m.Enqueue([]Request{other("/different")}))
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("directory did not start")
	}
	m.SetConcurrency(2, 2)
	j := await(t, m, 0, state(Conflict))
	await(t, m, 2, state(Conflict))
	await(t, m, 3, state(Conflict))
	await(t, m, 4, state(Conflict))
	approveReplacement(t, m, j, true)
	await(t, m, 0, state(Completed))
	close(scan)
	await(t, m, 1, state(Completed))
	await(t, m, 2, state(Completed))
	for _, i := range []int{3, 4} {
		if m.Snapshot()[i].State != Conflict {
			t.Fatal("crossed batch or route")
		}
	}
	checkReplacement(t, c, "/folder/child", "nested")
	checkReplacement(t, c, "/same", "payload")
	checkReplacement(t, c, "/route", "old")
	checkReplacement(t, c, "/different", "old")
	if s.calls.Load() != 3 {
		t.Fatal("unexpected replacements", s.calls.Load())
	}
}

func TestUploadGrantRevocation(t *testing.T) {
	for _, why := range []string{"restart", "disconnect", "cancel", "route", "host key", "jump key"} {
		t.Run(why, func(t *testing.T) {
			s, r, c := replacementFixture(t)
			dir := t.TempDir()
			r.Target.Jump.ID = "via"
			r.JumpKey = "gateway"
			var different atomic.Bool
			acquire := func(ctx context.Context, target remote.Target) (Lease, error) {
				l, err := s.acquire(ctx, target)
				l.JumpKey = "gateway"
				if different.Load() {
					if why == "host key" {
						l.HostKey = "changed"
					} else {
						l.JumpKey = "changed"
					}
				}
				return l, err
			}
			m := queue(t, dir, acquire)
			other := r
			other.Destination = "/another"
			putReplacement(t, c, other.Destination, "old")
			must(t, m.Enqueue([]Request{r, other}))
			j := await(t, m, 0, state(Conflict))
			second := await(t, m, 1, state(Conflict))
			checked := reviewReplacement(t, m, j)
			m.SetLimit(5)
			if why == "host key" || why == "jump key" {
				different.Store(true)
			}
			must(t, m.Action(j.ID, "overwrite", checked.ReviewID, true))
			if different.Load() {
				await(t, m, 0, state(Failed))
				await(t, m, 1, state(Failed))
				different.Store(false)
				must(t, m.Action(j.ID, "retry", "", true))
			} else {
				await(t, m, 0, mid)
				await(t, m, 1, mid)
				switch why {
				case "restart":
					shutdown(t, m)
					m = queue(t, dir, acquire)
				case "disconnect":
					m.Disconnect(r.Target.ID)
				case "cancel":
					must(t, m.Action(j.ID, "cancel", "", false))
				case "route":
					changed := r.Target
					changed.Jump.User = "changed"
					m.Reconnect(changed)
				}
				m.SetLimit(0)
				m.Reconnect(r.Target)
			}
			if why != "cancel" {
				await(t, m, 0, state(Conflict))
			}
			await(t, m, 1, state(Conflict))
			if s.calls.Load() != 0 || m.Action(j.ID, "overwrite", checked.ReviewID, true) == nil {
				t.Fatal("approval outlived", why)
			}
			checkReplacement(t, c, r.Destination, "original")
			checkReplacement(t, c, second.Destination, "old")
		})
	}
}

func TestUploadIneligible(t *testing.T) {
	s, r, c := replacementFixture(t)
	m := queue(t, t.TempDir(), s.acquire)
	edit := r
	edit.ExpectedDigest = fingerprint("editor")
	folder := r
	folder.SourceDir, folder.Source, folder.Destination = true, t.TempDir(), "/file"
	putReplacement(t, c, folder.Destination, "old")
	dir := r
	dir.Destination = "/dir"
	must(t, c.Mkdir(dir.Destination))
	must(t, m.Enqueue([]Request{r, r, dir, folder}))
	must(t, m.Enqueue([]Request{edit}))
	for i := range 5 {
		j := await(t, m, i, state(Conflict))
		if j.CanOverwrite || j.UploadUnavailable || i < 2 && !j.NameConflict {
			t.Fatal("invalid overwrite candidate", i)
		}
		if _, err := m.ReviewUpload(j.ID); err == nil {
			t.Fatal("reviewed ineligible upload", i)
		}
	}
	if s.calls.Load() != 0 {
		t.Fatal("unexpected replacement")
	}
}

func TestUploadCheckpointIsNotConsent(t *testing.T) {
	s, r, c := replacementFixture(t)
	dir := t.TempDir()
	m := queue(t, dir, s.acquire)
	must(t, m.Enqueue([]Request{r}))
	j := await(t, m, 0, state(Conflict))
	first := reviewReplacement(t, m, j)
	m.DismissUploadReview(j.ID, first.ReviewID)
	if m.Action(j.ID, "overwrite", first.ReviewID, true) == nil {
		t.Fatal("dismissed review accepted")
	}
	next := reviewReplacement(t, m, j)
	shutdown(t, m)
	// Model a v1 record with a persisted generic policy. Even an
	// explicit replacement flag cannot stand in for a live review.
	m.jobs[0].Policy = "overwrite"
	m.jobs[0].Replace = true
	m.jobs[0].State = Queued
	m.jobs[0].CanOverwrite = false
	m.jobs[0].ReviewRequired = false
	must(t, m.save())
	restored := queue(t, dir, s.acquire)
	restored.Reconnect(r.Target)
	got := await(t, restored, 0, state(Conflict))
	if !got.CanOverwrite || restored.Action(j.ID, "overwrite", next.ReviewID, true) == nil || s.calls.Load() != 0 {
		t.Fatal("restored authority")
	}
	checkReplacement(t, c, r.Destination, "original")
}
