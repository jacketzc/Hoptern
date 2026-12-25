package remote

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/jacketzc/Hoptern/internal/sftptest"
)

func TestOpenSSHCopyData(t *testing.T) {
	server := sftptest.OpenSSHServer()
	if _, err := os.Stat(server); err != nil {
		t.Skip("OpenSSH SFTP server not installed")
	}
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dest")
	data := bytes.Repeat([]byte("sample"), 20000)
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	copyOnce := func() error {
		cmd := exec.CommandContext(t.Context(), server)
		cmd.Dir = dir
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		err = serverCopy(struct {
			io.Reader
			io.Writer
		}{out, in}, src, dst, int64(len(data)))
		in.Close()
		if e := cmd.Wait(); e != nil {
			t.Fatal(e)
		}
		return err
	}
	if err := copyOnce(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copyOnce(); err == nil {
		t.Fatal("replaced existing file")
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(data, got) {
		t.Fatal("server copy mismatch")
	}
}
