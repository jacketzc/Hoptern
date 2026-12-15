package netprobe

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type bind struct {
	Host string
	Port uint32
}
type route struct {
	Host   string
	Port   uint32
	Origin string
	From   uint32
}

func port(l *net.TCPListener) uint32 { return uint32(l.Addr().(*net.TCPAddr).Port) }

func remoteBind(t *testing.T, x *link, deny bool) (*net.TCPListener, net.Listener) {
	type result struct {
		l   net.Listener
		err error
	}
	done := make(chan result, 1)
	go func() {
		l, err := x.client.Listen("tcp4", loop+":0")
		done <- result{l, err}
	}()
	r := receive(t, x.requests)
	if r.Type != "tcpip-forward" || !bytes.Equal(r.Payload, ssh.Marshal(bind{loop, 0})) {
		t.Fatal("unexpected bind request")
	}
	if deny {
		check(t, r.Reply(false, nil))
		if res := receive(t, done); res.err == nil || res.l != nil {
			t.Fatal("remote bind unexpectedly accepted")
		}
		return nil, nil
	}
	l := listen(t)
	check(t, r.Reply(true, ssh.Marshal(struct{ Port uint32 }{port(l)})))
	res := receive(t, done)
	check(t, res.err)
	if res.l.Addr().String() != l.Addr().String() {
		t.Fatal("wrong remote address")
	}
	return l, res.l
}

func remoteCancel(t *testing.T, x *link, l *net.TCPListener, remote net.Listener) {
	done := make(chan error, 1)
	go func() { done <- remote.Close() }()
	r := receive(t, x.requests)
	if r.Type != "cancel-tcpip-forward" || !bytes.Equal(r.Payload, ssh.Marshal(bind{loop, port(l)})) {
		t.Fatal("unexpected cancellation")
	}
	check(t, l.Close())
	check(t, r.Reply(true, nil))
	check(t, receive(t, done))
}

func forwarded(t *testing.T, x *link, l *net.TCPListener, remote net.Listener, peer net.Conn) (io.ReadWriteCloser, io.ReadWriteCloser) {
	payload := route{loop, port(l), loop, uint32(peer.LocalAddr().(*net.TCPAddr).Port)}
	type result struct {
		ch  ssh.Channel
		err error
	}
	done := make(chan result, 1)
	go func() {
		ch, _, err := x.server.OpenChannel("forwarded-tcpip", ssh.Marshal(payload))
		done <- result{ch, err}
	}()
	c, err := remote.Accept()
	check(t, err)
	res := receive(t, done)
	check(t, res.err)
	if c.RemoteAddr().String() != peer.LocalAddr().String() {
		t.Fatal("wrong remote peer")
	}
	return res.ch, c
}

func direct(t *testing.T, x *link, target *net.TCPListener, deny bool) (io.ReadWriteCloser, io.ReadWriteCloser) {
	type result struct {
		c   net.Conn
		err error
	}
	done := make(chan result, 1)
	go func() {
		c, err := x.client.Dial("tcp4", target.Addr().String())
		done <- result{c, err}
	}()
	n := receive(t, x.channels)
	var msg route
	check(t, ssh.Unmarshal(n.ExtraData(), &msg))
	if n.ChannelType() != "direct-tcpip" || msg.Host != loop || msg.Port != port(target) {
		t.Fatal("not our fixture")
	}
	if deny {
		check(t, n.Reject(ssh.Prohibited, "fixture denial"))
		res := receive(t, done)
		var e *ssh.OpenChannelError
		if !errors.As(res.err, &e) || e.Reason != ssh.Prohibited || res.c != nil {
			t.Fatal("expected SSH denial")
		}
		return nil, nil
	}
	ch, _, err := n.Accept()
	check(t, err)
	res := receive(t, done)
	check(t, res.err)
	return res.c, ch
}

// Exactly one no-auth SOCKS5 IPv4 CONNECT frame. No address parsed from
// the wire is ever used for dialing.
func frame(t *testing.T, from, to net.Conn, p []byte) {
	_, err := from.Write(p)
	check(t, err)
	got := make([]byte, len(p))
	_, err = io.ReadFull(to, got)
	check(t, err)
	if !bytes.Equal(got, p) {
		t.Fatal("unexpected SOCKS5 frame")
	}
}

