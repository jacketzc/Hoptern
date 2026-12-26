package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"golang.org/x/crypto/ssh"
)

const loopIP = "127.0.0.1"

type mappingPeer struct {
	delay                   string
	waiting, resume         chan struct{}
	target                  int
	socket                  atomic.Pointer[net.Conn]
	canceled, binds, probes atomic.Int32
}
type tcpRequest struct {
	Host string
	Port uint32
}
type tcpChannel struct {
	Host   string
	Port   uint32
	Origin string
	From   uint32
}

func relayMapping(ch ssh.Channel, req <-chan *ssh.Request, c net.Conn) {
	defer ch.Close()
	defer c.Close()
	go ssh.DiscardRequests(req)
	go func() { io.Copy(ch, c); ch.Close() }()
	io.Copy(c, ch)
}

func (p *mappingPeer) direct(c ssh.NewChannel) {
	var msg tcpChannel
	if ssh.Unmarshal(c.ExtraData(), &msg) != nil || int(msg.Port) != p.target || msg.Host != loopIP && msg.Host != "fixture.invalid" {
		c.Reject(ssh.Prohibited, "test target only")
		return
	}
	conn, err := net.Dial("tcp", net.JoinHostPort(loopIP, strconv.Itoa(p.target)))
	if err != nil {
		c.Reject(ssh.ConnectionFailed, "unavailable")
		return
	}
	ch, r, err := c.Accept()
	if err != nil {
		conn.Close()
		return
	}
	relayMapping(ch, r, conn)
}
func (p *mappingPeer) requests(server *ssh.ServerConn, requests <-chan *ssh.Request) {
	var listener net.Listener
	defer func() {
		if listener != nil {
			listener.Close()
		}
	}()
	for req := range requests {
		if req.Type == "keepalive@openssh.com" {
			p.probes.Add(1)
			req.Reply(false, nil)
			continue
		}
		if req.Type == "tcpip-forward" {
			p.binds.Add(1)
		}
		var msg tcpRequest
		if ssh.Unmarshal(req.Payload, &msg) != nil || msg.Host != loopIP || msg.Port < 1024 || msg.Port > 65535 {
			req.Reply(false, nil)
			continue
		}
		addr := net.JoinHostPort(loopIP, strconv.Itoa(int(msg.Port)))
		if req.Type == p.delay {
			select {
			case p.waiting <- struct{}{}:
			default:
			}
			<-p.resume
		}
		switch {
		case req.Type == "tcpip-forward" && listener == nil:
			l, err := net.Listen("tcp4", addr)
			if err != nil {
				req.Reply(false, nil)
				continue
			}
			listener = l
			req.Reply(true, nil)
			go func() {
				for {
					c, err := l.Accept()
					if err != nil {
						return
					}
					payload := tcpChannel{loopIP, msg.Port, loopIP, uint32(c.RemoteAddr().(*net.TCPAddr).Port)}
					ch, r, err := server.OpenChannel("forwarded-tcpip", ssh.Marshal(payload))
					if err != nil {
						c.Close()
						return
					}
					go relayMapping(ch, r, c)
				}
			}()
		case req.Type == "cancel-tcpip-forward" && listener != nil && listener.Addr().String() == addr:
			listener.Close()
			listener = nil
			p.canceled.Add(1)
			req.Reply(true, nil)
		default:
			req.Reply(false, nil)
		}
	}
}

