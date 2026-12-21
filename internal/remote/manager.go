// Package remote manages the interactive SSH connections used by terminal tabs.
package remote

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const maxPendingSetups = 8

var errSetupBusy = errors.New("too many pending SSH sessions on this connection")

type Manager struct {
	dir        string
	keys       keyLoader
	mu         sync.Mutex
	transports map[Target]*transport
	tests      map[*probe]context.CancelFunc
	closed     bool
}

// A transport is one generation of a profile and its connection settings.
// Manager.mu protects the map, client and counts, never SSH I/O.
type transport struct {
	listeners   sync.WaitGroup
	remoteBinds map[string]bool // includes late SSH replies after local cancellation
	ctx         context.Context
	cancel      context.CancelFunc
	dialing     chan struct{}
	client      *link
	refs        int // includes pending opens
	pending     int // setup workers, including any still blocked after cancellation
}

func New(dir string) *Manager {
	return &Manager{
		dir:        dir,
		keys:       keyLoader{slots: make(chan struct{}, 2), decrypt: ssh.ParsePrivateKeyWithPassphrase},
		transports: make(map[Target]*transport),
		tests:      make(map[*probe]context.CancelFunc),
	}
}

func (m *Manager) Connected(t Target) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.transports[t]
	return p != nil && p.client != nil
}

func (m *Manager) Disconnect(id string) {
	m.RetireProfile(id)()
}

// RetireProfile revokes every generation and probe synchronously. The caller
// runs the returned network cleanup away from the UI thread.
func (m *Manager) RetireProfile(id string) func() {
	return m.disconnect(func(t Target) bool { return t.ID == id })
}

func (m *Manager) Close() {
	m.disconnect(nil)()
}

func (m *Manager) disconnect(match func(Target) bool) func() {
	m.mu.Lock()
	if match == nil {
		m.closed = true
	}
	for test, cancel := range m.tests {
		if match == nil || match(test.target) {
			cancel()
		}
	}
	var clients []*transport
	for t, p := range m.transports {
		if match == nil || match(t) {
			delete(m.transports, t)
			p.cancel()
			if p.client != nil {
				clients = append(clients, p)
			}
		}
	}
	m.mu.Unlock()
	return func() {
		var wg sync.WaitGroup
		for _, p := range clients {
			wg.Go(p.closeAfterListeners)
		}
		wg.Wait()
	}
}

type probe struct{ target Target }

// Test authenticates a fresh route without reserving a shell, borrowing a
// transport or making the probe available for reuse.
func (m *Manager) Test(parent context.Context, t Target, p Prompts) error {
	if err := parent.Err(); err != nil {
		return err
	}
	if err := Validate(t); err != nil {
		return err
	}
	if m.dir == "" {
		return errTrustFile
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return net.ErrClosed
	}
	ctx, cancel := context.WithCancel(parent)
	test := &probe{t}
	m.tests[test] = cancel
	m.mu.Unlock()
	defer cancel()
	c, err := m.dial(ctx, t, p)
	if c != nil {
		c.Close()
	}
	m.mu.Lock()
	delete(m.tests, test)
	m.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// release removes only the exact generation that issued the reference.
// A dead connection drops all its references, even if tabs remain open.
func (m *Manager) release(t Target, p *transport, dead bool) {
	m.mu.Lock()
	if m.transports[t] != p {
		m.mu.Unlock()
		return
	}
	p.refs--
	if !dead && p.refs > 0 {
		m.mu.Unlock()
		return
	}
	delete(m.transports, t)
	p.cancel()
	c := p.client
	m.mu.Unlock()
	if c != nil {
		c.Close()
	}
}

// Open holds a reference from before dialing until cancellation, Close or
// remote exit. confirm receives the host:port and SHA256 fingerprint.
func (m *Manager) Open(ctx context.Context, t Target, secret string, confirm func(context.Context, string, string) bool, cols, rows int) (*Shell, error) {
	r, err := m.Reserve(ctx, t, cols, rows)
	if err != nil {
		return nil, err
	}
	return r.Open(secret, confirm)
}

// Generation identifies a single transport, including pending channel opens.
type Generation struct{ p *transport }

// Retire removes only this generation synchronously. Run the returned
// network cleanup outside the UI thread.
func (m *Manager) Retire(t Target, g Generation) func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.transports[t]; p != nil && p == g.p {
		delete(m.transports, t)
		p.cancel()
		if p.client != nil {
			return p.closeAfterListeners
		}
	}
	return func() {}
}

