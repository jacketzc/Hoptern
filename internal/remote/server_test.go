package remote

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type size struct{ Cols, Rows, Width, Height uint32 }

// The only server is a loopback SSH peer. Each session echoes its own
// channel and handles PTY requests without running any commands.
type peer struct {
	latest        atomic.Pointer[net.Conn]
	target        Target
	password      string
	host          atomic.Pointer[ssh.ServerConfig]
	signer        ssh.Signer
	identity      ed25519.PrivateKey
	connections   atomic.Int32
	passwords     atomic.Int32
	sessions      atomic.Int32
	negotiated    atomic.Pointer[ssh.NegotiatedAlgorithms]
	keepalives    atomic.Int32
	dropKeepalive atomic.Bool
	forward       atomic.Pointer[forwardRule]
	forwards      atomic.Int32
	active        atomic.Int32
	terminals     chan size
	resizes       chan size
	holdOpen      atomic.Bool
	pending       chan ssh.NewChannel
	holdPTY       atomic.Bool
	exit          chan struct{}
}

func identity(t *testing.T) (ed25519.PrivateKey, ssh.Signer) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, signer
}

func (p *peer) rotate(t *testing.T) {
	_, host := identity(t)
	p.signer = host
	client, err := ssh.NewPublicKey(p.identity.Public())
	if err != nil {
		t.Fatal(err)
	}
	rejected := errors.New("rejected")
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			p.passwords.Add(1)
			if meta.User() == "tester" && string(pass) == p.password {
				return nil, nil
			}
			return nil, rejected
		},
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if meta.User() == "tester" && bytes.Equal(key.Marshal(), client.Marshal()) {
				return nil, nil
			}
			return nil, rejected
		},
	}
	cfg.AddHostKey(host)
	p.host.Store(cfg)
}

func newPeer(t *testing.T) *peer {
	t.Helper()
	key, _ := identity(t)
	p := &peer{
		identity: key, password: rand.Text(), exit: make(chan struct{}),
		terminals: make(chan size, 32), resizes: make(chan size, 32),
		pending: make(chan ssh.NewChannel, maxPendingSetups+1),
	}
	p.rotate(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p.target = Target{ID: "profile", User: "tester", Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			p.latest.Store(&conn)
			p.connections.Add(1)
			p.active.Add(1)
			wg.Go(func() {
				defer p.active.Add(-1)
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(10 * time.Second))
				server, chans, requests, err := ssh.NewServerConn(conn, p.host.Load())
				if err != nil {
					return
				}
				defer server.Close()
				algs := server.Conn.(ssh.AlgorithmsConnMetadata).Algorithms()
				p.negotiated.Store(&algs)
				wg.Go(func() {
					for req := range requests {
						if req.Type == "keepalive@openssh.com" && req.WantReply {
							p.keepalives.Add(1)
							if p.dropKeepalive.Load() {
								continue
							}
						}
						req.Reply(false, nil)
					}
				})
				for ch := range chans {
					if ch.ChannelType() == "direct-tcpip" {
						p.forwards.Add(1)
						wg.Go(func() { p.relay(ch) })
						continue
					}
					if ch.ChannelType() != "session" {
						ch.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
					p.sessions.Add(1)
					if p.holdOpen.Load() {
						p.pending <- ch
						continue
					}
					stream, reqs, err := ch.Accept()
					if err != nil {
						return
					}
					wg.Go(func() { p.serve(stream, reqs) })
				}
			})
		}
	})
	t.Cleanup(func() {
		l.Close()
		wg.Wait()
		if p.active.Load() != 0 {
			t.Error("unreleased server connection")
		}
	})
	return p
}

func (p *peer) serve(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	var echo sync.WaitGroup
	defer echo.Wait()
	for {
		select {
		case <-p.exit:
			ch.Close()
			return
		case req, ok := <-reqs:
			if !ok {
				return
			}
			switch req.Type {
			case "subsystem":
				var subsystem struct{ Name string }
				if ssh.Unmarshal(req.Payload, &subsystem) != nil || subsystem.Name != "sftp" {
					req.Reply(false, nil)
					continue
				}
				server, err := sftp.NewServer(ch, sftp.ReadOnly())
				req.Reply(err == nil, nil)
				if err == nil {
					server.Serve()
					server.Close()
				}
				return
			case "pty-req":
				var pty struct {
					Term                      string
					Cols, Rows, Width, Height uint32
					Modes                     string
				}
				if ssh.Unmarshal(req.Payload, &pty) != nil || pty.Term != "xterm-256color" {
					req.Reply(false, nil)
					continue
				}
				p.terminals <- size{Cols: pty.Cols, Rows: pty.Rows}
				if !p.holdPTY.Load() {
					req.Reply(true, nil)
				}
			case "shell":
				req.Reply(true, nil)
				echo.Go(func() { io.Copy(ch, ch) })
			case "window-change":
				var s size
				if ssh.Unmarshal(req.Payload, &s) == nil {
					p.resizes <- s
				}
			default:
				req.Reply(false, nil)
			}
		}
	}
}

// Only relay the exact requested destination to a test-owned loopback
// listener. No peer-provided host or port is ever dialed directly.
type forwardRule struct {
	destination Endpoint
	port        int
}

func (p *peer) relay(ch ssh.NewChannel) {
	var msg struct {
		Host       string
		Port       uint32
		Origin     string
		OriginPort uint32
	}
	r := p.forward.Load()
	if r == nil || ssh.Unmarshal(ch.ExtraData(), &msg) != nil || msg.Host != r.destination.Host || msg.Port != uint32(r.destination.Port) {
		ch.Reject(ssh.Prohibited, p.password)
		return
	}
	conn, err := net.DialTCP("tcp4", nil, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: r.port})
	if err != nil {
		ch.Reject(ssh.ConnectionFailed, "unavailable")
		return
	}
	defer conn.Close()
	stream, reqs, err := ch.Accept()
	if err != nil {
		return
	}
	defer stream.Close()
	var wg sync.WaitGroup
	wg.Go(func() { ssh.DiscardRequests(reqs) })
	wg.Go(func() { io.Copy(conn, stream); conn.CloseWrite() })
	io.Copy(stream, conn)
	stream.Close()
	wg.Wait()
}
