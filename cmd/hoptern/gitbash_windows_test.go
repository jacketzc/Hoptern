package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestGitBashDuplicate(t *testing.T) {
	a, w := fixtureWindow(t)
	dir := t.TempDir()
	s := &a.data.Settings
	s.LocalShell, s.LocalDir, s.LocalArgs = filepath.Join(dir, "default.exe"), dir, []string{"unrelated"}
	s.GitBashPath = filepath.Join(dir, "便携 Git", "bin", "bash.exe")
	s.Keys = map[string]string{"gitBash": "Ctrl+Shift+G"}
	if validateKeys(s.Keys) != nil || validateKeys(map[string]string{"gitBash": "Ctrl+Shift+L"}) == nil {
		t.Fatal("binding validation")
	}
	if !a.shortcut(ui.Ctrl|ui.Shift, ui.KeyL) {
		t.Fatal("missing local command")
	}
	local := a.current.Peek()
	if local.local.gitBash || local.local.path != s.LocalShell || local.local.args[0] != "unrelated" {
		t.Fatal("changed default local shell")
	}
	if !a.shortcut(ui.Ctrl|ui.Shift, ui.KeyG) {
		t.Fatal("missing Git Bash shortcut")
	}
	first := a.current.Peek()
	if !first.local.gitBash || first.title() != "Git Bash" || first.local.path != s.GitBashPath || first.local.dir != dir || len(first.local.args) != 0 {
		t.Fatal("Git Bash inherited ordinary shell arguments or ordinal")
	}
	s.GitBashPath = filepath.Join(dir, "replacement.exe")
	a.reopen(first, false)
	second := a.current.Peek()
	if second == first || second.local == first.local || second.title() != "Git Bash · 2" || !second.local.gitBash || second.local.path != first.local.path {
		t.Fatal("duplicate lost its independent launch configuration")
	}
	mappingWait(t, w, func() bool { return first.failed.Peek() && second.failed.Peek() })
	if first.term != nil || !strings.Contains(first.state.Peek(), "Invalid Git Bash path") {
		t.Fatal("invalid path silently replaced")
	}
	a.closeTab(first)
	if a.duplicateLocal(first) != nil {
		t.Fatal("duplicated a closed source")
	}
	a.reopen(second, true)
	retry := a.current.Peek()
	if retry == second || retry.local.path != s.GitBashPath || retry.title() != "Git Bash · 2" {
		t.Fatal("retry ignored corrected path or changed number")
	}
	a.language.Set("zh")
	if !strings.Contains(a.gitBashError("", errGitBashPath), "未找到") || !strings.Contains(a.gitBashError("x", errGitBashPath), "路径无效") {
		t.Fatal("missing Chinese recovery instructions")
	}
}

func TestGitBashLiveDuplicate(t *testing.T) {
	path := os.Getenv("HOPTERN_TEST_GIT_BASH")
	if path == "" || os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires a trusted Git for Windows and verified terminal library")
	}
	if path == "auto" {
		path = ""
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HISTFILE", "/dev/null")
	t.Setenv("BASH_ENV", "")
	t.Setenv("ENV", "")
	a, w := fixtureWindow(t)
	a.data.Settings.GitBashPath, a.data.Settings.LocalDir = path, home
	a.gitBashTerminal()
	first := a.current.Peek()
	mappingWait(t, w, func() bool { return first.term != nil })
	a.data.Settings.GitBashPath = filepath.Join(home, "missing.exe")
	a.reopenAt(first, false, paneRight)
	second := a.current.Peek()
	if first.group == nil || first.group != second.group || first == second {
		t.Fatal("split did not create an independent Git Bash tab")
	}
	mappingWait(t, w, func() bool { return second.term != nil })
	if first.term == second.term || first.output == second.output || first.local.path == "" || first.local.path != second.local.path || second.title() != "Git Bash · 2" {
		t.Fatal("live duplicate did not retain its launcher and independent terminal")
	}
	a.closeTab(first)
	w.Frame()
	w.Type("exit 7")
	w.Key(0, ui.KeyEnter)
	mappingWait(t, w, func() bool { return second.failed.Peek() })
	if !strings.HasSuffix(second.state.Peek(), "exit 7") {
		t.Fatal("duplicate did not survive original tab")
	}
}