type Reservation struct {
	Generation
	m          *Manager
	ctx        context.Context
	t          Target
	cols, rows int
	once       *sync.Once
}

// Reserve takes one setup slot. Always call Open once, even after cancellation.
func (m *Manager) Reserve(ctx context.Context, t Target, cols, rows int) (Reservation, error) {
	if err := ctx.Err(); err != nil {
		return Reservation{}, err
	}
	if t.ID == "" {
		return Reservation{}, errors.New("invalid SSH target ID")
	}
	if !validSize(cols, rows) {
		return Reservation{}, errors.New("invalid terminal size")
	}
	r, err := m.reserve(ctx, t)
	r.cols, r.rows = cols, rows
	return r, err
}

func (m *Manager) reserve(ctx context.Context, t Target) (Reservation, error) {
	return m.hold(ctx, t, true)
}

// Only shell and SFTP setup use pending session slots. A batch of
// listeners holds references without consuming shell setup capacity.
func (m *Manager) hold(ctx context.Context, t Target, session bool) (Reservation, error) {
	if err := Validate(t); err != nil {
		return Reservation{}, err
	}
	if m.dir == "" {
		return Reservation{}, errTrustFile
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Reservation{}, net.ErrClosed
	}
	p := m.transports[t]
	if p == nil {
		lifetime, cancel := context.WithCancel(context.Background())
		p = &transport{ctx: lifetime, cancel: cancel, dialing: make(chan struct{}, 1)}
		m.transports[t] = p
	}
	if session && p.pending >= maxPendingSetups {
		m.mu.Unlock()
		return Reservation{}, errSetupBusy
	}
	if session {
		p.pending++
	}
	p.refs++
	m.mu.Unlock()

	return Reservation{Generation{p}, m, ctx, t, 0, 0, new(sync.Once)}, nil
}

func (r Reservation) Open(secret string, confirm func(context.Context, string, string) bool) (*Shell, error) {
	return r.OpenWith(Prompts{Trust: confirm, Secret: func(_ context.Context, _ Endpoint, jump bool) (string, error) {
		if jump {
			return "", errPrompt
		}
		return secret, nil
	}})
}

// OpenWith consumes this reservation once, including on cancellation.
func (r Reservation) OpenWith(prompts Prompts) (shell *Shell, err error) {
	err = net.ErrClosed
	r.once.Do(func() { shell, err = r.open(prompts) })
	return
}

