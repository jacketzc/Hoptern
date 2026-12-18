package remote

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func route(t *testing.T) (*peer, *peer, Target, Prompts) {
	t.Helper()
	j, d := newPeer(t), newPeer(t)
	target := d.target
	target.Host = "destination.invalid"
	target.Jump = j.target.endpoint()
	target.Jump.ID = "bastion"
	target.Jump.Auth = "password"
	target.Jump.CredentialRef = rand.Text()
	target.CredentialRef = rand.Text()
	j.forward.Store(&forwardRule{target.endpoint(), d.target.Port})
	p := Prompts{Trust: accept, Secret: func(_ context.Context, e Endpoint, jump bool) (string, error) {
		if jump && e.CredentialRef == target.Jump.CredentialRef {
			return j.password, nil
		}
		if !jump && e.CredentialRef == target.CredentialRef {
			return d.password, nil
		}
		return "", errors.New("wrong endpoint")
	}}
	return j, d, target, p
}

func TestFreshProbeAndJumpTrust(t *testing.T) {
	j, d, target, p := route(t)
	m := manager(t, t.TempDir())
	var calls atomic.Int32
	p.Trust = func(_ context.Context, addr, fp string) bool {
		if calls.Add(1) == 1 {
			return addr == "Jump: "+target.Jump.address() && fp == ssh.FingerprintSHA256(j.signer.PublicKey())
		}
		return addr == target.endpoint().address() && fp == ssh.FingerprintSHA256(d.signer.PublicKey())
	}
	target.Jump.Algorithms[1] = ssh.CipherAES128CTR
	target.Algorithms[1] = ssh.CipherAES256GCM
	s := openWith(t, m, target, p)
	echo(t, s, "route")
	for _, want := range []string{"Jump tester@" + target.Jump.address(), "Target tester@" + target.endpoint().address(), ssh.CipherAES128CTR, ssh.CipherAES256GCM, ssh.FingerprintSHA256(j.signer.PublicKey()), ssh.FingerprintSHA256(d.signer.PublicKey())} {
		if !strings.Contains(s.Details(), want) {
			t.Fatal("missing per-hop details")
		}
	}
	for _, secret := range []string{j.password, d.password, target.CredentialRef, target.Jump.CredentialRef} {
		if strings.Contains(s.Details(), secret) {
			t.Fatal("unsafe details")
		}
	}
	if err := m.Test(t.Context(), target, p); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return j.active.Load() == 1 && d.active.Load() == 1 })
	if calls.Load() != 2 || j.passwords.Load() != 2 || d.passwords.Load() != 2 || j.forwards.Load() != 2 || j.sessions.Load() != 0 || d.sessions.Load() != 1 {
		t.Fatal("probe borrowed a transport, prompted again or opened a channel")
	}
	// Probes must authenticate even with a live shell of the exact same target.
	for _, jump := range []bool{true, false} {
		bad := p
		bad.Secret = func(ctx context.Context, e Endpoint, isJump bool) (string, error) {
			if jump == isJump {
				return rand.Text(), nil
			}
			return p.Secret(ctx, e, isJump)
		}
		err := m.Test(t.Context(), target, bad)
		if err == nil || strings.Contains(err.Error(), "SSH jump:") != jump || !strings.Contains(err.Error(), "authentication") {
			t.Fatal("wrong authentication failure", err)
		}
		echo(t, s, "still connected")
	}
	if j.passwords.Load() != 4 || d.passwords.Load() != 3 {
		t.Fatal("wrong leg authenticated")
	}
	s.Close()
	eventually(t, func() bool { return j.active.Load() == 0 && d.active.Load() == 0 })
	unsaved := target
	unsaved.ID = ""
	if err := m.Test(t.Context(), unsaved, p); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return j.active.Load() == 0 && d.active.Load() == 0 })
	if m.Connected(unsaved) || len(m.tests) != 0 || d.sessions.Load() != 1 || j.sessions.Load() != 0 {
		t.Fatal("residual probe")
	}
}

func TestRotatedJumpAndDestination(t *testing.T) {
	for _, role := range []string{"jump", "target"} {
		t.Run(role, func(t *testing.T) {
			j, d, target, p := route(t)
			m := manager(t, t.TempDir())
			if err := m.Test(t.Context(), target, p); err != nil {
				t.Fatal(err)
			}
			eventually(t, func() bool { return j.active.Load() == 0 && d.active.Load() == 0 })
			if role == "jump" {
				j.rotate(t)
			} else {
				d.rotate(t)
			}
			p.Trust = func(context.Context, string, string) bool { t.Error("changed key prompted"); return true }
			err := m.Test(t.Context(), target, p)
			if !errors.Is(err, errChanged) || !strings.Contains(err.Error(), "SSH "+role+":") {
				t.Fatal("wrong host trusted", err)
			}
			if d.passwords.Load() != 1 || (role == "jump" && (j.passwords.Load() != 1 || d.connections.Load() != 1)) {
				t.Fatal("authentication after rotation")
			}
			eventually(t, func() bool { return j.active.Load() == 0 && d.active.Load() == 0 })
		})
	}
}

