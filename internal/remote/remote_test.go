package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

var _ io.ReadWriteCloser = (*Shell)(nil)

func accept(context.Context, string, string) bool { return true }

func manager(t *testing.T, dir string) *Manager {
	t.Helper()
	m := New(dir)
	t.Cleanup(m.Close)
	return m
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SSH event")
		panic("unreachable")
	}
}

func eventually(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for cleanup")
		}
		time.Sleep(time.Millisecond)
	}
}

func open(t *testing.T, ctx context.Context, m *Manager, target Target, secret string) *Shell {
	t.Helper()
	s, err := m.Open(ctx, target, secret, accept, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func echo(t *testing.T, s *Shell, data string) {
	t.Helper()
	if _, err := io.WriteString(s, data); err != nil {
		t.Fatal(err)
	}
	out := make([]byte, len(data))
	if _, err := io.ReadFull(s, out); err != nil || string(out) != data {
		t.Fatal("wrong shell output", err)
	}
}

func ended(t *testing.T, s *Shell) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := s.Read(make([]byte, 1))
		done <- err
	}()
	if receive(t, done) == nil {
		t.Fatal("expected closed channel")
	}
}

func TestHostTrustAndAuthRetry(t *testing.T) {
	p := newPeer(t)
	dir := filepath.Join(t.TempDir(), "private")
	path := filepath.Join(dir, "known_hosts")
	m := manager(t, dir)
	addr := net.JoinHostPort(p.target.Host, strconv.Itoa(p.target.Port))
	fp := ssh.FingerprintSHA256(p.signer.PublicKey())
	var prompts atomic.Int32
	confirm := func(_ context.Context, host, fingerprint string) bool {
		if host != addr || fingerprint != fp || !strings.HasPrefix(fingerprint, "SHA256:") {
			t.Error("incorrect address or fingerprint")
		}
		return prompts.Add(1) > 1
	}
	if _, err := m.Open(t.Context(), p.target, p.password, nil, 80, 24); !errors.Is(err, errUntrusted) {
		t.Fatalf("missing confirmation: %v", err)
	}
	if _, err := m.Open(t.Context(), p.target, p.password, confirm, 80, 24); !errors.Is(err, errUntrusted) {
		t.Fatalf("rejection: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || p.passwords.Load() != 0 {
		t.Fatal("untrusted key persisted or password sent")
	}
	bad := rand.Text()
	if _, err := m.Open(t.Context(), p.target, bad, confirm, 80, 24); err == nil || strings.Contains(err.Error(), bad) || m.Connected(p.target) {
		t.Fatal("unexpected authentication result")
	}
	s, err := m.Open(t.Context(), p.target, p.password, nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	echo(t, s, "retry")
	s.Close()
	info, err := os.Stat(path)
	if err != nil || os.PathSeparator == '/' && info.Mode().Perm() != 0600 {
		t.Fatal("known_hosts permissions", err)
	}
	before, err := os.ReadFile(path)
	if err != nil || bytes.Contains(before, []byte(bad)) || bytes.Contains(before, []byte(p.password)) {
		t.Fatal("unsafe trust file")
	}
	p.rotate(t)
	next := manager(t, dir)
	if _, err := next.Open(t.Context(), p.target, p.password, confirm, 80, 24); !errors.Is(err, errChanged) {
		t.Fatalf("changed key: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || prompts.Load() != 2 || p.passwords.Load() != 2 {
		t.Fatal("changed key prompted, authenticated or altered trust")
	}
}

func TestExplicitKey(t *testing.T) {
	p := newPeer(t)
	dir := t.TempDir()
	m := manager(t, dir)
	target := p.target
	target.KeyPath = filepath.Join(dir, "identity")
	if _, err := m.Open(t.Context(), target, p.password, accept, 80, 24); err == nil {
		t.Fatal("missing key must not fall back to password")
	}
	for _, encrypted := range []bool{false, true} {
		pass := ""
		block, err := ssh.MarshalPrivateKey(p.identity, "")
		if encrypted {
			pass = rand.Text()
			block, err = ssh.MarshalPrivateKeyWithPassphrase(p.identity, "", []byte(pass))
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target.KeyPath, pem.EncodeToMemory(block), 0600); err != nil {
			t.Fatal(err)
		}
		if encrypted {
			wrong := rand.Text()
			if _, err := m.Open(t.Context(), target, wrong, accept, 80, 24); err == nil || strings.Contains(err.Error(), wrong) {
				t.Fatal("unexpected passphrase result")
			}
		}
		s := open(t, t.Context(), m, target, pass)
		echo(t, s, "key")
		s.Close()
	}
	if p.passwords.Load() != 0 {
		t.Fatal("password attempted for explicit key")
	}
}

func TestRawHostKeyNegotiationAndReconnect(t *testing.T) {
	p := newPeer(t)
	dir := t.TempDir()
	m := manager(t, dir)
	_, ca := identity(t)
	cert := &ssh.Certificate{
		Key: p.signer.PublicKey(), CertType: ssh.HostCert,
		ValidPrincipals: []string{p.target.Host}, ValidBefore: ssh.CertTimeInfinity,
	}
	if err := cert.SignCert(rand.Reader, ca); err != nil {
		t.Fatal(err)
	}
	certSigner, err := ssh.NewCertSigner(cert, p.signer)
	if err != nil {
		t.Fatal(err)
	}
	// With only a certificate, negotiation must stop before trust or auth.
	onlyCert := &ssh.ServerConfig{PasswordCallback: p.host.Load().PasswordCallback}
	onlyCert.AddHostKey(certSigner)
	p.host.Store(onlyCert)
	var prompts atomic.Int32
	confirm := func(_ context.Context, _, fingerprint string) bool {
		prompts.Add(1)
		return fingerprint == ssh.FingerprintSHA256(p.signer.PublicKey())
	}
	if _, err := m.Open(t.Context(), p.target, p.password, confirm, 80, 24); !errors.Is(err, errNegotiation) {
		t.Fatalf("expected no common host key algorithm, got %v", err)
	}
	if prompts.Load() != 0 || p.passwords.Load() != 0 {
		t.Fatal("certificate-only host reached trust or authentication")
	}
	if _, err := os.Stat(filepath.Join(dir, "known_hosts")); !os.IsNotExist(err) {
		t.Fatal("certificate-only host created trust file")
	}

	both := &ssh.ServerConfig{PasswordCallback: onlyCert.PasswordCallback}
	both.AddHostKey(certSigner)
	both.AddHostKey(p.signer)
	p.host.Store(both)
	for range 2 {
		s, err := m.Open(t.Context(), p.target, p.password, confirm, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		echo(t, s, "raw key")
		s.Close()
	}
	if prompts.Load() != 1 || p.passwords.Load() != 2 {
		t.Fatal("raw host key was not reused on reconnect")
	}
}

func TestSharedShellsAndResize(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := open(t, ctx, m, p.target, p.password)
	b := open(t, t.Context(), m, p.target, "")
	if p.connections.Load() != 1 || !m.Connected(p.target) {
		t.Fatal("transport not reused")
	}
	for range 2 {
		if receive(t, p.terminals) != (size{Cols: 80, Rows: 24}) {
			t.Fatal("PTY size")
		}
	}
	if err := b.Resize(125, 37); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, p.resizes); got.Cols != 125 || got.Rows != 37 {
		t.Fatal("resize", got)
	}
	if _, err := io.WriteString(a, "one"); err != nil {
		t.Fatal(err)
	}
	echo(t, b, "two")
	buf := make([]byte, 3)
	if _, err := io.ReadFull(a, buf); err != nil || string(buf) != "one" {
		t.Fatal("mixed channels", err)
	}
	cancel()
	ended(t, a)
	a.Close()
	echo(t, b, "still alive")
	b.Close()
	if m.Connected(p.target) {
		t.Fatal("last shell retained transport")
	}
	eventually(t, func() bool { return p.active.Load() == 0 })
}

func TestDisconnectAndGenerations(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := open(t, ctx, m, p.target, p.password)
	other := p.target
	other.ID = "other"
	if m.Connected(other) {
		t.Fatal("profile shared")
	}
	b := open(t, t.Context(), m, other, p.password)
	changed := p.target
	changed.User = "different"
	if m.Connected(changed) {
		t.Fatal("different settings shared")
	}
	if _, err := m.Open(t.Context(), changed, p.password, nil, 80, 24); err == nil {
		t.Fatal("old identity reused")
	}
	m.Disconnect(p.target.ID)
	if m.Connected(p.target) {
		t.Fatal("still connected")
	}
	c := open(t, t.Context(), m, p.target, p.password)
	cancel()
	a.Close()
	ended(t, a)
	echo(t, c, "reconnected")
	echo(t, b, "independent")
	m.Close()
	m.Close()
	ended(t, b)
	ended(t, c)
	if _, err := m.Open(t.Context(), p.target, p.password, accept, 80, 24); !errors.Is(err, net.ErrClosed) {
		t.Fatal("reopened manager", err)
	}
	eventually(t, func() bool { return p.active.Load() == 0 })
}

func TestCancelBeforeChannelAcceptance(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	sibling := open(t, t.Context(), m, p.target, p.password)
	m.mu.Lock()
	generation := m.transports[p.target]
	m.mu.Unlock()
	pending := func() int {
		m.mu.Lock()
		defer m.mu.Unlock()
		return generation.pending
	}
	p.holdOpen.Store(true)
	var late ssh.NewChannel
	for range maxPendingSetups {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := m.Open(ctx, p.target, "", nil, 80, 24)
			done <- err
		}()
		late = receive(t, p.pending)
		cancel()
		if err := receive(t, done); !errors.Is(err, context.Canceled) {
			t.Fatal("cancel before acceptance", err)
		}
	}
	// Canceled callers have returned, but their SSH requests are still pending.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := m.Open(ctx, p.target, "", nil, 80, 24); !errors.Is(err, errSetupBusy) {
		t.Fatal("unbounded channel setup", err)
	}
	echo(t, sibling, "unaffected")

	// A late acceptance must be closed without starting a PTY and free a slot.
	stream, reqs, err := late.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if req := receive(t, reqs); req != nil {
		t.Fatal("canceled session issued", req.Type)
	}
	p.holdOpen.Store(false)
	eventually(t, func() bool { return pending() == maxPendingSetups-1 })
	next := open(t, t.Context(), m, p.target, "")
	next.Close()
	if p.connections.Load() != 1 {
		t.Fatal("live transport replaced")
	}
	echo(t, sibling, "still usable")
	sibling.Close()
	eventually(t, func() bool { return p.active.Load() == 0 && pending() == 0 })
}

func TestPendingPTYCancellation(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	a := open(t, t.Context(), m, p.target, p.password)
	receive(t, p.terminals)
	p.holdPTY.Store(true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := m.Open(ctx, p.target, "", nil, 80, 24)
		done <- err
	}()
	receive(t, p.terminals)
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	echo(t, a, "sibling")
	a.Close()
	eventually(t, func() bool { return p.active.Load() == 0 })
}

func TestPendingTrustDisconnect(t *testing.T) {
	p := newPeer(t)
	dir := t.TempDir()
	m := manager(t, dir)
	entered := make(chan struct{})
	resume := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := m.Open(t.Context(), p.target, p.password, func(ctx context.Context, _, _ string) bool {
			close(entered)
			<-resume
			return true
		}, 80, 24)
		done <- err
	}()
	receive(t, entered)
	m.Disconnect(p.target.ID)
	if err := receive(t, done); err == nil {
		t.Fatal("obsolete open succeeded")
	}
	eventually(t, func() bool { return p.active.Load() == 0 })
	p.rotate(t)
	a := open(t, t.Context(), m, p.target, p.password)
	close(resume)
	echo(t, a, "new generation")
	if p.passwords.Load() != 1 {
		t.Fatal("obsolete generation authenticated")
	}
}

