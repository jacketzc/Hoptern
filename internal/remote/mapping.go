package remote

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jacketzc/Hoptern/internal/profile"
)

// A Mapping owns one reference from reservation through listener cleanup.
// The UI reserves synchronously so disconnect also catches queued starts.
type Mapping struct {
	Generation
	Active, Up, Down        atomic.Int64
	Listening, TargetFailed atomic.Bool
}

var ErrMappingLost = errors.New("mapping transport lost")
var ErrRemoteListen = errors.New("remote listener denied or unavailable")

// Registration and removal from the transport map share Manager.mu. Once
// detached, allow cancel-tcpip-forward a short grace period before hard close.
func (p *transport) closeAfterListeners() {
	timer := time.AfterFunc(time.Second, p.client.Close)
	p.listeners.Wait()
	timer.Stop()
	p.client.Close()
}

func (m *Manager) StartMapping(ctx context.Context, t Target, r profile.Mapping, prompts Prompts, changed func()) (*Mapping, <-chan error, error) {
	if !r.Valid() || t.ID != r.ProfileID {
		return nil, nil, profile.Invalid
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	res, err := m.hold(ctx, t, false)
	if err != nil {
		return nil, nil, err
	}
	f := &Mapping{Generation: res.Generation}
	done := make(chan error, 1)
	go func() {
		done <- f.run(res, r, prompts, changed)
		close(done)
	}()
	return f, done, nil
}

func (f *Mapping) run(res Reservation, r profile.Mapping, prompts Prompts, changed func()) error {
	m, t, p := res.m, res.t, res.p
	ctx, cancel := context.WithCancel(res.ctx)
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	defer cancel()
	defer m.release(t, p, false)
	c, err := m.connect(ctx, t, p, prompts)
	prompts = Prompts{}
	m.mu.Lock()
	if err == nil && (ctx.Err() != nil || m.transports[t] != p) {
		err = context.Canceled
	}
	var address string
	if err == nil && r.Kind == profile.Remote {
		address = (&net.TCPAddr{IP: net.ParseIP(r.ListenIP), Port: r.Port}).String()
		if p.remoteBinds == nil {
			p.remoteBinds = make(map[string]bool)
		}
		if p.remoteBinds[address] {
			err = ErrRemoteListen
		} else {
			p.remoteBinds[address] = true
			p.listeners.Add(1)
		}
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}

	// x/crypto/ssh global requests cannot be canceled individually. Leave
	// the worker responsible for late replies, including closing a late bind.
	// Keep its address reserved until cleanup, but bound the caller's wait.
	ready := make(chan struct{})
	done := make(chan error, 1)
	timeout := t.endpoint().timeout()
	go func() {
		err := f.listen(ctx, c, r, timeout, ready, cancel, changed)
		if r.Kind == profile.Remote {
			m.mu.Lock()
			delete(p.remoteBinds, address)
			m.mu.Unlock()
			p.listeners.Done()
		}
		done <- err
	}()
	select {
	case <-ready:
	case <-ctx.Done():
	case <-time.After(timeout):
		cancel()
	}
	select {
	case err = <-done:
	case <-ctx.Done():
		select {
		case err = <-done:
		case <-time.After(time.Second):
			f.Listening.Store(false)
			if r.Kind == profile.Remote {
				return ErrRemoteCancel
			}
			return ctx.Err()
		}
	}
	if err == ErrRemoteCancel {
		return err
	}
	if p.ctx.Err() != nil {
		return ErrMappingLost
	}
	if res.ctx.Err() != nil {
		return context.Canceled
	}
	return err
}

func (f *Mapping) listen(ctx context.Context, c *link, r profile.Mapping, timeout time.Duration, ready chan<- struct{}, cancel context.CancelFunc, changed func()) error {
	defer cancel()
	var err error
	var l net.Listener
	if r.Kind == profile.Remote {
		// Wait for the response even when stopped so a late remote bind
		// is canceled before reuse. Disconnect bounds this wait.
		select {
		case c.global <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		if ctx.Err() != nil {
			<-c.global
			return ctx.Err()
		}
		l, err = c.ListenTCP(&net.TCPAddr{IP: net.ParseIP(r.ListenIP), Port: r.Port})
		<-c.global
		if err != nil {
			return ErrRemoteListen
		}
	} else {
		l, err = (&net.ListenConfig{}).Listen(ctx, "tcp", r.Listen())
		if err != nil {
			return err
		}
	}
	close(ready)
	closed := make(chan error, 1)
	context.AfterFunc(ctx, func() {
		if r.Kind == profile.Remote {
			// Cancellation still needs its turn, even after the UI stops
			// waiting. Closing the transport unblocks any earlier request.
			c.global <- struct{}{}
			defer func() { <-c.global }()
		}
		closed <- l.Close()
	})
	if ctx.Err() == nil {
		f.Listening.Store(true)
		changed()
	}
	var wg sync.WaitGroup
	// Drain queued forwarded-tcpip requests until Close unblocks Accept.
	// Leaving a full delivery queue can block the SSH forward list lock.
	for {
		in, e := l.Accept()
		if e != nil {
			err = e
			break
		}
		if ctx.Err() != nil {
			in.Close()
			continue
		}
		wg.Go(func() { f.serve(ctx, c, in, r, timeout, changed) })
	}
	f.Listening.Store(false)
	cancel()
	closeErr := <-closed
	wg.Wait()
	if closeErr != nil && r.Kind == profile.Remote {
		return ErrRemoteCancel
	}
	return err
}

var ErrRemoteCancel = errors.New("remote listener cancellation unconfirmed")

func (f *Mapping) serve(ctx context.Context, c *link, in net.Conn, r profile.Mapping, timeout time.Duration, changed func()) {
	closeIn := context.AfterFunc(ctx, func() { in.Close() })
	defer closeIn()
	defer in.Close()
	target := r.Target()
	if r.Kind == profile.SOCKS {
		in.SetDeadline(time.Now().Add(timeout))
		var err error
		target, err = socksTarget(in)
		if err != nil {
			return
		}
	}
	dial, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out net.Conn
	var err error
	if r.Kind == profile.Remote {
		out, err = (&net.Dialer{}).DialContext(dial, "tcp", target)
	} else {
		out, err = c.DialContext(dial, "tcp", target)
	}
	cancel()
	if err != nil {
		if ctx.Err() == nil && !f.TargetFailed.Swap(true) {
			changed()
		}
		if r.Kind == profile.SOCKS {
			socksReply(in, 5)
		}
		return
	}
	closeOut := context.AfterFunc(ctx, func() { out.Close() })
	defer closeOut()
	defer out.Close()
	if f.TargetFailed.Swap(false) {
		changed()
	}
	if r.Kind == profile.SOCKS {
		if socksReply(in, 0) != nil {
			return
		}
		in.SetDeadline(time.Time{})
	}
	f.Active.Add(1)
	defer f.Active.Add(-1)
	// Up always means traffic from the local side to the SSH server.
	local, remote := in, out
	if r.Kind == profile.Remote {
		local, remote = out, in
	}
	var wg sync.WaitGroup
	pump := func(dst, src net.Conn, total *atomic.Int64) {
		_, err := io.Copy(countWriter{dst, total}, src)
		if half, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
			if half.CloseWrite() == nil {
				return
			}
		}
		dst.Close()
		src.Close()
	}
	wg.Go(func() { pump(remote, local, &f.Up) })
	pump(local, remote, &f.Down)
	wg.Wait()
}

type countWriter struct {
	w     io.Writer
	total *atomic.Int64
}

func (w countWriter) Write(b []byte) (int, error) {
	n, err := w.w.Write(b)
	w.total.Add(int64(n))
	return n, err
}
