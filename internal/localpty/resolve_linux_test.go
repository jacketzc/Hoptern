package localpty

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestA5Resolve(t *testing.T) {
	dir := isolatedHome(t)
	t.Setenv("SHELL", "/nonexistent")
	login := accountShell(strings.NewReader("x:x:42:12::/:/bin/false\ny:x:43:12::/:/bin/sh\n"), 43)
	if login != "/bin/sh" {
		t.Fatal("wrong account shell")
	}
	path, wd, warning, err := resolveDefault(login, dir)
	if err != nil || path != login || wd != dir || warning != "" {
		t.Fatal("valid account shell rejected")
	}
	for _, invalid := range []string{"", "/missing", "/bin/false", "/usr/sbin/nologin"} {
		path, _, warning, err := resolveDefault(invalid, dir)
		if err != nil || warning == "" || checkShell(path) != nil {
			t.Fatal("expected a usable fallback and warning")
		}
	}

	plain := filepath.Join(dir, "not executable")
	if err := os.WriteFile(plain, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"sh", " ", dir, plain, plain + ".missing", "/bin/sh -c exit"} {
		if _, _, _, err := Resolve(invalid, ""); err == nil {
			t.Fatal("invalid explicit shell accepted")
		}
	}
	for _, invalid := range []string{plain, plain + ".missing"} {
		if _, _, _, err := Resolve("/bin/sh", invalid); err == nil {
			t.Fatal("invalid directory accepted")
		}
	}

	path, wd, warning, err = Resolve("/bin/sh", "")
	if err != nil || path != "/bin/sh" || wd != dir || warning != "" {
		t.Fatal("explicit shell or default home ignored")
	}
}

func TestA5DirectExecAndRecovery(t *testing.T) {
	dir := isolatedHome(t)
	workdir := filepath.Join(dir, "work ; space")
	if err := os.Mkdir(workdir, 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "shell ; touch UNEXPECTED")
	if err := os.WriteFile(script, []byte("invalid executable format"), 0700); err != nil {
		t.Fatal(err)
	}
	if s, err := Start(script, dir, 80, 24); err == nil {
		s.Close()
		t.Fatal("exec failure not reported")
	}
	if err := os.WriteFile(script, []byte(`#!/bin/sh
[ "$#" = 0 ] && [ "$PWD" = "$HOME/work ; space" ] && [ "$TERM" = xterm-256color ] &&
[ -t 0 ] && [ -t 1 ] && [ -t 2 ] || exit 1
printf FINAL >&2
exit 23
`), 0700); err != nil {
		t.Fatal(err)
	}
	path, wd, warning, err := Resolve(script, workdir)
	if err != nil || path != script || wd != workdir || warning != "" {
		t.Fatal("explicit executable rejected")
	}
	s := startTestShell(t, path, wd)
	// Even the last bytes of a very short-lived executable must survive Wait.
	waitCode(t, s, 23)
	if string(drain(t, s)) != "FINAL" {
		t.Fatal("lost final output")
	}
	if _, err := os.Stat(filepath.Join(workdir, "UNEXPECTED")); !os.IsNotExist(err) {
		t.Fatal("shell path was interpreted as a command")
	}
}
