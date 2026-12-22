package localpty

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var _ io.ReadWriteCloser = (*Shell)(nil)

func isolatedHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		t.Setenv(key, dir)
	}
	for _, key := range []string{"HISTFILE", "ENV", "BASH_ENV", "INPUTRC"} {
		t.Setenv(key, os.DevNull)
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("LC_ALL", "C")
	t.Setenv("PS1", "test> ")
	t.Setenv("PROMPT_COMMAND", "")
	return dir
}

func startTestShell(t *testing.T, path, dir string) *Shell {
	t.Helper()
	s, err := Start(path, dir, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func send(t *testing.T, s *Shell, input string) {
	t.Helper()
	if _, err := io.WriteString(s, input); err != nil {
		t.Fatal(err)
	}
}

func until(t *testing.T, s *Shell, marker string) string {
	t.Helper()
	if err := s.master.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	defer s.master.SetReadDeadline(time.Time{})
	var out strings.Builder
	buf := make([]byte, 1024)
	for out.Len() < 65536 {
		n, err := s.Read(buf)
		out.Write(buf[:n])
		if strings.Contains(out.String(), marker) {
			return out.String()
		}
		if err != nil {
			t.Fatalf("missing PTY marker %q: %v", marker, err)
		}
	}
	t.Fatal("unexpected volume of PTY data")
	return ""
}

func interactive(t *testing.T, dir string) *Shell {
	t.Helper()
	s := startTestShell(t, "/bin/sh", dir)
	until(t, s, "test> ")
	send(t, s, "stty -echo\n")
	until(t, s, "test> ")
	return s
}

func drain(t *testing.T, s *Shell) []byte {
	t.Helper()
	timer := time.AfterFunc(5*time.Second, func() { s.Close() })
	defer timer.Stop()
	data, err := io.ReadAll(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.master.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Error("PTY still open after EOF")
	}
	return data
}

func waitCode(t *testing.T, s *Shell, want int) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(4 * time.Second):
		t.Fatal("shell not reaped")
	}
	if code := s.Wait(); code != want || s.Wait() != code {
		t.Fatalf("exit status %d, want %d on both waits", code, want)
	}
}

func TestA4IndependentTerminals(t *testing.T) {
	dir := isolatedHome(t)
	a, b := interactive(t, dir), interactive(t, dir)
	for _, s := range []*Shell{a, b} {
		send(t, s, "stty size\n")
		until(t, s, "24 80\r\n")
	}
	if err := a.Resize(120, 35); err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]int{{0, 1}, {1, -1}, {65536, 1}, {1, 65536}} {
		if err := a.Resize(size[0], size[1]); err == nil {
			t.Fatal("invalid size accepted")
		}
	}
	send(t, a, "label=first; stty size\n")
	until(t, a, "35 120\r\n")
	send(t, b, "label=other; stty size\n")
	until(t, b, "24 80\r\n")

	send(t, a, "/bin/sh -c 'echo RUNNING; read token; echo READY-$token; exec sleep 60'\n")
	until(t, a, "RUNNING\r\n")
	send(t, a, "\x1a") // Ctrl+Z
	until(t, a, "test> ")
	send(t, a, "fg\n")
	// The shell can print the fg command before assigning the foreground
	// process group. Confirm the resumed job can read before sending SIGINT.
	until(t, a, "sleep 60")
	send(t, a, "again\n")
	until(t, a, "READY-again\r\n")
	send(t, a, "\x03") // Ctrl+C
	until(t, a, "test> ")
	send(t, a, "echo \"$label:$?\"; exit 37\n")
	if !bytes.Contains(drain(t, a), []byte("first:130")) {
		t.Fatal("foreground interrupt or shell state lost")
	}
	waitCode(t, a, 37)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	send(t, b, "echo \"$label\"\n")
	until(t, b, "other\r\n")
	send(t, b, "\x04") // Ctrl+D
	drain(t, b)
	waitCode(t, b, 0)

	reopened := interactive(t, dir)
	send(t, reopened, "echo \"fresh-${label:-empty}\"; exit\n")
	if !bytes.Contains(drain(t, reopened), []byte("fresh-empty")) {
		t.Fatal("reopened shell inherited old commands")
	}
	waitCode(t, reopened, 0)
}

func TestA4DrainOutput(t *testing.T) {
	dir := isolatedHome(t)
	data := bytes.Repeat([]byte("0123456789abcdef"), 32768)
	if err := os.WriteFile(filepath.Join(dir, "payload"), data, 0600); err != nil {
		t.Fatal(err)
	}
	s := interactive(t, dir)
	send(t, s, "cat payload; printf END; exit 19\n")
	if !bytes.Equal(drain(t, s), append(data, "END"...)) {
		t.Fatal("truncated or corrupted output")
	}
	waitCode(t, s, 19)
}

func TestStartArgs(t *testing.T) {
	dir := isolatedHome(t)
	s, err := StartArgs("/bin/sh", []string{"-c", `printf '%s' "$1"`, "sh", "中文 ; $HOME"}, dir, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if string(drain(t, s)) != "中文 ; $HOME" {
		t.Fatal("argument was reinterpreted")
	}
	waitCode(t, s, 0)
}
