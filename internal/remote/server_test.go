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

	"golang.org/x/crypto/ssh"
)

type size struct{ Cols, Rows, Width, Height uint32 }

// The only server is a loopback SSH peer. Each session echoes its own
// channel and handles PTY requests without running any commands.
type peer struct {
	target      Target
	password    string
	host        atomic.Pointer[ssh.ServerConfig]
	signer      ssh.Signer
	identity    ed25519.PrivateKey
	connections atomic.Int32
	passwords   atomic.Int32
	active      atomic.Int32
	terminals   chan size
	resizes     chan size
	holdOpen    atomic.Bool
	pending     chan ssh.NewChannel
	holdPTY     atomic.Bool
	exit        chan struct{}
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
				wg.Go(func() { ssh.DiscardRequests(requests) })
				for ch := range chans {
					if ch.ChannelType() != "session" {
						ch.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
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