func loopListener(t *testing.T) net.Listener {
	t.Helper()
	l, e := net.Listen("tcp4", loopIP+":0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { l.Close() })
	return l
}
func freePort(t *testing.T) int {
	l := loopListener(t)
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
func mappingWait(t *testing.T, w *ui.Tester, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		w.Frame()
		if ok() {
			return
		}
	}
	t.Fatal("mapping transition timed out")
}
func roundTripMapping(t *testing.T, c net.Conn) {
	t.Helper()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, e := c.Write([]byte("ping")); e != nil {
		t.Fatal(e)
	}
	var b [4]byte
	if _, e := io.ReadFull(c, b[:]); e != nil || string(b[:]) != "ping" {
		t.Fatal("echo", e)
	}
}
func assertReleased(t *testing.T, c net.Conn, addr string) {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Fatal("stream not closed", err)
	}
	l, e := net.Listen("tcp4", addr)
	if e != nil {
		t.Fatal(e)
	}
	l.Close()
}
func TestMappingLifecycle(t *testing.T) {
	for _, kind := range []string{profile.Local, profile.Remote, profile.SOCKS} {
		t.Run(kind, func(t *testing.T) {
			a, w := fixtureWindow(t)
			p := loopbackFiles(t, a.dir)
			t.Cleanup(a.ssh.Close)
			service := loopListener(t)
			go func() {
				for {
					c, e := service.Accept()
					if e != nil {
						return
					}
					go func() { defer c.Close(); io.Copy(c, c) }()
				}
			}()
			peer := &mappingPeer{target: service.Addr().(*net.TCPAddr).Port}
			p.forwarding.Store(peer)
			a.data = a.data.With(p.Profile, false)
			r := profile.Mapping{ID: "r", ProfileID: p.ID, Name: "Test", Kind: kind, ListenIP: loopIP, Port: freePort(t), Host: loopIP, TargetPort: peer.target}
			if kind == profile.SOCKS {
				r.Host = ""
				r.TargetPort = 0
			}
			a.openMappings(p.ID)
			a.storeMapping(r, false)
			a.startMapping(r)
			run := a.runs[r.ID]
			mappingWait(t, w, func() bool { return run.live.Listening.Load() })
			dial := func() net.Conn {
				c, err := net.DialTimeout("tcp", r.Listen(), time.Second)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { c.Close() })
				if kind == profile.SOCKS {
					c.SetDeadline(time.Now().Add(time.Second))
					b := append([]byte{5, 1, 0, 5, 1, 0, 3, 15}, "fixture.invalid"...)
					c.Write(append(b, byte(peer.target>>8), byte(peer.target)))
					reply := make([]byte, 12)
					if _, err := io.ReadFull(c, reply); err != nil || !bytes.Equal(reply[:4], []byte{5, 0, 5, 0}) {
						t.Fatal("SOCKS handshake", err)
					}
				}
				roundTripMapping(t, c)
				return c
			}
			c := dial()
			a.storeMapping(r, true)
			a.closeTab(a.current.Peek())
			w.Frame()
			roundTripMapping(t, c)
			mappingWait(t, w, func() bool {
				return run.live.Up.Load() == 8 && run.live.Down.Load() == 8 && run.live.Active.Load() == 1
			})
			if a.runs[r.ID] != run || len(a.data.Mappings) != 1 || len(a.temporaryRules) > 0 {
				t.Fatal("save changed instance")
			}
			a.stopMapping(r.ID)
			mappingWait(t, w, func() bool { return !run.running() })
			assertReleased(t, c, r.Listen())
			a.startMapping(r)
			run = a.runs[r.ID]
			mappingWait(t, w, func() bool { return run.live.Listening.Load() })
			c = dial()
			a.disconnect(p.ID)
			w.Frame()
			if err := w.Click("Disconnect"); err != nil {
				t.Fatal(err)
			}
			mappingWait(t, w, func() bool { return !run.running() })
			assertReleased(t, c, r.Listen())
			if kind == profile.Remote && peer.canceled.Load() != 2 {
				t.Fatal("remote listener not canceled")
			}
			if len(a.data.Mappings) != 1 {
				t.Fatal("disconnect lost mapping")
			}
		})
	}
}

