// Package agenttest provides isolated SSH agent endpoints for tests.
package agenttest

import (
	"context"
	"crypto/rand"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func Socket(t *testing.T) string {
	return `\\.\pipe\hoptern-agent-` + rand.Text()
}

type Listener struct {
	ctx  context.Context
	name string
	mu   sync.Mutex
	next windows.Handle
}

func (l *Listener) create(flags uint32) error {
	name, err := windows.UTF16PtrFromString(l.name)
	if err != nil {
		return err
	}
	l.next, err = windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|flags,
		windows.PIPE_REJECT_REMOTE_CLIENTS, windows.PIPE_UNLIMITED_INSTANCES, 65536, 65536, 0, nil)
	return err
}

func Listen(t *testing.T) *Listener {
	t.Helper()
	l := &Listener{ctx: t.Context(), name: Socket(t)}
	if err := l.create(windows.FILE_FLAG_FIRST_PIPE_INSTANCE); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		windows.CloseHandle(l.next)
	})
	t.Setenv("SSH_AUTH_SOCK", l.name)
	return l
}

func (l *Listener) Accept() (*os.File, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ctx.Err(); err != nil {
		return nil, err
	}
	h := l.next
	var op windows.Overlapped
	err := windows.ConnectNamedPipe(h, &op)
	if err == windows.ERROR_IO_PENDING {
		ctx, cancel := context.WithTimeout(l.ctx, 10*time.Second)
		defer cancel()
		done := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			windows.CancelIoEx(h, &op)
			close(done)
		})
		var n uint32
		err = windows.GetOverlappedResult(h, &op, &n, true)
		if !stop() {
			<-done
		}
	}
	if err != nil && err != windows.ERROR_PIPE_CONNECTED {
		return nil, err
	}
	// Keep one instance available even between successive handshakes.
	if err := l.create(0); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), l.name), nil
}