func closed(t *testing.T, l *net.TCPListener) {
	t.Helper()
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("listener not closed: %v", err)
	}
	again, err := net.ListenTCP("tcp4", l.Addr().(*net.TCPAddr))
	check(t, err)
	check(t, again.Close())
}

func eof(t *testing.T, c net.Conn) {
	t.Helper()
	check(t, c.SetReadDeadline(time.Now().Add(2*time.Second)))
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("expected peer EOF: %v", err)
	}
}

// Each direction carries just the two-byte test marker, then waits for
// shutdown. Closing either SSH endpoint must release the TCP side too.
func relay(a, b io.ReadWriteCloser, done chan<- error) {
	_, err := io.CopyN(b, a, 2)
	if err == nil {
		_, err = a.Read(make([]byte, 1))
		if err == nil {
			err = errors.New("unexpected extra data")
		} else if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
			err = nil
		}
	}
	a.Close()
	b.Close()
	done <- err
}

func TestV16(t *testing.T) {
	k := newKeys(t)
	for _, kind := range []string{"local", "remote", "socks5"} {
		for _, mode := range []string{"stop", "disconnect", "deny"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				x := k.open(t)
				deny := mode == "deny"
				target := listen(t)
				var l *net.TCPListener
				var remote net.Listener
				if kind == "remote" {
					l, remote = remoteBind(t, x, deny)
					if deny {
						check(t, target.Close())
						closed(t, target)
						interactive(t, x)()
						return
					}
				} else {
					l = listen(t)
				}
				peer, in := pair(t, l)
				socks := kind == "socks5"
				if socks {
					frame(t, peer, in, []byte{5, 1, 0})
					frame(t, in, peer, []byte{5, 0})
					p := port(target)
					frame(t, peer, in, []byte{5, 1, 0, 1, 127, 0, 0, 1, byte(p >> 8), byte(p)})
				}
				var a, b io.ReadWriteCloser
				if remote != nil {
					a, b = forwarded(t, x, l, remote, peer)
				} else {
					a, b = direct(t, x, target, deny)
				}
				if deny {
					if socks {
						frame(t, in, peer, []byte{5, 2, 0, 1, 0, 0, 0, 0, 0, 0})
					}
					check(t, in.Close())
					eof(t, peer)
					check(t, l.Close())
					closed(t, l)
					check(t, target.Close())
					closed(t, target)
					interactive(t, x)()
					return
				}
				out, sink := pair(t, target)
				if socks {
					p := out.LocalAddr().(*net.TCPAddr).Port
					frame(t, in, peer, []byte{5, 0, 0, 1, 127, 0, 0, 1, byte(p >> 8), byte(p)})
				}
				done := make(chan error, 4)
				go relay(in, a, done)
				go relay(a, in, done)
				go relay(out, b, done)
				go relay(b, out, done)
				exchange(t, peer, sink)
				exchange(t, sink, peer)
				if mode == "disconnect" {
					released := make(chan error, 1)
					go func() {
						if remote != nil {
							x.server.Wait()
						} else {
							x.client.Wait()
						}
						released <- l.Close()
					}()
					check(t, x.wire.Close())
					check(t, receive(t, released))
				} else {
					if remote != nil {
						remoteCancel(t, x, l, remote)
					} else {
						check(t, l.Close())
					}
					check(t, a.Close())
				}
				for range 4 {
					check(t, receive(t, done))
				}
				eof(t, peer)
				eof(t, sink)
				closed(t, l)
				check(t, target.Close())
				closed(t, target)
				if remote != nil {
					if _, err := remote.Accept(); !errors.Is(err, io.EOF) {
						t.Fatal("remote accept still active")
					}
				}
				if mode == "stop" {
					interactive(t, x)()
				}
				t.Log("bidirectional marker, both TCP peers EOF, four relays joined, listener rebind OK")
			})
		}
	}
}
