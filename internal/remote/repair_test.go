package remote

import (
	"context"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/agenttest"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func TestMixedAgentAlgorithmOrder(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	key, _ := rsaIdentity(t)
	ids := tempAgent(t, key, p.identity)
	target := p.target
	target.Auth = "agent"
	target.Algorithms[4] = strings.Join([]string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoED25519, ssh.KeyAlgoRSASHA256}, ",")
	verified := make(chan string, 1)
	for _, tc := range []struct {
		algorithms []string
		want       string
		index      int
	}{
		{[]string{ssh.KeyAlgoRSASHA256, ssh.KeyAlgoED25519}, ssh.KeyAlgoED25519, 1},
		{[]string{ssh.KeyAlgoED25519, ssh.KeyAlgoRSASHA512}, ssh.KeyAlgoRSASHA512, 0},
		{[]string{ssh.KeyAlgoRSASHA256}, ssh.KeyAlgoRSASHA256, 0},
	} {
		t.Run(tc.want, func(t *testing.T) {
			cfg := *p.host.Load()
			cfg.PublicKeyAuthAlgorithms = tc.algorithms
			cfg.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }
			cfg.VerifiedPublicKeyCallback = func(_ ssh.ConnMetadata, k ssh.PublicKey, _ *ssh.Permissions, alg string) (*ssh.Permissions, error) {
				verified <- alg + " " + ssh.FingerprintSHA256(k)
				return nil, nil
			}
			p.host.Store(&cfg)
			s := openWith(t, m, target, Prompts{Trust: accept})
			want := tc.want + " " + ids[tc.index]
			if receive(t, verified) != want || !strings.Contains(s.Details(), want) {
				t.Fatal("wrong signature or agent identity")
			}
		})
	}
}

// This isolated protocol peer deliberately ignores the requested RSA flag.
type faultyAgent struct {
	agent.ExtendedAgent
	refuse      bool
	requests    atomic.Int32
	wrongFormat atomic.Bool
}

func (a *faultyAgent) SignWithFlags(key ssh.PublicKey, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	a.requests.Add(1)
	if flags != agent.SignatureFlagRsaSha512 || a.refuse {
		return nil, errors.New("refused")
	}
	sig, err := a.ExtendedAgent.SignWithFlags(key, data, agent.SignatureFlagRsaSha256)
	if err == nil && sig.Format == ssh.KeyAlgoRSASHA256 {
		a.wrongFormat.Store(true)
	}
	return sig, err
}

func TestFaultyAgent(t *testing.T) {
	key, _ := rsaIdentity(t)
	for _, mode := range []string{"format", "refused"} {
		t.Run(mode, func(t *testing.T) {
			p := newPeer(t)
			m := manager(t, t.TempDir())
			a := &faultyAgent{ExtendedAgent: agent.NewKeyring().(agent.ExtendedAgent), refuse: mode == "refused"}
			for _, k := range []any{key, p.identity} {
				if err := a.Add(agent.AddedKey{PrivateKey: k}); err != nil {
					t.Fatal(err)
				}
			}
			l := agenttest.Listen(t)
			closed := make(chan error, 1)
			go func() {
				c, err := l.Accept()
				if err == nil {
					defer c.Close()
					c.SetDeadline(time.Now().Add(5 * time.Second))
					err = agent.ServeAgent(a, c)
				}
				closed <- err
			}()
			var signed atomic.Int32
			cfg := *p.host.Load()
			cfg.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }
			// Accepted unsigned queries skip AuthLogCallback. A signed
			// request, including a mismatched RSA format, reaches it.
			cfg.AuthLogCallback = func(_ ssh.ConnMetadata, method string, _ error) {
				if method == "publickey" {
					signed.Add(1)
				}
			}
			p.host.Store(&cfg)
			target := p.target
			target.Auth = "agent"
			target.Algorithms[4] = ssh.KeyAlgoRSASHA512 + "," + ssh.KeyAlgoED25519
			if err := m.Test(t.Context(), target, withPassword(p.password)); !errors.Is(err, errAgent) {
				t.Fatal("agent error", err)
			}
			if err := receive(t, closed); !errors.Is(err, io.EOF) {
				t.Fatal("agent connection not closed", err)
			}
			eventually(t, func() bool { return p.active.Load() == 0 })
			if a.requests.Load() != 1 || a.wrongFormat.Load() != (mode == "format") || signed.Load() != 0 || p.passwords.Load() != 0 {
				t.Fatal("agent failure escaped or retried")
			}
		})
	}
}

