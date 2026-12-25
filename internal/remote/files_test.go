package remote

import (
	"context"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestUnixServer(t *testing.T) {
	for banner, want := range map[string]bool{
		"SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13.11": true,
		"SSH-2.0-OpenSSH_9.2p1 Debian-2+deb12u3":    true,
		"SSH-2.0-OpenSSH_9.7p1 FreeBSD-20240104":    true,
		"SSH-2.0-Example Linux":                     true,
		"SSH-2.0-Go":                                false,
		"SSH-2.0-OpenSSH_9.6p1":                     false,
		"SSH-2.0-OpenSSH_for_Windows_9.5":           false,
		"SSH-2.0-OpenSSH_for_Windows_9.5 Linux":     false,
		"SSH-2.0-Example Linux-compatible":          false,
	} {
		if unixServer(banner) != want {
			t.Errorf("unexpected platform classification for %q", banner)
		}
	}
}

func TestIndependentFileRoute(t *testing.T) {
	j, d, target, prompts := route(t)
	dir := t.TempDir()
	f := NewFilePool(dir)
	defer f.Close()
	get := func() FileSession {
		t.Helper()
		s, err := f.Open(t.Context(), target, prompts)
		if err != nil {
			t.Fatal(err)
		}
		if s.HostKey != ssh.FingerprintSHA256(d.signer.PublicKey()) || s.JumpKey != ssh.FingerprintSHA256(j.signer.PublicKey()) {
			t.Fatal("missing route pins")
		}
		if s.Unix {
			t.Fatal("generic SSH server identified as Unix")
		}
		return s
	}
	page, task := get(), get()
	if d.connections.Load() != 1 || j.connections.Load() != 1 || len(d.terminals) > 0 {
		t.Fatal("expected shared file route without PTY")
	}
	page.Release()
	receive(t, page.Done)
	m := manager(t, dir)
	r, err := m.Reserve(t.Context(), target, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	shell, err := r.OpenWith(prompts)
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	if d.connections.Load() != 2 {
		t.Fatal("file transport shared with terminal")
	}
	if _, err := task.Client.Stat(dir); err != nil {
		t.Fatal(err)
	}
	cleanup := f.Block(target.ID)
	if _, err := f.Open(t.Context(), target, prompts); err == nil {
		t.Fatal("blocked profile admitted")
	}
	f.Allow(target.ID)
	next := get()
	cleanup()
	receive(t, task.Done)
	echo(t, shell, "test")
	shell.Close()
	if _, err := next.Client.Stat(dir); err != nil {
		t.Fatal(err)
	}
	next.Release()
	eventually(t, func() bool { return d.active.Load() == 0 && j.active.Load() == 0 })
}

func TestStopPendingFileRoute(t *testing.T) {
	p := newPeer(t)
	f := NewFilePool(t.TempDir())
	defer f.Close()
	auth := Prompts{Trust: accept, Secret: func(context.Context, Endpoint, bool) (string, error) { return p.password, nil }}
	p.holdOpen.Store(true)
	done := make(chan error, 1)
	go func() { _, err := f.Open(t.Context(), p.target, auth); done <- err }()
	receive(t, p.pending)
	f.Block(p.target.ID)()
	if receive(t, done) == nil {
		t.Fatal("late file result")
	}
	eventually(t, func() bool { return p.active.Load() == 0 })
}
