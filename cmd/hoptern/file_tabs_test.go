package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	native "github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/sftptest"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type filePeer struct {
	forwarding atomic.Pointer[mappingPeer]
	profile.Profile
	root             string
	openSSH          atomic.Bool
	meter            atomic.Pointer[fileMeter]
	sessions, shells atomic.Int32
	socket           atomic.Pointer[net.Conn]
}

func loopbackFiles(t *testing.T, dir string) *filePeer {
	t.Helper()
	check := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	pub, key, err := ed25519.GenerateKey(nil)
	check(err)
	client, err := ssh.NewPublicKey(pub)
	check(err)
	block, err := ssh.MarshalPrivateKey(key, "")
	check(err)
	keyPath := filepath.Join(dir, "test-key")
	check(os.WriteFile(keyPath, pem.EncodeToMemory(block), 0600))
	_, host, err := ed25519.GenerateKey(nil)
	check(err)
	signer, err := ssh.NewSignerFromKey(host)
	check(err)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() != "tester" || !bytes.Equal(k.Marshal(), client.Marshal()) {
			return nil, errors.New("rejected")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	check(err)
	check(os.WriteFile(filepath.Join(dir, "known_hosts"), []byte(knownhosts.Line([]string{listener.Addr().String()}, signer.PublicKey())+"\n"), 0600))
	p := &filePeer{root: sftptest.Path(t.TempDir()), Profile: profile.Profile{ID: "files", Name: "Fixture", User: "tester", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Auth: "key", KeyPath: keyPath}}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(15 * time.Second))
				server, channels, requests, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				defer server.Close()
				forwarding := p.forwarding.Load()
				if forwarding != nil {
					forwarding.socket.Store(&conn)
					wg.Go(func() { forwarding.requests(server, requests) })
				} else {
					go ssh.DiscardRequests(requests)
				}
				for c := range channels {
					if forwarding != nil && c.ChannelType() == "direct-tcpip" {
						wg.Go(func() { forwarding.direct(c) })
						continue
					}
					ch, reqs, err := c.Accept()
					if err != nil {
						return
					}
					wg.Go(func() {
						defer ch.Close()
						for r := range reqs {
							switch r.Type {
							case "subsystem":
								var sub struct{ Name string }
								if ssh.Unmarshal(r.Payload, &sub) != nil || sub.Name != "sftp" {
									r.Reply(false, nil)
									return
								}
								if meter := p.meter.Load(); meter != nil {
									ch = &meterChannel{Channel: ch, meter: meter}
								}
								if p.openSSH.Load() {
									cmd := exec.CommandContext(t.Context(), sftptest.OpenSSHServer())
									cmd.Dir = p.root
									cmd.Stdin, cmd.Stdout = ch, ch
									r.Reply(true, nil)
									cmd.Run()
									return
								}
								srv, err := sftptest.New(ch, p.root)
								if err != nil {
									return
								}
								p.socket.Store(&conn)
								p.sessions.Add(1)
								r.Reply(true, nil)
								srv.Serve()
								srv.Close()
								return
							case "shell":
								p.shells.Add(1)
								r.Reply(true, nil)
							default:
								r.Reply(r.Type == "pty-req" || r.Type == "window-change", nil)
							}
						}
					})
				}
			})
		}
	})
	t.Cleanup(func() {
		listener.Close()
		if c := p.socket.Load(); c != nil {
			(*c).Close()
		}
		wg.Wait()
	})
	return p
}

