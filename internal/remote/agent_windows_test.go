package remote

import (
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/agenttest"
	"golang.org/x/crypto/ssh/agent"
)

// Use only an in-memory keyring on an isolated local named pipe.
func startAgent(t *testing.T) agent.Agent {
	t.Helper()
	listener := agenttest.Listen(t)
	ring := agent.NewKeyring()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			c.SetDeadline(time.Now().Add(5 * time.Second))
			agent.ServeAgent(ring, c)
			c.Close()
		}
	}()
	t.Cleanup(func() { <-done })
	return ring
}

func TestAgentPipe(t *testing.T) {
	if got, err := agentPipe(""); err != nil || got != openSSHAgent {
		t.Fatal("missing default Windows OpenSSH endpoint", err)
	}
	for _, path := range []string{`\\server\pipe\agent`, `C:\agent`, `\\.\pipe\..\agent`, `\\.\pipe\`} {
		if _, err := agentPipe(path); err != errAgent {
			t.Fatal("unexpected agent endpoint", err)
		}
	}
}
