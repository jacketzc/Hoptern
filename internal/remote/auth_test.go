package remote

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func withPassword(password string) Prompts {
	return Prompts{Trust: accept, Secret: func(context.Context, Endpoint, bool) (string, error) { return password, nil }}
}

func openWith(t *testing.T, m *Manager, target Target, p Prompts) *Shell {
	t.Helper()
	r, err := m.Reserve(t.Context(), target, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.OpenWith(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// Keep the Unix socket name short even with a long disk-backed TMPDIR.
func agentSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hoptern-agent-")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "agent.sock")
	t.Cleanup(func() { os.Remove(socket); os.Remove(dir) })
	return socket
}

// Use a dedicated foreground OpenSSH agent.
func tempAgent(t *testing.T, keys ...any) []string {
	t.Helper()
	t.Setenv("SSH_AUTH_SOCK", "")
	bin, err := exec.LookPath("ssh-agent")
	if err != nil {
		t.Skip("OpenSSH ssh-agent unavailable")
	}
	socket := agentSocket(t)
	cmd := exec.Command(bin, "-D", "-a", socket)
	cmd.Env = []string{"HOME=" + filepath.Dir(socket)}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	var conn net.Conn
	eventually(t, func() bool {
		conn, err = net.Dial("unix", socket)
		return err == nil
	})
	defer conn.Close()
	client := agent.NewClient(conn)
	var want []string
	for _, key := range keys {
		if err := client.Add(agent.AddedKey{PrivateKey: key, Comment: rand.Text()}); err != nil {
			t.Fatal(err)
		}
		s, err := ssh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, ssh.FingerprintSHA256(s.PublicKey()))
	}
	t.Setenv("SSH_AUTH_SOCK", socket)
	got, err := AgentIdentities(t.Context())
	if err != nil || !slices.Equal(got, want) {
		t.Fatal("agent list", err)
	}
	return got
}

func TestAgentSelection(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	target := p.target
	target.Auth = "agent"
	t.Setenv("SSH_AUTH_SOCK", "")
	if _, err := AgentIdentities(t.Context()); !errors.Is(err, errAgent) {
		t.Fatal("missing agent", err)
	}
	if err := m.Test(t.Context(), target, withPassword(p.password)); !errors.Is(err, errAgent) {
		t.Fatal("agent fallback", err)
	}
	other, _ := identity(t)
	ids := tempAgent(t, other, p.identity)
	target.AgentFingerprint = ids[1]
	s := openWith(t, m, target, Prompts{Trust: accept})
	echo(t, s, "agent")
	if !strings.Contains(s.Details(), ids[1]) || strings.Contains(s.Details(), ids[0]) {
		t.Fatal("wrong agent signer")
	}
	target.AgentFingerprint = ids[0]
	if err := m.Test(t.Context(), target, withPassword(p.password)); err == nil {
		t.Fatal("selected rejected key fell back")
	}
	target.AgentFingerprint = "SHA256:missing"
	if err := m.Test(t.Context(), target, withPassword(p.password)); !errors.Is(err, errIdentity) {
		t.Fatal("missing identity", err)
	}
	if p.passwords.Load() != 0 || m.Connected(target) {
		t.Fatal("wrong authentication reused")
	}
}

func interactivePeer(p *peer) {
	cfg := *p.host.Load()
	cfg.KeyboardInteractiveCallback = func(meta ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		first, err := ask(meta.User(), "round one", []string{"user", "code"}, []bool{true, false})
		if err != nil || !slices.Equal(first, []string{meta.User(), p.password}) {
			return nil, errors.New("rejected")
		}
		second, err := ask(meta.User(), "round two", []string{"again"}, []bool{false})
		if err != nil || !slices.Equal(second, []string{p.password}) {
			return nil, errors.New("rejected")
		}
		return nil, nil
	}
	p.host.Store(&cfg)
}

func TestInteractiveRounds(t *testing.T) {
	p := newPeer(t)
	interactivePeer(p)
	m := manager(t, t.TempDir())
	target := p.target
	target.Auth = "interactive"
	var calls atomic.Int32
	prompts := withPassword(p.password)
	prompts.Challenge = func(_ context.Context, e Endpoint, jump bool, name, instruction string, q []string, echo []bool) ([]string, error) {
		if jump || e != target.endpoint() || name != target.User {
			t.Error("challenge source")
		}
		if calls.Add(1) == 1 {
			if instruction != "round one" || !slices.Equal(q, []string{"user", "code"}) || !slices.Equal(echo, []bool{true, false}) {
				t.Error("first round")
			}
			return []string{name, p.password}, nil
		}
		if instruction != "round two" || !slices.Equal(q, []string{"again"}) || !slices.Equal(echo, []bool{false}) {
			t.Error("second round")
		}
		return []string{p.password}, nil
	}
	s := openWith(t, m, target, prompts)
	echo(t, s, "interactive")
	if calls.Load() != 2 || strings.Contains(s.Details(), p.password) {
		t.Fatal("interactive details")
	}
	for _, cause := range []error{nil, context.Canceled, errors.New(p.password)} {
		prompts.Challenge = func(context.Context, Endpoint, bool, string, string, []string, []bool) ([]string, error) {
			return []string{target.User, rand.Text()}, cause
		}
		err := m.Test(t.Context(), target, prompts)
		if err == nil || strings.Contains(err.Error(), p.password) || (cause == context.Canceled && !errors.Is(err, cause)) {
			t.Fatal("challenge rejection or cancellation")
		}
	}
	if p.passwords.Load() != 0 {
		t.Fatal("password fallback")
	}
}

func TestConcurrentPromptDisconnect(t *testing.T) {
	p := newPeer(t)
	interactivePeer(p)
	m := manager(t, t.TempDir())
	target := p.target
	target.Auth = "interactive"
	entered := make(chan struct{}, 3)
	release := make(chan struct{})
	defer close(release)
	prompts := Prompts{Trust: accept, Challenge: func(ctx context.Context, _ Endpoint, _ bool, _, _ string, _ []string, _ []bool) ([]string, error) {
		entered <- struct{}{}
		<-release // simulate a dialog still queued after cancellation
		return nil, ctx.Err()
	}}
	done := make(chan error, 3)
	for range 2 {
		r, err := m.Reserve(t.Context(), target, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _, err := r.OpenWith(prompts); done <- err }()
	}
	go func() { done <- m.Test(t.Context(), target, prompts) }()
	receive(t, entered)
	receive(t, entered)
	m.Disconnect(target.ID)
	for range 3 {
		if err := receive(t, done); err == nil {
			t.Fatal("canceled challenge continued")
		}
	}
	eventually(t, func() bool { return p.active.Load() == 0 })
	if p.connections.Load() != 2 || len(entered) != 0 {
		t.Fatal("duplicate prompt")
	}
}

func TestPeerDisconnectDuringChallenge(t *testing.T) {
	p := newPeer(t)
	interactivePeer(p)
	m := manager(t, t.TempDir())
	target := p.target
	target.Auth = "interactive"
	entered := make(chan struct{})
	exited := make(chan struct{})
	prompts := Prompts{Trust: accept, Challenge: func(ctx context.Context, _ Endpoint, _ bool, _, _ string, _ []string, _ []bool) ([]string, error) {
		close(entered)
		<-ctx.Done()
		close(exited)
		return nil, ctx.Err()
	}}
	done := make(chan error, 1)
	go func() { done <- m.Test(t.Context(), target, prompts) }()
	receive(t, entered)
	(*p.latest.Load()).Close()
	receive(t, exited)
	if err := receive(t, done); !errors.Is(err, errNetwork) {
		t.Fatal("remote disconnect", err)
	}
}

func TestNoUnauthenticatedSuccess(t *testing.T) {
	p := newPeer(t)
	cfg := *p.host.Load()
	cfg.NoClientAuth = true
	p.host.Store(&cfg)
	m := manager(t, t.TempDir())
	if err := m.Test(t.Context(), p.target, withPassword(p.password)); !errors.Is(err, errAuth) {
		t.Fatal("server skipped requested authentication", err)
	}
	eventually(t, func() bool { return p.active.Load() == 0 })
}

func TestCancelUnresponsiveAgent(t *testing.T) {
	socket := agentSocket(t)
	t.Setenv("SSH_AUTH_SOCK", socket)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetDeadline(time.Now().Add(3 * time.Second))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := AgentIdentities(ctx); done <- err }()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	var request [5]byte
	if _, err := io.ReadFull(conn, request[:]); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal("agent cancellation", err)
	}
	if _, err := io.Copy(io.Discard, conn); err != nil {
		t.Fatal("agent socket leaked", err)
	}
}