func TestFileTabLifetime(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, w := fixtureWindow(t)
	peer := loopbackFiles(t, a.dir)
	if err := a.initFiles(); err != nil {
		t.Fatal(err)
	}
	a.watchQueue()
	a.data = a.data.With(peer.Profile, false)
	wait := func(ok func() bool) {
		t.Helper()
		for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			w.Frame()
			if ok() {
				return
			}
		}
		t.Fatal("file workspace transition timed out", a.current.Peek().state.Peek())
	}
	a.openFiles(peer.Profile)
	page := a.current.Peek()
	wait(func() bool {
		return page.files.online && page.files.remote.dir == peer.root && page.files.local.dir == home
	})
	if peer.shells.Load() != 0 || peer.sessions.Load() != 1 {
		t.Fatal("file tab opened shell or duplicate channel")
	}
	a.open(peer.Profile, nil)
	term := a.current.Peek()
	wait(func() bool { return term.term != nil })
	child := path.Join(peer.root, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	term.term.Feed([]byte("\x1b]7;file://localhost" + child + "\x07"))
	a.filesFromTerminal(term)
	wait(func() bool { return page.files.remote.ready() && page.files.remote.dir == child })
	term.term.Feed([]byte("\x1b]7;file://localhost" + child + "/missing\x07"))
	a.filesFromTerminal(term)
	wait(func() bool {
		return page.files.remote.ready() && page.files.remote.dir == child && page.files.remote.status.Peek() != ""
	})
	term.term.Feed([]byte("\x1b]7;file://localhost" + peer.root + "\x07"))
	a.filesFromTerminal(term)
	wait(func() bool { return page.files.remote.ready() && page.files.remote.dir == peer.root })
	w.Frame()
	if a.current.Peek() != page || len(a.tabs) != 2 {
		t.Fatal("did not reuse matching file tab")
	}
	a.queue.SetLimit(256 * 1024)
	payload := bytes.Repeat([]byte("fixture"), 50000)
	src := filepath.Join(home, "data")
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatal(err)
	}
	a.enqueueFiles(page, true, []string{src}, peer.root)
	wait(func() bool {
		tasks := a.queue.Snapshot()
		return len(tasks) == 1 && tasks[0].Offset > 0 && tasks[0].Offset < tasks[0].Size
	})
	a.closeTab(term)
	w.Frame()
	a.closeTab(page)
	w.Frame()
	a.openTransfers()
	wait(func() bool { return a.queue.Snapshot()[0].State == transfer.Completed })
	if !a.current.Peek().globalQueue() || len(a.tabs) != 1 {
		t.Fatal("background queue lost")
	}
	got, err := os.ReadFile(path.Join(peer.root, "data"))
	if err != nil || sha256.Sum256(got) != sha256.Sum256(payload) {
		t.Fatal("upload digest mismatch")
	}
	dst := t.TempDir()
	a.openFiles(peer.Profile)
	page = a.current.Peek()
	wait(func() bool { return page.files.online })
	a.enqueueFiles(page, false, []string{path.Join(peer.root, "data")}, dst)
	wait(func() bool {
		tasks := a.queue.Snapshot()
		return len(tasks) == 2 && tasks[1].State == transfer.Completed
	})
	tasks := a.queue.Snapshot()
	if _, ok := downloadDragData(tasks[0]); ok {
		t.Fatal("exported upload")
	}
	a.openTransfers()
	wait(func() bool { return w.HasText("Drag out") })
	box, ok := w.Find("Drag out")
	if !ok {
		t.Fatal("missing drag handle")
	}
	w.Drag(ui.Point{X: box.X + 5, Y: box.Y + 5}, ui.Point{X: box.X + 85, Y: box.Y + 5})
	drag := w.DataDrag()
	if drag == nil || drag.Options.Operations != native.Copy {
		t.Fatal("missing copy-only native drag")
	}
	names, err := drag.Data.Files()
	if err != nil || len(names) != 1 || names[0] != filepath.Join(dst, "data") {
		t.Fatal("invalid native file offer", names, err)
	}
	got, err = os.ReadFile(filepath.Join(dst, "data"))
	if err != nil || sha256.Sum256(got) != sha256.Sum256(payload) {
		t.Fatal("download digest mismatch")
	}
	if err := os.Rename(names[0], names[0]+".moved"); err != nil {
		t.Fatal(err)
	}
	if _, err := drag.Data.Read(native.URIList); err == nil {
		t.Fatal("offered missing path mid-drag")
	}
	w.FinishDataDrag(native.Result{Canceled: true})
	a.closeTab(page)
	w.Frame()
}

