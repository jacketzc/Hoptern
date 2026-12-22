package remote

import (
	"net"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/jacketzc/Hoptern/internal/agenttest"
	"golang.org/x/crypto/ssh/agent"
)

// Use a dedicated foreground OpenSSH agent.
func startAgent(t *testing.T) agent.Agent {
	t.Helper()
	t.Setenv("SSH_AUTH_SOCK", "")
	bin, err := exec.LookPath("ssh-agent")
	if err != nil {
		t.Skip("OpenSSH ssh-agent unavailable")
	}
	socket := agenttest.Socket(t)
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
	t.Cleanup(func() { conn.Close() })
	t.Setenv("SSH_AUTH_SOCK", socket)
	return agent.NewClient(conn)
}