// Gate only the client write after the server has accepted the second
// channel and received its PTY request. A channel close must use this path.
type gatedWriter struct {
	net.Conn
	hold    atomic.Bool
	blocked chan struct{}
	resume  chan struct{}
}

func (c *gatedWriter) Write(data []byte) (int, error) {
	if c.hold.Swap(false) {
		close(c.blocked)
		<-c.resume
	}
	return c.Conn.Write(data)
}

func TestBlockedChannelCloseTimeout(t *testing.T) {
	p := newPeer(t)
	m := manager(t, t.TempDir())
	target := p.target
	target.Timeout = 1
	conn, err := net.Dial("tcp", target.endpoint().address())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	wire := &gatedWriter{Conn: conn, blocked: make(chan struct{}), resume: make(chan struct{})}
	c, chans, reqs, err := ssh.NewClientConn(wire, target.endpoint().address(), &ssh.ClientConfig{
		User: target.User, Auth: []ssh.AuthMethod{ssh.Password(p.password)}, HostKeyCallback: ssh.FixedHostKey(p.signer.PublicKey()),
	})
	if err != nil {
		t.Fatal(err)
	}
	r, err := m.Reserve(t.Context(), target, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	r.p.client = &link{Client: ssh.NewClient(c, chans, reqs), done: make(chan struct{})}
	m.mu.Unlock()
	sibling, err := r.OpenWith(Prompts{})
	if err != nil {
		t.Fatal(err)
	}
	defer sibling.Close()
	unblock := sync.OnceFunc(func() { close(wire.resume) })
	defer unblock()
	receive(t, p.terminals)
	p.holdPTY.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := m.Open(t.Context(), target, "", nil, 80, 24)
		done <- err
	}()
	receive(t, p.terminals)
	wire.hold.Store(true)
	receive(t, wire.blocked)
	if err := receive(t, done); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("channel timeout", err)
	}
	pending := func() int { m.mu.Lock(); defer m.mu.Unlock(); return r.p.pending }
	if pending() != 1 {
		t.Fatal("cleanup released its slot while blocked")
	}
	unblock()
	eventually(t, func() bool { return pending() == 0 })
	echo(t, sibling, "alive")
	if p.connections.Load() != 1 {
		t.Fatal("shared connection replaced")
	}
}

// Hold decryption at a known point after reading an encrypted key and
// collecting its passphrase. No assumptions about bcrypt speed are needed.
func TestProbeDuringKeyDecryption(t *testing.T) {
	p := newPeer(t)
	pass := rand.Text()
	block, err := ssh.MarshalPrivateKeyWithPassphrase(p.identity, "", []byte(pass))
	if err != nil {
		t.Fatal(err)
	}
	target := p.target
	target.Auth = "key"
	target.KeyPath = filepath.Join(t.TempDir(), "test-key")
	if err := os.WriteFile(target.KeyPath, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	var queries atomic.Int32
	cfg := *p.host.Load()
	cfg.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
		queries.Add(1)
		return nil, nil
	}
	p.host.Store(&cfg)
	for _, mode := range []string{"timeout", "cancel", "close"} {
		t.Run(mode, func(t *testing.T) {
			m := manager(t, t.TempDir())
			entered := make(chan struct{})
			resume := make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			decrypted := make(chan error, 1)
			m.keys.decrypt = func(data, secret []byte) (ssh.Signer, error) {
				close(entered)
				<-resume
				s, err := ssh.ParsePrivateKeyWithPassphrase(data, secret)
				decrypted <- err
				return s, err
			}
			probe := target
			if mode == "timeout" {
				probe.Timeout = 1
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- m.Test(ctx, probe, withPassword(pass)) }()
			receive(t, entered)
			want := context.Canceled
			switch mode {
			case "timeout":
				want = context.DeadlineExceeded
			case "cancel":
				cancel()
			case "close":
				m.Close()
			}
			if err := receive(t, done); !errors.Is(err, want) {
				t.Fatal("probe cancellation", err)
			}
			eventually(t, func() bool { return p.active.Load() == 0 })
			if len(m.tests) != 0 || len(m.keys.slots) != 1 {
				t.Fatal("probe or key worker accounting")
			}
			release()
			// Cancellation was checked above. Allow the CPU-bound bcrypt
			// worker to drain under race instrumentation on shared runners.
			select {
			case err := <-decrypted:
				if err != nil {
					t.Fatal("synthetic key decryption failed")
				}
			case <-time.After(30 * time.Second):
				t.Fatal("key worker did not drain")
			}
			eventually(t, func() bool { return len(m.keys.slots) == 0 })
			if queries.Load() != 0 || p.passwords.Load() != 0 {
				t.Fatal("late result used for authentication")
			}
		})
	}
}