func (r Reservation) open(prompts Prompts) (*Shell, error) {
	m, ctx, t, p, cols, rows := r.m, r.ctx, r.t, r.p, r.cols, r.rows
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(p.ctx, func() { cancel(context.Canceled) })
	s := &Shell{release: func() {
		stop()
		cancel(context.Canceled)
		m.release(t, p, false)
	}}

	// NewSession cannot be interrupted before the server answers without
	// dropping sibling channels. Retain its setup slot until all I/O ends.
	// A canceled caller still releases its reference so the last tab can
	// close the transport and unblock all remaining workers.
	done := make(chan struct{})
	var setupErr error
	finish := func() {
		m.mu.Lock()
		p.pending--
		m.mu.Unlock()
	}
	go func() {
		client, err := m.connect(ctx, t, p, prompts)
		if err == nil {
			timer := time.AfterFunc(t.endpoint().timeout(), func() { cancel(context.DeadlineExceeded) })
			s.details = client.details
			err = s.start(ctx, client.Client, cols, rows)
			if !timer.Stop() {
				err = context.DeadlineExceeded
			}
		}
		setupErr = err
		close(done)
	}()
	var err error
	select {
	case <-done:
		err = setupErr
	case <-ctx.Done():
	}
	if ctx.Err() != nil {
		err = ctx.Err()
		if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			err = context.DeadlineExceeded
		}
	} else if p.ctx.Err() != nil {
		err = net.ErrClosed
	}
	if err != nil {
		// Drop the reference immediately. Closing an accepted channel can
		// block on the shared SSH writer. Keep its setup slot until both
		// the worker and that close finish, without closing a sibling.
		session := s.detach()
		go func() {
			if session != nil {
				session.Close()
			}
			<-done
			finish()
		}()
		return nil, err
	}
	finish()
	go func() {
		stop := context.AfterFunc(ctx, func() { s.Close() })
		s.session.Wait()
		stop()
		s.Close()
	}()
	return s, nil
}

func (m *Manager) connect(ctx context.Context, t Target, p *transport, prompts Prompts) (*link, error) {
	// Only one opener authenticates. If it fails, a waiting opener may
	// make its own attempt with its own credentials and cancellation.
	select {
	case p.dialing <- struct{}{}:
		defer func() { <-p.dialing }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	m.mu.Lock()
	c := p.client
	m.mu.Unlock()
	if ctx.Err() != nil || p.ctx.Err() != nil {
		return nil, context.Canceled
	}
	if c != nil {
		return c, nil
	}
	c, err := m.dial(ctx, t, prompts)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.transports[t] != p || ctx.Err() != nil {
		m.mu.Unlock()
		c.Close()
		return nil, context.Canceled
	}
	p.client = c
	m.mu.Unlock()
	go func() {
		c.Wait()
		m.release(t, p, true)
	}()
	return c, nil
}

type Shell struct {
	details string
	mu      sync.Mutex
	writeMu sync.Mutex // SSH channels support only one writer at a time.
	session *ssh.Session
	closed  bool
	release func()
	in      io.Writer
	out     io.Reader
}

// Details reports the opening handshake, including each hop if present.
func (s *Shell) Details() string { return s.details }

func (s *Shell) start(ctx context.Context, c *ssh.Client, cols, rows int) error {
	session, err := c.NewSession()
	if err != nil {
		return errors.New("SSH session unavailable")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		session.Close()
		return net.ErrClosed
	}
	s.session = session
	s.mu.Unlock()

	s.in, err = session.StdinPipe()
	if err == nil {
		s.out, err = session.StdoutPipe()
	}
	if err != nil {
		return errors.New("SSH terminal streams unavailable")
	}
	if session.RequestPty("xterm-256color", rows, cols, ssh.TerminalModes{}) != nil {
		return errors.New("SSH terminal request failed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if session.Shell() != nil {
		return errors.New("SSH shell request failed")
	}
	return nil
}

func (s *Shell) Read(b []byte) (int, error) {
	n, err := s.out.Read(b)
	if err != nil && err != io.EOF {
		return n, io.ErrClosedPipe
	}
	return n, err
}

func (s *Shell) Write(b []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	n, err := s.in.Write(b)
	if err != nil {
		return n, io.ErrClosedPipe
	}
	return n, nil
}

func (s *Shell) Resize(cols, rows int) error {
	if !validSize(cols, rows) {
		return errors.New("invalid terminal size")
	}
	if s.session.WindowChange(rows, cols) != nil {
		return io.ErrClosedPipe
	}
	return nil
}

func (s *Shell) detach() *ssh.Session {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	session := s.session
	s.mu.Unlock()
	s.release()
	return session
}

func (s *Shell) Close() error {
	if session := s.detach(); session != nil {
		session.Close()
	}
	return nil
}
