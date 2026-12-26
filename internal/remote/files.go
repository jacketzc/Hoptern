package remote

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// FilePool owns a separate set of SSH generations. The admission lock orders
// reservation against explicit disconnect, including callers waiting to dial.
type FilePool struct {
	manager *Manager
	mu      sync.Mutex
	blocked map[string]bool
}

func NewFilePool(dir string) *FilePool {
	return &FilePool{manager: New(dir), blocked: make(map[string]bool)}
}

func (f *FilePool) Allow(id string) {
	f.mu.Lock()
	delete(f.blocked, id)
	f.mu.Unlock()
}

// Block retires all generations before returning their network cleanup.
func (f *FilePool) Block(id string) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blocked[id] = true
	return f.manager.disconnect(func(t Target) bool { return t.ID == id })
}

func (f *FilePool) Close() { f.manager.Close() }

// SupportsHardlink reports the optional exclusive link operation used
// for regular-file moves and server-side copies.
func SupportsHardlink(c *sftp.Client) bool {
	if c == nil {
		return false
	}
	v, ok := c.HasExtension("hardlink@openssh.com")
	return ok && v == "1"
}

func SupportsPosixRename(c *sftp.Client) bool {
	if c == nil {
		return false
	}
	v, ok := c.HasExtension("posix-rename@openssh.com")
	return ok && v == "1"
}

type FileSession struct {
	Client           *sftp.Client
	Unix             bool
	HostKey, JumpKey string
	Done             <-chan struct{}
	Release          func()
	CopyData         func(source, partial string, length int64) error
}

func (f *FilePool) Open(parent context.Context, t Target, prompts Prompts) (FileSession, error) {
	f.mu.Lock()
	if f.blocked[t.ID] || t.ID == "" || parent.Err() != nil {
		f.mu.Unlock()
		return FileSession{}, context.Canceled
	}
	m := f.manager
	r, err := m.reserve(parent, t)
	f.mu.Unlock()
	if err != nil {
		return FileSession{}, err
	}
	p := r.p
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(p.ctx, cancel)
	release := sync.OnceFunc(func() {
		stop()
		cancel()
		m.release(t, p, false)
	})
	type result struct {
		session FileSession
		err     error
	}
	ready := make(chan result)
	go func() {
		defer func() { m.mu.Lock(); p.pending--; m.mu.Unlock() }()
		var s FileSession
		l, err := m.connect(ctx, t, p, prompts)
		if err == nil {
			timer := time.AfterFunc(t.endpoint().timeout(), cancel)
			s, err = openSubsystem(ctx, l, release)
			timer.Stop()
		}
		select {
		case ready <- result{s, err}:
		case <-ctx.Done():
		}
	}()
	select {
	case res := <-ready:
		if res.err == nil && ctx.Err() == nil && p.ctx.Err() == nil {
			return res.session, nil
		}
		release()
		if errors.Is(res.err, errNetwork) {
			return FileSession{}, net.ErrClosed
		}
		if res.err != nil {
			return FileSession{}, res.err
		}
		return FileSession{}, net.ErrClosed
	case <-ctx.Done():
		release()
		if parent.Err() != nil {
			return FileSession{}, parent.Err()
		}
		if p.ctx.Err() != nil {
			return FileSession{}, net.ErrClosed
		}
		return FileSession{}, context.DeadlineExceeded
	}
}

// Close the channel, not just its stdin, on cancellation. A blocked channel
// open retains one bounded setup slot until the server replies or SSH closes.
func openSubsystem(ctx context.Context, l *link, release func()) (FileSession, error) {
	ch, requests, err := l.OpenChannel("session", nil)
	if err != nil {
		return FileSession{}, errors.New("SSH file channel unavailable")
	}
	go ssh.DiscardRequests(requests)
	stop := context.AfterFunc(ctx, func() { ch.Close() })
	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
	if !ok || err != nil {
		stop()
		ch.Close()
		return FileSession{}, errors.New("SFTP subsystem unavailable")
	}
	client, err := sftp.NewClientPipe(ch, ch, sftp.UseConcurrentReads(false))
	if err != nil {
		stop()
		ch.Close()
		return FileSession{}, errors.New("SFTP initialization failed")
	}
	done := make(chan struct{})
	go func() {
		client.Wait()
		close(done)
		release()
	}()
	s := FileSession{Client: client, HostKey: l.fingerprint, Done: done, Release: release}
	s.Unix = unixServer(string(l.ServerVersion()))
	if version, ok := client.HasExtension("copy-data"); ok && version == "1" {
		slot := make(chan struct{}, 1)
		s.CopyData = func(source, partial string, length int64) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			select {
			case slot <- struct{}{}:
			default:
				return errSetupBusy
			}
			return copyOnLink(ctx, l, source, partial, length, slot)
		}
	}
	if l.jump != nil {
		s.JumpKey = l.jump.fingerprint
	}
	return s, nil
}

// Only use an explicit platform in the authenticated SSH identification.
// Generic OpenSSH and SFTP extensions are also available on Windows.
func unixServer(version string) bool {
	version = strings.ToLower(version)
	if strings.Contains(version, "windows") {
		return false
	}
	_, comment, ok := strings.Cut(version, " ")
	if !ok {
		return false
	}
	platform, _, _ := strings.Cut(strings.TrimSpace(comment), " ")
	name, release, tagged := strings.Cut(platform, "-")
	if tagged && (release == "" || release[0] < '0' || release[0] > '9') {
		return false
	}
	switch name {
	case "linux", "ubuntu", "debian", "freebsd", "openbsd", "netbsd", "darwin", "macos", "unix":
		return true
	}
	return false
}
