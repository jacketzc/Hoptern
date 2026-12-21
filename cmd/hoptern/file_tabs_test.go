package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/transfer"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type filePeer struct {
	profile.Profile
	root             string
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
	p := &filePeer{root: t.TempDir(), Profile: profile.Profile{ID: "files", Name: "Fixture", User: "tester", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Auth: "key", KeyPath: keyPath}}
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
				go ssh.DiscardRequests(requests)
				for c := range channels {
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
								srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(p.root))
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
	a.openFiles(term.p)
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
	got, err := os.ReadFile(filepath.Join(peer.root, "data"))
	if err != nil || sha256.Sum256(got) != sha256.Sum256(payload) {
		t.Fatal("upload digest mismatch")
	}
	dst := t.TempDir()
	a.openFiles(peer.Profile)
	page = a.current.Peek()
	wait(func() bool { return page.files.online })
	a.enqueueFiles(page, false, []string{filepath.Join(peer.root, "data")}, dst)
	wait(func() bool {
		tasks := a.queue.Snapshot()
		return len(tasks) == 2 && tasks[1].State == transfer.Completed
	})
	got, err = os.ReadFile(filepath.Join(dst, "data"))
	if err != nil || sha256.Sum256(got) != sha256.Sum256(payload) {
		t.Fatal("download digest mismatch")
	}
	a.closeTab(page)
	w.Frame()
}