func TestMappingTriggers(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified terminal library")
	}
	t.Setenv("HOME", t.TempDir())
	a, w := fixtureWindow(t)
	p := loopbackFiles(t, a.dir)
	t.Cleanup(a.ssh.Close)
	peer := &mappingPeer{}
	p.forwarding.Store(peer)
	a.data = a.data.With(p.Profile, false)
	if e := a.initFiles(); e != nil {
		t.Fatal(e)
	}
	r := profile.Mapping{ID: "auto", ProfileID: p.ID, Name: "Test", Kind: profile.Local, ListenIP: loopIP, Port: freePort(t), Host: loopIP, TargetPort: 1, OnConnect: true}
	a.storeMapping(r, true)
	a.autoMappings("")
	a.openFiles(p.Profile)
	page := a.current.Peek()
	mappingWait(t, w, func() bool { return page.files.online })
	a.queue.Reconnect(page.actual)
	a.editor(p.Profile)
	w.Frame()
	jumpClick(t, w, "Test")
	mappingWait(t, w, func() bool { return a.testing == nil && w.HasText("Connection test succeeded") })
	jumpClick(t, w, "Cancel")
	if len(a.runs) != 0 {
		t.Fatal("non-interactive auto-start")
	}
	a.open(p.Profile, nil)
	term := a.current.Peek()
	mappingWait(t, w, func() bool { return a.runs[r.ID].running() && a.runs[r.ID].live.Listening.Load() })
	run := a.runs[r.ID]
	if term.generation != run.live.Generation {
		t.Fatal("not sharing interactive SSH")
	}
	a.closeTab(term)
	a.closeTab(page)
	w.Frame()
	c, e := net.Dial("tcp", r.Listen())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	mappingWait(t, w, run.live.TargetFailed.Load)
	if !run.live.Listening.Load() {
		t.Fatal("target failure stopped listener")
	}
	(*peer.socket.Load()).Close()
	mappingWait(t, w, func() bool { return !run.running() })
	busy := loopListener(t)
	r.Port = busy.Addr().(*net.TCPAddr).Port
	r.OnLaunch = true
	a.storeMapping(r, true)
	a.autoMappings("")
	mappingWait(t, w, func() bool { return !a.runs[r.ID].running() })
	if !errors.Is(a.runs[r.ID].err, addressInUse) {
		t.Fatal("expected port conflict", a.runs[r.ID].err)
	}
}

func TestMappingEditorRestart(t *testing.T) {
	a, w := fixtureWindow(t)
	p := loopbackFiles(t, a.dir)
	a.data = a.data.With(p.Profile, false)
	a.openMappings(p.ID)
	w.Frame()
	if e := w.Click("New mapping"); e != nil {
		t.Fatal(e)
	}
	w.Frame()
	w.Type("Example")
	for _, label := range []string{"Listen port", "Target port"} {
		if e := w.Focus(label); e != nil {
			t.Fatal(e)
		}
		w.Type("12345")
	}
	w.Frame()
	if e := w.Click("Save only"); e != nil {
		t.Fatal(e)
	}
	w.Frame()
	if len(a.data.Mappings) != 1 || len(a.runs) != 0 {
		t.Fatal("save only", w.Texts())
	}
	r := a.data.Mappings[0]
	if r.Name != "Example" || r.ListenIP != loopIP || r.OnLaunch || r.OnConnect {
		t.Fatal("mapping defaults")
	}
	a.shutdown()
	<-a.shutdownDone
	// Use a fresh locked config directory with the writer's actual output.
	dir := t.TempDir()
	b, err := os.ReadFile(a.dir + "/profiles.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/profiles.json", b, 0600); err != nil {
		t.Fatal(err)
	}
	data, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	next := &app{dir: dir, data: data, ssh: remote.New(dir), saves: make(chan writeRequest, 1)}
	screen := ui.NewTester(next.mount, 1100, 720)
	defer screen.Close()
	defer func() { next.shutdown(); <-next.shutdownDone }()
	screen.Frame()
	if len(next.runs) != 0 || len(data.Mappings) != 1 || data.Mappings[0] != r {
		t.Fatal("restart")
	}
	next.editor(data.Profiles[0])
	screen.Frame()
	if err := screen.Click("Port mappings"); err != nil {
		t.Fatal(err)
	}
	screen.Frame()
	if !screen.HasText("Example · Local · 127.0.0.1:12345 → 127.0.0.1:12345") {
		t.Fatal("missing shared rule", screen.Texts())
	}
	if len(data.Drop(data.Profiles[0]).Mappings) != 0 {
		t.Fatal("orphan mapping")
	}
}