func TestServerSideCopy(t *testing.T) {
	if _, err := os.Stat(sftptest.OpenSSHServer()); err != nil {
		t.Skip("needs OpenSSH sftp-server")
	}
	dir := t.TempDir()
	peer := loopbackFiles(t, dir)
	peer.openSSH.Store(true)
	pool := remote.NewFilePool(dir)
	defer pool.Close()
	s, err := pool.Open(t.Context(), destination(profile.Data{}, peer.Profile), remote.Prompts{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	if s.CopyData == nil {
		t.Skip("server lacks copy-data v1")
	}
	src, dst := path.Join(peer.root, "file"), path.Join(peer.root, "copies")
	if err = os.Mkdir(dst, 0700); err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte("payload"), 10000)
	if err = os.WriteFile(src, content, 0600); err != nil {
		t.Fatal(err)
	}
	lease := transfer.Lease(s)
	if runtime.GOOS == "windows" && !privateCopyModes(t, lease, peer.root, src) {
		// Keep the real OpenSSH copy-data channel. Use the Windows fixture
		// for POSIX metadata on the same temporary files.
		lease.Client = browserSFTP(t, peer.root)
	}
	st, err := lease.Client.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	run := func() error {
		return copyRemoteFiles(t.Context(), lease, peer.root, dst, []fileEntry{{st, src}})
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(run(), os.ErrExist) {
		t.Fatal("expected conflict")
	}
	got, err := os.ReadFile(filepath.Join(dst, "file"))
	if err != nil || !bytes.Equal(content, got) {
		t.Fatal("bad server copy")
	}
	listing, err := os.ReadDir(dst)
	if err != nil || len(listing) != 1 {
		t.Fatal("staged copy leaked")
	}
}

// Some Windows OpenSSH builds advertise copy-data but cannot represent
// private POSIX modes on NTFS. Probe independently of the copy under test.
func privateCopyModes(t *testing.T, lease transfer.Lease, dir, src string) bool {
	t.Helper()
	dst := path.Join(dir, "mode-probe")
	c := lease.Client
	if err := c.Mkdir(dst); err != nil {
		t.Fatal(err)
	}
	if err := c.Chmod(dst, 0700); err != nil {
		t.Fatal(err)
	}
	info, err := c.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() == 0700 {
		return true
	}
	t.Logf("native directory mode after chmod 0700: %04o", info.Mode().Perm())
	st, err := c.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	lease.CopyData = func(string, string, int64) error {
		t.Fatal("copy-data started without private staging")
		return nil
	}
	err = copyRemoteFiles(t.Context(), lease, dir, dst, []fileEntry{{st, src}})
	if err == nil || err.Error() != "server copy staging is not private" {
		t.Fatalf("expected refusal of non-private staging, got %v", err)
	}
	if _, err := os.Lstat(path.Join(dst, st.Name())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination after refused copy: %v", err)
	}
	return false
}

func TestDisconnectFileTasks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a, w := fixtureWindow(t)
	peer := loopbackFiles(t, a.dir)
	a.data = a.data.With(peer.Profile, false)
	if err := a.initFiles(); err != nil {
		t.Fatal(err)
	}
	a.watchQueue()
	a.openFiles(peer.Profile)
	page := a.current.Peek()
	wait := func(ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			w.Frame()
			if ok() {
				return
			}
		}
		t.Fatal("timeout", page.state.Peek())
	}
	wait(func() bool { return page.files.online && page.files.remote.dir == peer.root })
	a.queue.SetLimit(256 * 1024)
	var sources []string
	for _, name := range []string{"first", "second"} {
		src := filepath.Join(home, name)
		if err := os.WriteFile(src, make([]byte, 512*1024), 0600); err != nil {
			t.Fatal(err)
		}
		sources = append(sources, src)
	}
	a.enqueueFiles(page, true, sources, peer.root)
	wait(func() bool {
		j := a.queue.Snapshot()
		return len(j) == 2 && j[0].Offset > 0 && j[1].Offset > 0
	})
	first := a.queue.Snapshot()[0]
	if err := a.queue.Action(first.ID, "pause", "", false); err != nil {
		t.Fatal(err)
	}
	a.closeTab(page)
	w.Frame()
	a.requestDisconnect(peer.Profile)
	w.Frame()
	if err := w.Click("Disconnect"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	before := peer.sessions.Load()
	for end := time.Now().Add(2200 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		w.Frame()
	}
	jobs := a.queue.Snapshot()
	if jobs[0].State != transfer.Paused || jobs[1].State != transfer.Disconnected || before != peer.sessions.Load() {
		t.Fatalf("disconnect barrier: %s, %s, %d → %d", jobs[0].State, jobs[1].State, before, peer.sessions.Load())
	}
	a.queue.SetLimit(0)
	a.openFiles(peer.Profile)
	page = a.current.Peek()
	wait(func() bool { return a.queue.Snapshot()[1].State == transfer.Completed })
	if a.queue.Snapshot()[0].State != transfer.Paused {
		t.Fatal("manual pause lost on reconnect")
	}
	if err := a.resumeTask(first.ID, "resume", false); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return a.queue.Snapshot()[0].State == transfer.Completed })
	a.closeTab(page)
	w.Frame()
}

