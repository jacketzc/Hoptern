package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"github.com/egoist/mygo/plugins/terminal"
	"golang.org/x/crypto/ssh"
	"io"
	"log"
	"net"
	"sync"
	"time"
)

// One ephemeral loopback connection. No system shell, commands or user files.
func key() ssh.Signer {
	_, k, e := ed25519.GenerateKey(rand.Reader)
	must(e)
	s, e := ssh.NewSignerFromKey(k)
	must(e)
	return s
}
func must(err error) {
	if err != nil {
		panic(err)
	}
}

type echoHost struct {
	*ssh.Client
	done chan struct{}
}

func startHost() *echoHost {
	host, user := key(), key()
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if !bytes.Equal(k.Marshal(), user.PublicKey().Marshal()) {
			return nil, fmt.Errorf("unknown test key")
		}
		return nil, nil
	}}
	cfg.AddHostKey(host)
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	must(e)
	defer l.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		raw, e := l.Accept()
		must(e)
		defer raw.Close()
		c, chans, reqs, e := ssh.NewServerConn(raw, cfg)
		must(e)
		defer c.Close()
		go ssh.DiscardRequests(reqs)
		var wg sync.WaitGroup
		for n := range chans {
			if n.ChannelType() != "session" {
				n.Reject(ssh.UnknownChannelType, "session only")
				continue
			}
			ch, r, e := n.Accept()
			must(e)
			wg.Go(func() { echo(ch, r) })
		}
		wg.Wait()
	}()
	c, e := ssh.Dial("tcp", l.Addr().String(), &ssh.ClientConfig{User: "fixture", Auth: []ssh.AuthMethod{ssh.PublicKeys(user)}, HostKeyCallback: ssh.FixedHostKey(host.PublicKey()), Timeout: 3 * time.Second})
	must(e)
	return &echoHost{c, done}
}
func (h *echoHost) stop() {
	h.Close()
	select {
	case <-h.done:
		log.Print("server drained")
	case <-time.After(3 * time.Second):
		panic("server drain timeout")
	}
}
func echo(ch ssh.Channel, r <-chan *ssh.Request) {
	defer ch.Close()
	var wg sync.WaitGroup
	cols, rows := uint32(0), uint32(0)
	running := false
	for req := range r {
		ok := false
		switch req.Type {
		case "pty-req":
			var p struct {
				Term       string
				W, H, X, Y uint32
				Modes      string
			}
			ok = ssh.Unmarshal(req.Payload, &p) == nil && p.Term == "xterm-256color"
			if ok {
				cols, rows = p.W, p.H
			}
		case "window-change":
			var p struct{ W, H, X, Y uint32 }
			ok = ssh.Unmarshal(req.Payload, &p) == nil
			if ok {
				cols, rows = p.W, p.H
				log.Printf("server resize=%dx%d", cols, rows)
				fmt.Fprintf(ch, "\r\nSIZE-%dx%d\r\n", cols, rows)
			}
		case "shell":
			ok = cols > 0 && rows > 0 && !running
			if ok {
				running = true
				fmt.Fprintf(ch, "PTY-%dx%d 中文 🍵\r\n", cols, rows)
				wg.Go(func() {
					b := make([]byte, 4096)
					for {
						n, e := ch.Read(b)
						if e != nil {
							return
						}
						// Echo only printable input and make Ctrl+C visible. No terminal escape injection.
						p := bytes.ReplaceAll(b[:n], []byte{3}, []byte("^C"))
						p = bytes.ReplaceAll(p, []byte{27}, []byte("ESC"))
						if _, e = ch.Write(p); e != nil {
							return
						}
					}
				})
			}
		}
		if req.WantReply {
			req.Reply(ok, nil)
		}
	}
	wg.Wait()
}

type stream struct {
	io.Reader
	io.WriteCloser
	session *ssh.Session
}

func (s *stream) Resize(cols, rows int) error { return s.session.WindowChange(rows, cols) }
func (s *stream) Close() error                { return s.session.Close() }
func (h *echoHost) open() *terminal.Terminal {
	s, e := h.NewSession()
	must(e)
	r, e := s.StdoutPipe()
	must(e)
	w, e := s.StdinPipe()
	must(e)
	must(s.RequestPty("xterm-256color", 24, 80, nil))
	must(s.Shell())
	t, e := terminal.New(terminal.Options{Conn: &stream{r, w, s}, NoClipboardWrite: true, ClipboardRead: terminal.ClipboardDeny, Scrollback: 10 << 20})
	must(e)
	return t
}