func TestMappingIsolationAndQuit(t *testing.T) {
	a, w := fixtureWindow(t)
	p := loopbackFiles(t, a.dir)
	t.Cleanup(a.ssh.Close)
	peer := &mappingPeer{}
	p.forwarding.Store(peer)
	a.data = a.data.With(p.Profile, false)
	first := profile.Mapping{ID: "first", ProfileID: p.ID, Name: "A", Kind: profile.SOCKS, ListenIP: loopIP, Port: freePort(t)}
	a.storeMapping(first, true)
	a.startMapping(first)
	mappingWait(t, w, a.runs[first.ID].live.Listening.Load)
	c, err := net.Dial("tcp", first.Listen())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	second := profile.Mapping{ID: "second", ProfileID: p.ID, Name: "B", Kind: profile.Remote, ListenIP: loopIP, Port: freePort(t), Host: loopIP, TargetPort: 1}
	a.storeMapping(second, true)
	a.startMapping(second)
	mappingWait(t, w, a.runs[second.ID].live.Listening.Load)
	a.stopMapping(first.ID)
	mappingWait(t, w, func() bool { return !a.runs[first.ID].running() })
	assertReleased(t, c, first.Listen())
	if !a.runs[second.ID].live.Listening.Load() || !a.ssh.Connected(destination(a.data, p.Profile)) {
		t.Fatal("sibling affected")
	}
	a.shutdown()
	<-a.shutdownDone
	if a.shutdownErr != nil || peer.canceled.Load() != 1 {
		t.Fatal("quit", a.shutdownErr, peer.canceled.Load())
	}
	l, err := net.Listen("tcp4", second.Listen())
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

func TestMappingDelayedReplyWithSibling(t *testing.T) {
	for _, delay := range []string{"tcpip-forward", "cancel-tcpip-forward"} {
		t.Run(delay, func(t *testing.T) {
			a, w := fixtureWindow(t)
			p := loopbackFiles(t, a.dir)
			t.Cleanup(a.ssh.Close)
			peer := &mappingPeer{delay: delay, waiting: make(chan struct{}, 1), resume: make(chan struct{})}
			unblock := sync.OnceFunc(func() { close(peer.resume) })
			defer unblock()
			p.Keepalive = 1
			service := loopListener(t)
			peer.target = service.Addr().(*net.TCPAddr).Port
			go func() {
				c, err := service.Accept()
				if err != nil {
					return
				}
				defer c.Close()
				io.Copy(c, c)
			}()
			p.forwarding.Store(peer)
			a.data = a.data.With(p.Profile, false)
			sibling := profile.Mapping{ID: "sibling", ProfileID: p.ID, Name: "Keep", Kind: profile.Local, ListenIP: loopIP, Port: freePort(t), Host: loopIP, TargetPort: peer.target}
			a.storeMapping(sibling, true)
			a.startMapping(sibling)
			mappingWait(t, w, a.runs[sibling.ID].live.Listening.Load)
			c, err := net.DialTimeout("tcp", sibling.Listen(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			roundTripMapping(t, c)
			r := profile.Mapping{ID: "remote", ProfileID: p.ID, Name: "Delayed", Kind: profile.Remote, ListenIP: loopIP, Port: freePort(t), Host: loopIP, TargetPort: 1}
			a.storeMapping(r, true)
			a.startMapping(r)
			run := a.runs[r.ID]
			if delay == "cancel-tcpip-forward" {
				mappingWait(t, w, run.live.Listening.Load)
				a.stopMapping(r.ID)
			}
			mappingWait(t, w, func() bool { return len(peer.waiting) > 0 })
			a.stopMapping(r.ID)
			mappingWait(t, w, func() bool { return !run.running() })
			if !errors.Is(run.err, remote.ErrRemoteCancel) || run.live.Listening.Load() {
				t.Fatal("unconfirmed cancellation not reported", run.err)
			}
			a.startMapping(r)
			mappingWait(t, w, func() bool { return !a.runs[r.ID].running() })
			if !errors.Is(a.runs[r.ID].err, remote.ErrRemoteListen) {
				t.Fatal("outstanding address reused")
			}
			// An already dispatched request can finish late. A canceled request
			// still waiting for that same SSH request slot must never be sent.
			queued := r
			queued.ID = "queued"
			for queued.Port == r.Port {
				queued.Port = freePort(t)
			}
			a.storeMapping(queued, true)
			a.startMapping(queued)
			time.Sleep(50 * time.Millisecond)
			a.stopMapping(queued.ID)
			mappingWait(t, w, func() bool { return !a.runs[queued.ID].running() })
			if a.runs[queued.ID].err != nil {
				t.Fatal("canceled queued request reached SSH", a.runs[queued.ID].err)
			}
			// Keep exchanging data past two keepalive ticks while no global
			// request can be sent. Only a dispatched keepalive may time out.
			for end := time.Now().Add(1300 * time.Millisecond); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				w.Frame()
				roundTripMapping(t, c)
			}
			unblock()
			mappingWait(t, w, func() bool { return peer.canceled.Load() == 1 && peer.probes.Load() > 0 })
			if peer.binds.Load() != 1 {
				t.Fatal("late bind after stop")
			}
			roundTripMapping(t, c)
			l, err := net.Listen("tcp4", r.Listen())
			if err != nil {
				t.Fatal(err)
			}
			l.Close()
		})
	}
}

func TestMappingExpiredDisconnectSource(t *testing.T) {
	a, w := fixtureWindow(t)
	p := loopbackFiles(t, a.dir)
	t.Cleanup(a.ssh.Close)
	a.data = a.data.With(p.Profile, false)
	r := profile.Mapping{ID: "mapped", ProfileID: p.ID, Name: "Keep", Kind: profile.SOCKS, ListenIP: loopIP, Port: freePort(t)}
	a.storeMapping(r, true)
	a.startMapping(r)
	run := a.runs[r.ID]
	mappingWait(t, w, run.live.Listening.Load)
	add := func() *tab {
		session, _ := a.newTab(p.Profile, nil)
		session.actual = run.target
		session.generation = run.live.Generation
		return session
	}
	source, other := add(), add()
	a.confirmDisconnect(p.ID, source)
	w.Frame()
	source.failed.Set(true)
	source.cancel()
	if e := w.Click("Disconnect"); e != nil {
		t.Fatal(e)
	}
	w.Frame()
	w.Frame()
	if a.modal.Peek() || other.failed.Peek() || run.stopping || !a.ssh.Connected(run.target) {
		t.Fatal("expired source authorized disconnect")
	}
}

func TestMappingDeletedBeforeCancelReply(t *testing.T) {
	a, w := fixtureWindow(t)
	p := loopbackFiles(t, a.dir)
	t.Cleanup(a.ssh.Close)
	peer := &mappingPeer{delay: "cancel-tcpip-forward", resume: make(chan struct{}, 1)}
	defer close(peer.resume)
	p.forwarding.Store(peer)
	a.data = a.data.With(p.Profile, false)
	keep := profile.Mapping{ID: "keep", Name: "Keep", ProfileID: p.ID, Kind: profile.SOCKS, ListenIP: loopIP, Port: freePort(t)}
	a.storeMapping(keep, true)
	a.startMapping(keep)
	mappingWait(t, w, a.runs[keep.ID].live.Listening.Load)
	first := profile.Mapping{ID: "first", Name: "Test", ProfileID: p.ID, Kind: profile.Remote, ListenIP: loopIP, Port: freePort(t), Host: loopIP, TargetPort: 1}
	second := first
	second.ID = "second"
	for second.Port == first.Port {
		second.Port = freePort(t)
	}
	const warning = "Remote cancellation unconfirmed. Check the server · Test"
	for i, r := range []profile.Mapping{first, second} {
		a.storeMapping(r, true)
		a.startMapping(r)
		mappingWait(t, w, a.runs[r.ID].live.Listening.Load)
		a.deleteMapping(r)
		w.Frame()
		jumpClick(t, w, "Delete")
		mappingWait(t, w, func() bool { return len(a.warnings.Peek()) == i+1 })
		if !w.HasText(warning) || a.runs[r.ID] != nil || len(a.data.Mappings) != 1 {
			t.Fatal("missing deletion warning")
		}
		// Release the SSH request slot before starting the next listener.
		peer.resume <- struct{}{}
		mappingWait(t, w, func() bool { return peer.canceled.Load() == int32(i+1) })
	}
	a.notice.Set(message{text: "Queued"})
	w.Advance(10 * time.Second)
	for _, r := range []profile.Mapping{second, first} {
		if !w.HasText(warning) || !w.HasText("Remote listen "+r.Listen()) {
			t.Fatal("same-name deletion warning lost its listener")
		}
		jumpClick(t, w, "Dismiss notification")
	}
	if w.HasText(warning) {
		t.Fatal("acknowledged warning remained")
	}
	if !a.runs[keep.ID].live.Listening.Load() {
		t.Fatal("lost sibling")
	}
}

func TestMappingConsentKeepsDraft(t *testing.T) {
	a, w := fixtureWindow(t)
	p := loopbackFiles(t, a.dir)
	a.data = a.data.With(p.Profile, false)
	r := profile.Mapping{ID: "draft", Name: "Example", ProfileID: p.ID, Kind: profile.Remote, ListenIP: "0.0.0.0", Port: 12345, Host: loopIP, TargetPort: 23456, OnConnect: true, OnLaunch: true}
	a.mappingEditor(r)
	w.Frame()
	if !w.Focused("Name") || !w.HasText("Edit port mapping") || !w.HasText("Remote listen") {
		t.Fatal("expected remote editor with name focused", w.Texts())
	}
	w.Key(ui.Ctrl, ui.KeyA)
	w.Type("Updated")
	for _, label := range []string{"Save & start", "Cancel", "Save only", "Allow listener"} {
		mappingWait(t, w, func() bool { return a.modal.Peek() && w.HasText(label) })
		if len(a.mappingRules()) != 0 || len(a.runs) != 0 {
			t.Fatal("unapproved rule was applied")
		}
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	if len(a.data.Mappings) != 1 || len(a.runs) != 0 {
		t.Fatal("expected only one saved rule, no listener")
	}
	got := a.data.Mappings[0]
	if got.Name != "Updated" || got.ApprovedIP != r.ListenIP {
		t.Fatal("draft or consent lost", got)
	}
	r.Name, r.ApprovedIP = got.Name, got.ApprovedIP
	if got != r {
		t.Fatal("draft fields changed", got)
	}
}

func TestMappingTypeTabs(t *testing.T) {
	a, w := fixtureWindow(t)
	first := profile.Profile{ID: "first", Name: "First", User: "tester", Host: "first.invalid", Port: 22}
	p := profile.Profile{ID: "second", Name: "Second", User: "tester", Host: "second.invalid", Port: 22}
	a.data = a.data.With(first, false).With(p, false)
	a.mappingEditor(profile.Mapping{ProfileID: p.ID})
	w.Frame()
	if !w.HasText("New port mapping") || !w.HasText("Local listen") || !w.Focused("Name") {
		t.Fatal("new editor", w.Texts())
	}
	w.Type("Draft")
	for i, label := range []string{"Listen port", "Target port"} {
		if err := w.Focus(label); err != nil {
			t.Fatal(err)
		}
		w.Type(strconv.Itoa(4567 + i))
	}
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	click("On terminal connection")
	click("On app launch")
	click("Remote")
	if !w.HasText("Local target") {
		t.Fatal("missing local target")
	}
	w.Key(0, ui.KeyRight)
	w.Frame()
	if w.HasText("Target port") || !w.HasText("Target") {
		t.Fatal("SOCKS tab", w.Texts())
	}
	w.Key(0, ui.KeyLeft)
	w.Frame()
	if !w.HasText("Remote listen") {
		t.Fatal("keyboard lost tab focus")
	}
	click("Save only")
	if len(a.data.Mappings) != 1 {
		t.Fatal("missing rule", w.Texts())
	}
	r := a.data.Mappings[0]
	if r.Name != "Draft" || r.ProfileID != p.ID || r.Port != 4567 || r.TargetPort != 4568 || r.Host != loopIP || r.Kind != profile.Remote || !r.OnConnect || !r.OnLaunch {
		t.Fatal("draft changed", r)
	}
	a.mappingEditor(r)
	w.Frame()
	click("SOCKS5")
	click("Save only")
	r.Kind = profile.SOCKS
	r.Host = ""
	r.TargetPort = 0
	if len(a.data.Mappings) != 1 || a.data.Mappings[0] != r {
		t.Fatal("hidden target submitted")
	}
	a.mappingEditor(r)
	w.Frame()
	if !w.HasText("Target") || w.HasText("Target port") {
		t.Fatal("SOCKS rule opened on wrong tab")
	}
}

func TestMappingNarrowFooter(t *testing.T) {
	a, w := fixtureWindow(t)
	a.data.Settings.Zoom = 200
	a.preferences()
	w.Resize(800, 520)
	w.Frame()
	a.data = a.data.With(profile.Profile{ID: "fixture", Name: "Profile", Host: "example.invalid", User: "test", Port: 22}, false)
	a.mappingEditor(profile.Mapping{})
	w.Frame()
	for _, label := range []string{"Start only", "Save only", "Save & start", "Cancel"} {
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		if a.modal.Peek() != (label != "Cancel") || (label != "Cancel" && !w.HasText("Enter a mapping name")) {
			t.Fatal("unexpected footer action", label)
		}
	}
	if len(a.mappingRules()) != 0 || len(a.runs) != 0 {
		t.Fatal("invalid draft applied")
	}
}

func TestMappingPreviousProfile(t *testing.T) {
	a, w := fixtureWindow(t)
	p := loopbackFiles(t, a.dir)
	defer a.ssh.Close()
	a.data = a.data.With(p.Profile, false)
	r := profile.Mapping{ID: "forward", ProfileID: p.ID, Name: "Initial", Kind: profile.SOCKS, ListenIP: loopIP, Port: freePort(t)}
	a.storeMapping(r, true)
	a.openMappings(p.ID)
	a.startMapping(r)
	run := a.runs[r.ID]
	mappingWait(t, w, run.live.Listening.Load)
	update := func(q profile.Profile) {
		a.data = a.data.With(q, false)
		a.save()
		w.Frame()
	}
	q := p.Profile
	q.Name = "Renamed"
	update(q)
	if !w.HasText(q.Name) || w.HasText("Previous · "+q.Name) {
		t.Fatal("profile rename marked stale")
	}
	// Change the endpoint while the original loopback connection is live.
	replacement := loopbackFiles(t, a.dir)
	q.Port = replacement.Port
	update(q)
	if !w.HasText("Previous · "+q.Name) || run != a.runs[r.ID] || !run.live.Listening.Load() {
		t.Fatal("profile change must leave original listener running", w.Texts())
	}
	if err := w.Hover("Previous · " + q.Name); err != nil {
		t.Fatal(err)
	}
	w.Advance(time.Second)
	if !w.HasText("Using the previous connection. Stop and start to apply changes.\n" + route(run.target)) {
		t.Fatal("missing actual route", w.Texts())
	}
	a.stopMapping(r.ID)
	mappingWait(t, w, func() bool { return !run.running() })
	a.startMapping(r)
	next := a.runs[r.ID]
	mappingWait(t, w, next.live.Listening.Load)
	w.Frame()
	if next == run || next.target != destination(a.data, q) || w.HasText("Previous · "+q.Name) {
		t.Fatal("restart used stale profile")
	}
}

func TestMappingCancellationWarningIdentity(t *testing.T) {
	a, w := fixtureWindow(t)
	p := profile.Profile{ID: "fixture", Host: loopIP, Port: 22, User: "tester"}
	r := profile.Mapping{ID: "first", ProfileID: p.ID, Name: "Shared", Kind: profile.Remote, ListenIP: loopIP, Port: 8022}
	a.warnRemoteCancel(p, r)
	// Even the same address may later be assigned to a different rule.
	r.ID = "second"
	a.warnRemoteCancel(p, r)
	a.warnRemoteCancel(p, r)
	w.Frame()
	for range 2 {
		if !w.HasText(r.Listen()) || !w.HasText(endpoint(p)) {
			t.Fatal("lost independent listener warning")
		}
		jumpClick(t, w, "Dismiss notification")
	}
	if w.HasText(r.Listen()) {
		t.Fatal("duplicate cancellation for the same rule")
	}
}