func TestRemoteExit(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	a := open(t, t.Context(), m, p.target, p.password)
	close(p.exit)
	ended(t, a)
	eventually(t, func() bool { return !m.Connected(p.target) && p.active.Load() == 0 })
}

func TestConcurrentOpens(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	var prompts atomic.Int32
	confirm := func(context.Context, string, string) bool {
		prompts.Add(1)
		return true
	}
	type result struct {
		s   *Shell
		err error
	}
	const tabs = 6
	results := make(chan result, tabs)
	for range tabs {
		go func() {
			s, err := m.Open(t.Context(), p.target, p.password, confirm, 80, 24)
			results <- result{s, err}
		}()
	}
	for range tabs {
		r := receive(t, results)
		if r.err != nil {
			t.Fatal(r.err)
		}
		t.Cleanup(func() { r.s.Close() })
		echo(t, r.s, "independent")
	}
	if prompts.Load() != 1 || p.connections.Load() != 1 || p.passwords.Load() != 1 {
		t.Fatal("duplicate prompt or authentication")
	}
	m.Disconnect(p.target.ID)
	eventually(t, func() bool { return p.active.Load() == 0 })
}

func TestCancelDuringHandshake(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	addr := l.Addr().(*net.TCPAddr)
	target := Target{ID: "pending", User: "tester", Host: "127.0.0.1", Port: addr.Port}
	m := manager(t, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := m.Open(ctx, target, rand.Text(), accept, 80, 24)
		done <- err
	}()
	l.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	var first [1]byte
	if _, err := io.ReadFull(conn, first[:]); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal("pending handshake", err)
	}
	if _, err := io.Copy(io.Discard, conn); err != nil {
		t.Fatal("socket still open", err)
	}
	if m.Connected(target) {
		t.Fatal("pending connection revived")
	}
}

func TestRetireExactGeneration(t *testing.T) {
	a, b := newPeer(t), newPeer(t)
	m := manager(t, t.TempDir())
	pending, err := m.Reserve(t.Context(), a.target, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	old := open(t, t.Context(), m, a.target, a.password)
	other := open(t, t.Context(), m, b.target, b.password)
	cleanup := m.Retire(a.target, pending.Generation)
	fresh := open(t, t.Context(), m, a.target, a.password)
	cleanup()
	m.Retire(a.target, pending.Generation)()
	if _, err = pending.Open(a.password, accept); err == nil {
		t.Fatal("pending generation revived")
	}
	ended(t, old)
	echo(t, other, "b")
	echo(t, fresh, "a")
}
