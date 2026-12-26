package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

var (
	errNegotiation = errors.New("SSH algorithm negotiation failed")
	errNetwork     = errors.New("SSH network connection lost")
)

// The SSH reader closes the connection on a peer disconnect, even while
// authentication is waiting for input on a different goroutine.
type authConn struct {
	net.Conn
	cancel context.CancelCauseFunc
}

func (c authConn) Close() error {
	c.cancel(errNetwork)
	return c.Conn.Close()
}

// Each target transport owns its entire route. Closing the outer socket
// first also interrupts blocked direct-tcpip writes and pending handshakes.
type link struct {
	// SSH serializes reply-bearing global requests. Queue here first so a
	// waiting bind is cancelable and keepalive measures only its own reply.
	global chan struct{}
	*ssh.Client
	jump        *link
	details     string
	fingerprint string
	done        chan struct{}
	once        sync.Once
}

func (l *link) Close() {
	l.once.Do(func() {
		close(l.done)
		if l.jump != nil {
			l.jump.Close()
		}
		l.Client.Close()
	})
}

func (l *link) keepalive(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-l.done:
			return
		case <-ticker.C:
			select {
			case l.global <- struct{}{}:
			default:
				continue
			}
			// A negative reply also proves liveness. Bound the wait for
			// a missing reply without overlapping outstanding requests.
			timer := time.AfterFunc(interval, l.Close)
			_, _, err := l.SendRequest("keepalive@openssh.com", true, nil)
			stopped := timer.Stop()
			<-l.global
			if !stopped || err != nil {
				l.Close()
				return
			}
		}
	}
}

func (m *Manager) dial(ctx context.Context, t Target, p Prompts) (*link, error) {
	var jump *link
	var err error
	if t.Jump.ID != "" {
		jump, err = m.dialHop(ctx, t.Jump, p, true, nil)
		if err != nil {
			return nil, fmt.Errorf("SSH jump: %w", err)
		}
	}
	target, err := m.dialHop(ctx, t.endpoint(), p, false, jump)
	if err != nil {
		if jump != nil {
			jump.Close()
		}
		return nil, fmt.Errorf("SSH target: %w", err)
	}
	return target, nil
}

func (m *Manager) dialHop(parent context.Context, e Endpoint, p Prompts, isJump bool, jump *link) (*link, error) {
	l, err := m.handshake(parent, e, p, isJump, jump)
	rejected := e.method() == "password" && errors.Is(err, errAuth) ||
		e.method() == "key" && errors.Is(err, errPassphrase)
	if rejected && parent.Err() == nil && p.RetrySecret != nil && p.RetrySecret(e, isJump) {
		// Repeat only this leg, including host verification. Never replay
		// the other leg's input or reuse the rejected SSH connection.
		return m.handshake(parent, e, p, isJump, jump)
	}
	return l, err
}

func (m *Manager) handshake(parent context.Context, e Endpoint, p Prompts, isJump bool, jump *link) (*link, error) {
	ctx, cancel := context.WithTimeout(parent, e.timeout())
	defer cancel()
	algs, err := e.policy()
	if err != nil {
		return nil, err
	}
	addr := e.address()
	dialContext := (&net.Dialer{}).DialContext
	if jump != nil {
		dialContext = jump.DialContext
	}
	conn, err := dialContext(ctx, "tcp", addr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("cannot connect to SSH server: %w", errNetwork)
	}
	stop := context.AfterFunc(ctx, func() {
		if jump != nil {
			jump.Close()
		}
		conn.Close()
	})
	var fingerprint string
	trust := p.Trust
	confirm := func(ctx context.Context, host, fp string) bool {
		if trust == nil {
			return false
		}
		if isJump {
			host = "Jump: " + host
		}
		ok, _ := prompt(ctx, func() (bool, error) { return trust(ctx, host, fp), nil })
		return ok
	}
	authCtx, endAuth := context.WithCancelCause(ctx)
	defer endAuth(nil)
	auth := &authentication{keys: m.keys, ctx: authCtx, endpoint: e, jump: isJump, prompts: p, algorithms: algs[4]}
	cfg := &ssh.ClientConfig{
		Config:            ssh.Config{KeyExchanges: algs[0], Ciphers: algs[1], MACs: algs[2]},
		HostKeyAlgorithms: algs[3],
		User:              e.User,
		AuthCallback:      auth.choose,
		HostKeyCallback:   hostVerifier(ctx, m.dir, &fingerprint, confirm),
	}
	c, channels, requests, err := ssh.NewClientConn(authConn{conn, endAuth}, addr, cfg)
	if auth.closeAgent != nil {
		auth.closeAgent()
	}
	if !stop() || ctx.Err() != nil {
		conn.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, handshakeError(err, auth.attempted)
	}
	// The library probes "none" before calling AuthCallback. Do not
	// report success for a method that wasn't used.
	if !auth.attempted || ((e.method() == "key" || e.method() == "agent") && auth.signature == "") {
		c.Close()
		return nil, errAuth
	}
	l := &link{global: make(chan struct{}, 1), Client: ssh.NewClient(c, channels, requests), jump: jump, done: make(chan struct{})}
	l.fingerprint = fingerprint
	l.details = auth.details(c, fingerprint)
	// x/crypto retains a copy of ClientConfig for rekeying. Drop the
	// callbacks (including any captured M1 password) after authentication.
	*auth = authentication{}
	if jump != nil {
		l.details = jump.details + "\n\n" + l.details
	}
	if e.Keepalive > 0 {
		go l.keepalive(time.Duration(e.Keepalive) * time.Second)
	}
	return l, nil
}

func handshakeError(err error, attempted bool) error {
	// Only return local messages. Peer disconnects, prompts and agent
	// errors can include arbitrary data.
	for _, safe := range []error{
		context.Canceled, context.DeadlineExceeded, errChanged, errUntrusted, errTrustFile,
		errPrompt, errAgent, errIdentity, errSignature, errKey, errPassphrase, errAuth, errNetwork,
	} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	var mismatch *ssh.AlgorithmNegotiationError
	if errors.As(err, &mismatch) {
		return errNegotiation
	}
	var network net.Error
	if errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errNetwork
	}
	// Unlike transport mismatches the pinned library returns an untyped
	// error for a missing server-sig-algs intersection.
	if strings.HasPrefix(err.Error(), "ssh: handshake failed: ssh: no common public key signature algorithm,") {
		return errSignature
	}
	if attempted {
		return errAuth
	}
	return errors.New("SSH handshake failed")
}

func (a *authentication) details(c ssh.Conn, fp string) string {
	role := "Target"
	if a.jump {
		role = "Jump"
	}
	e := a.endpoint
	header := fmt.Sprintf("%s %s@%s\nHost fingerprint: %s\nAuthentication: %s", role, e.User, e.address(), fp, e.method())
	sig := a.signature
	if sig == "" {
		sig = "unavailable"
	}
	header += "\nPublic key signature: " + sig
	meta, ok := c.(ssh.AlgorithmsConnMetadata)
	if !ok {
		return header + "\nNegotiated algorithms unavailable"
	}
	algs := meta.Algorithms()
	direction := func(d ssh.DirectionAlgorithms) string {
		if d.MAC == "" {
			d.MAC = "AEAD (built-in integrity)"
		}
		return fmt.Sprintf("cipher %s, MAC %s", d.Cipher, d.MAC)
	}
	return fmt.Sprintf("%s\nKEX: %s\nHost key: %s\nClient → server: %s\nServer → client: %s", header, algs.KeyExchange, algs.HostKey, direction(algs.Write), direction(algs.Read))
}
