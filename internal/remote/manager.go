// Package remote manages the interactive SSH connections used by terminal tabs.
package remote

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"

	"golang.org/x/crypto/ssh"
)

const maxPendingSetups = 8

var errSetupBusy = errors.New("too many pending SSH sessions on this connection")

type Target struct {
	ID, Host, User, KeyPath string
	Port                    int
}

type Manager struct {
	dir        string
	mu         sync.Mutex
	transports map[Target]*transport
	closed     bool
}

// A transport is one generation of a profile and its connection settings.
// Manager.mu protects the map, client and counts, never SSH I/O.
type transport struct {
	ctx     context.Context
	cancel  context.CancelFunc
	dialing chan struct{}
	client  *ssh.Client
	refs    int // includes pending opens
	pending int // setup workers, including any still blocked after cancellation
}

func New(dir string) *Manager {
	return &Manager{dir: dir, transports: make(map[Target]*transport)}
}

func (m *Manager) Connected(t Target) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.transports[t]
	return p != nil && p.client != nil
}

func (m *Manager) Disconnect(id string) {
	m.disconnect(func(t Target) bool { return t.ID == id })
}

func (m *Manager) Close() {
	m.disconnect(nil)
}

func (m *Manager) disconnect(match func(Target) bool) {
	m.mu.Lock()
	if match == nil {
		m.closed = true
	}
	var clients []*ssh.Client
	for t, p := range m.transports {
		if match == nil || match(t) {
			delete(m.transports, t)
			p.cancel()
			if p.client != nil {
				clients = append(clients, p.client)
			}
		}
	}
	m.mu.Unlock()
	for _, c := range clients {
		c.Close()
	}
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
		if c := p.client; c != nil {
			return func() { c.Close() }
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
	if err := validate(t, cols, rows); err != nil {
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
	if p.pending >= maxPendingSetups {
		m.mu.Unlock()
		return Reservation{}, errSetupBusy
	}
	p.pending++
	p.refs++
	m.mu.Unlock()

	return Reservation{Generation{p}, m, ctx, t, cols, rows, new(sync.Once)}, nil
}

func (r Reservation) Open(secret string, confirm func(context.Context, string, string) bool) (shell *Shell, err error) {
	err = net.ErrClosed
	r.once.Do(func() { shell, err = r.open(secret, confirm) })
	return
}

func (r Reservation) open(secret string, confirm func(context.Context, string, string) bool) (*Shell, error) {
	m, ctx, t, p, cols, rows := r.m, r.ctx, r.t, r.p, r.cols, r.rows
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.ctx, cancel)
	s := &Shell{release: func() {
		stop()
		cancel()
		m.release(t, p, false)
	}}

	// NewSession cannot be interrupted before the server answers without
	// dropping sibling channels. Only the worker can free its setup slot.
	// A canceled caller still releases its reference so the last tab can
	// close the transport and unblock all remaining workers.
	result := make(chan error, 1)
	go func() {
		client, err := m.connect(ctx, t, p, secret, confirm)
		if err == nil {
			err = s.start(client, cols, rows)
		}
		m.mu.Lock()
		p.pending--
		m.mu.Unlock()
		result <- err
	}()
	var err error
	select {
	case err = <-result:
	case <-ctx.Done():
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	} else if p.ctx.Err() != nil {
		err = net.ErrClosed
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	go func() {
		stop := context.AfterFunc(ctx, func() { s.Close() })
		s.session.Wait()
		stop()
		s.Close()
	}()
	return s, nil
}

func (m *Manager) connect(ctx context.Context, t Target, p *transport, secret string, confirm func(context.Context, string, string) bool) (*ssh.Client, error) {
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
	c, err := dial(ctx, m.dir, t, secret, confirm)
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
	mu      sync.Mutex
	writeMu sync.Mutex // SSH channels support only one writer at a time.
	session *ssh.Session
	closed  bool
	release func()
	in      io.Writer
	out     io.Reader
}

func (s *Shell) start(c *ssh.Client, cols, rows int) error {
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

func (s *Shell) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	session := s.session
	s.mu.Unlock()
	s.release()
	if session != nil {
		session.Close()
	}
	return nil
}
