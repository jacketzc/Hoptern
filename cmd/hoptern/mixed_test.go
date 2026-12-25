package main

import (
	"context"
	"crypto/ed25519"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"golang.org/x/crypto/ssh"
)

// One temporary loopback server, with an ephemeral host key and no user data.
func mixedPeer(t *testing.T) profile.Profile {
	return mixedPeerInput(t, nil)
}

func mixedPeerInput(t *testing.T, input io.Writer) profile.Profile {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		server, channels, requests, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(requests)
		for channel := range channels {
			ch, reqs, err := channel.Accept()
			if err != nil {
				return
			}
			if input != nil {
				go io.Copy(input, ch)
			}
			for r := range reqs {
				r.Reply(r.Type == "pty-req" || r.Type == "shell" || r.Type == "window-change", nil)
			}
			ch.Close()
		}
	}()
	return profile.Profile{ID: "once", Host: "127.0.0.1", User: "tester", Name: "Test", Port: listener.Addr().(*net.TCPAddr).Port}
}

func TestMixedTabs(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	p := mixedPeer(t)
	a, w := fixtureWindow(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ENV", "")
	t.Setenv("HISTFILE", os.DevNull)
	a.data.Settings.LocalShell = testShell()
	for range 2 {
		a.localTerminal()
	}
	wait := func(ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond * 4) {
			w.Frame()
			if ok() {
				return
			}
		}
		t.Fatal("mixed session timed out")
	}
	wait(func() bool { return a.tabs[0].term != nil && a.tabs[1].term != nil })
	first, second := a.tabs[0], a.tabs[1]
	tab, ctx := a.newTab(p, nil)
	tab.temporary = true
	tab.actual = destination(a.data, p)
	r, err := a.ssh.Reserve(ctx, tab.actual, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	tab.generation = r.Generation
	sh, err := r.Open("", func(context.Context, string, string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	a.attach(ctx, tab, sh)
	w.Frame()
	if len(a.data.Profiles) != 0 || tab.failed.Peek() {
		t.Fatal("temporary SSH failed")
	}
	a.saveTemporary(tab)
	w.Frame()
	if err := w.Click("Save as profile"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if len(a.data.Profiles) != 1 || !a.ssh.Connected(tab.actual) {
		t.Fatal("save interrupted live connection")
	}
	a.closeTab(first)
	a.confirmDisconnect(p.ID, tab)
	w.Frame()
	if err := w.Click("Disconnect"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !tab.failed.Peek() || second.failed.Peek() || len(a.tabs) != 2 {
		t.Fatal("cross-tab disconnect")
	}
	a.current.Set(second)
	w.Frame()
	w.Type("exit 3")
	w.Key(0, ui.KeyEnter)
	wait(func() bool { return second.failed.Peek() })
	a.reopen(second, true)
	wait(func() bool { return a.tabs[0] != second && a.tabs[0].term != nil })
}
