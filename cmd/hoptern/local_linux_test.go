package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/jacketzc/Hoptern/internal/localpty"
)

// Exercise the shipped VT library without opening a desktop window.
func TestLocalTerminalStream(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("set MYGO_GHOSTTY_VT to the verified build library")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HISTFILE", "/dev/null")
	t.Setenv("ENV", "")
	t.Setenv("BASH_ENV", "")
	sh, err := localpty.Start("/bin/sh", home, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	term, err := terminal.New(terminal.Options{Conn: sh, NoExitMessage: true, NoClipboardWrite: true, ClipboardRead: terminal.ClipboardDeny})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(95, 33)
	term.Send([]byte("printf '%s%s\\n' product fixture; exit 7\r"))
	select {
	case <-term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("terminal did not drain")
	}
	if sh.Wait() != 7 || !strings.Contains(term.Text(), "productfixture") {
		t.Fatal("lost first input, exit code or final output")
	}
}
