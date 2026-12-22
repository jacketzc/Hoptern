// Package agenttest provides isolated SSH agent endpoints for tests.
package agenttest

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Keep the Unix socket name short even with a long disk-backed TMPDIR.
func Socket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hoptern-agent-")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "agent.sock")
	t.Cleanup(func() { os.Remove(socket); os.Remove(dir) })
	return socket
}

func Listen(t *testing.T) *net.UnixListener {
	t.Helper()
	name := Socket(t)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	l.SetDeadline(time.Now().Add(10 * time.Second))
	t.Setenv("SSH_AUTH_SOCK", name)
	return l
}