func TestNoDirectFallback(t *testing.T) {
	j, d, target, p := route(t)
	m := manager(t, t.TempDir())
	target.Host = d.target.Host // directly reachable, but refused by the relay
	err := m.Test(t.Context(), target, p)
	if err == nil || !strings.Contains(err.Error(), "SSH target:") || strings.Contains(err.Error(), j.password) || d.connections.Load() != 0 || j.forwards.Load() != 1 {
		t.Fatal("forward rejection")
	}
	target.Jump.Port = d.target.Port
	target.Jump.Host = d.target.Host
	// This jump is reachable but rejects the jump's password.
	if err := m.Test(t.Context(), target, p); err == nil || !strings.Contains(err.Error(), "SSH jump:") || d.connections.Load() != 1 {
		t.Fatal("jump fallback")
	}
}

func TestJumpCancellationIsolation(t *testing.T) {
	j, d, target, p := route(t)
	interactivePeer(j)
	interactivePeer(d)
	m := manager(t, t.TempDir())
	first := openWith(t, m, target, p)
	changed := target
	changed.Jump.Algorithms[1] = ssh.CipherAES128CTR
	other := openWith(t, m, changed, p)
	if j.connections.Load() != 2 || d.connections.Load() != 2 {
		t.Fatal("jump policy reused")
	}
	changed.ID = "other"
	for _, jump := range []bool{true, false} {
		pending := changed
		if jump {
			pending.Jump.Auth = "interactive"
		} else {
			pending.Auth = "interactive"
		}
		entered := make(chan struct{})
		prompts := p
		prompts.Challenge = func(ctx context.Context, e Endpoint, isJump bool, _, _ string, _ []string, _ []bool) ([]string, error) {
			if jump != isJump || (jump && e != pending.Jump) || (!jump && e != pending.endpoint()) {
				t.Error("challenge source")
			}
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		r, err := m.Reserve(t.Context(), pending, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := r.OpenWith(prompts); done <- err }()
		receive(t, entered)
		m.Retire(pending, r.Generation)()
		if err := receive(t, done); err == nil {
			t.Fatal("retired pending challenge succeeded")
		}
		eventually(t, func() bool { return j.active.Load() == 2 && d.active.Load() == 2 })
		echo(t, first, "first")
		echo(t, other, "other")
	}
	first.Close()
	eventually(t, func() bool { return j.active.Load() == 1 && d.active.Load() == 1 })
	echo(t, other, "independent")
}

func TestTimeoutAndProbeClose(t *testing.T) {
	j, d, target, p := route(t)
	m := manager(t, t.TempDir())
	interactivePeer(d)
	target.Auth = "interactive"
	target.Timeout = 1
	entered := make(chan struct{}, 2)
	p.Challenge = func(ctx context.Context, _ Endpoint, _ bool, _, _ string, _ []string, _ []bool) ([]string, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err := m.Test(t.Context(), target, p); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("challenge timeout", err)
	}
	receive(t, entered)
	eventually(t, func() bool { return j.active.Load() == 0 && d.active.Load() == 0 })
	done := make(chan error, 1)
	go func() { done <- m.Test(t.Context(), target, p) }()
	receive(t, entered)
	m.Close()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal("probe survived close", err)
	}
	if err := m.Test(t.Context(), target, p); !errors.Is(err, net.ErrClosed) {
		t.Fatal("closed manager", err)
	}
	eventually(t, func() bool { return j.active.Load() == 0 && d.active.Load() == 0 })
}

func TestKeepaliveAndChannelTimeout(t *testing.T) {
	j, d, target, p := route(t)
	m := manager(t, t.TempDir())
	target.Timeout = 1
	target.Keepalive = 1
	target.Jump.Keepalive = 1
	s := openWith(t, m, target, p)
	d.holdOpen.Store(true)
	r, err := m.Reserve(t.Context(), target, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.OpenWith(p); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("channel timeout", err)
	}
	eventually(t, func() bool { return j.keepalives.Load() > 0 && d.keepalives.Load() > 0 })
	echo(t, s, "negative reply proves liveness")
	d.dropKeepalive.Store(true)
	ended(t, s)
	eventually(t, func() bool { return j.active.Load() == 0 && d.active.Load() == 0 && !m.Connected(target) })
}

func TestJumpHandshakeTimeout(t *testing.T) {
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetDeadline(time.Now().Add(3 * time.Second))
	d := newPeer(t)
	m := manager(t, t.TempDir())
	target := d.target
	target.Jump = Endpoint{ID: "stalled", User: "tester", Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Timeout: 1}
	done := make(chan error, 1)
	go func() { done <- m.Test(t.Context(), target, Prompts{}) }()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := receive(t, done); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "SSH jump:") {
		t.Fatal("jump timeout", err)
	}
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if n, err := io.Copy(io.Discard, conn); err != nil || n == 0 || d.connections.Load() != 0 {
		t.Fatal("stalled jump cleanup or direct fallback", err)
	}
}