func TestQueueCleanupDialog(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(map[bool]string{false: "keep", true: "remove"}[remove], func(t *testing.T) {
			a, w := fixtureWindow(t)
			peer := loopbackFiles(t, a.dir)
			a.data = a.data.With(peer.Profile, false)
			if err := a.initFiles(); err != nil {
				t.Fatal(err)
			}
			a.watchQueue()
			a.queue.SetLimit(64 * 1024)
			source := filepath.Join(t.TempDir(), "item")
			if err := os.WriteFile(source, make([]byte, 256<<10), 0600); err != nil {
				t.Fatal(err)
			}
			req := transfer.Request{Target: destination(a.data, peer.Profile), Source: source, Destination: path.Join(peer.root, "item"), Upload: true}
			if err := a.queue.Enqueue([]transfer.Request{req}); err != nil {
				t.Fatal(err)
			}
			wait := func(cond func(transfer.Task) bool) transfer.Task {
				for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
					w.Frame()
					task := a.queue.Snapshot()[0]
					if cond(task) {
						return task
					}
				}
				t.Fatal("cleanup timed out", a.queue.Snapshot()[0].Reason)
				return transfer.Task{}
			}
			j := wait(func(task transfer.Task) bool { return task.CanClean })
			a.queuePerform([]string{j.ID}, "cancel", false)
			w.Frame()
			w.Frame()
			if remove {
				if err := w.Click("Remove this transfer’s temporary files after verification"); err != nil {
					t.Fatal(err)
				}
				w.Frame()
			}
			if err := w.Click("Cancel transfer"); err != nil {
				t.Fatal(err)
			}
			j = wait(func(task transfer.Task) bool {
				return task.State == transfer.Canceled && task.Reason != transfer.CancelChecking
			})
			items, err := os.ReadDir(peer.root)
			if err != nil || remove != (len(items) == 0) || remove != (j.Reason == transfer.CancelRemoved) {
				t.Fatal(j.Reason, len(items), err)
			}
			if _, err = os.Stat(req.Destination); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("published after cancel")
			}
			for _, phase := range []transfer.Phase{transfer.CheckSource, transfer.CheckStage, transfer.CheckPublished, transfer.CheckCleanup} {
				if a.queueStatus(transfer.Task{State: transfer.Verifying, Phase: phase}) == "Verifying" {
					t.Fatal("missing phase", phase)
				}
			}
		})
	}
}
