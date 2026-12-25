package localpty

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func gitFixture(t *testing.T, root string) string {
	t.Helper()
	for _, name := range []string{"bin/bash.exe", "cmd/git.exe", "usr/bin/bash.exe", "usr/bin/msys-2.0.dll", "etc/profile"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, "bin", "bash.exe")
}

func TestGitBashDiscovery(t *testing.T) {
	dir := t.TempDir()
	portable := filepath.Join(dir, "便携 Git")
	explicit := gitFixture(t, portable)
	registered := filepath.Join(dir, "registered")
	first := gitFixture(t, registered)
	common := filepath.Join(dir, "Programs", "Git")
	second := gitFixture(t, common)
	onPath := filepath.Join(dir, "installed")
	third := gitFixture(t, onPath)
	t.Setenv("PATH", filepath.Join(onPath, "cmd"))
	reg := func() []string { return []string{filepath.Join(dir, "missing"), registered} }
	defaults := func() []string { return []string{common} }
	unexpected := func() []string { t.Fatal("looked past higher priority choice"); return nil }
	if findGitBash(explicit, unexpected) != explicit || findGitBash("", reg, unexpected) != first {
		t.Fatal("explicit or registry priority")
	}
	if err := os.Remove(filepath.Join(registered, "cmd", "git.exe")); err != nil {
		t.Fatal(err)
	}
	if findGitBash("", reg, defaults, unexpected) != second || findGitBash("", reg, installedGitRoots) != third {
		t.Fatal("common or PATH priority")
	}
	for _, name := range []string{first, "bash.exe", filepath.Join(portable, "usr", "bin", "bash.exe"), filepath.Join(portable, "git-bash.exe"), filepath.Join(dir, "System32", "bash.exe")} {
		if findGitBash(name, unexpected) != "" {
			t.Fatal("foreign or incomplete shell accepted")
		}
	}
	t.Setenv("PATH", dir)
	if findGitBash("", reg, installedGitRoots) != "" {
		t.Fatal("missing installation resolved")
	}
}

// Run a copy of the test binary as the launcher. Only the test's synthetic
// installation receives this command line. Report via files, never PTY logs.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "--login" && os.Args[2] == "-i" && os.Getenv("HOPTERN_BASH_FIXTURE") == os.Args[0] {
		if os.Getenv("CHERE_INVOKING") != "1" || os.Getenv("HOPTERN_BASH_UNICODE") != "测试" {
			os.Exit(2)
		}
		child := exec.Command(os.Args[0], helperFlag, "--", "child")
		if child.Start() != nil || os.WriteFile("child.tmp", []byte(strconv.Itoa(child.Process.Pid)), 0600) != nil || os.Rename("child.tmp", "ready") != nil {
			os.Exit(3)
		}
		var line string
		if _, err := fmt.Fscan(os.Stdin, &line); err != nil || line != "finish" {
			os.Exit(4)
		}
		os.Exit(23)
	}
	os.Exit(m.Run())
}

func waitGitFile(t *testing.T, sh *Shell, file string) []byte {
	t.Helper()
	timeout := time.After(15 * time.Second)
	for {
		select {
		case <-sh.done:
			t.Fatalf("shell exited before ready (%d)", sh.Wait())
		case <-timeout:
			t.Fatal("shell did not report readiness in the requested directory")
		case <-time.After(20 * time.Millisecond):
			if b, err := os.ReadFile(file); err == nil && len(b) != 0 {
				return b
			}
		}
	}
}

func TestGitBashConPTY(t *testing.T) {
	path := gitFixture(t, filepath.Join(t.TempDir(), "便携 Git"))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil || os.WriteFile(path, data, 0700) != nil {
		t.Fatal("cannot create Git Bash fixture")
	}
	t.Setenv("HOPTERN_BASH_FIXTURE", path)
	t.Setenv("HOPTERN_BASH_UNICODE", "测试")
	t.Setenv("chere_invoking", "parent")
	open := func() (*Shell, windows.Handle) {
		dir := filepath.Join(t.TempDir(), "中文 目录")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		sh, err := StartGitBash(path, dir, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sh.Close() })
		pid, err := strconv.ParseUint(string(waitGitFile(t, sh, filepath.Join(dir, "ready"))), 10, 32)
		if err != nil {
			t.Fatal(err)
		}
		child, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { windows.CloseHandle(child) })
		return sh, child
	}
	one, first := open()
	two, second := open()
	if os.Getenv("CHERE_INVOKING") != "parent" {
		t.Fatal("changed global environment")
	}
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}
	if state, err := windows.WaitForSingleObject(first, 3000); err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatal("closed tab left a child running", err)
	}
	if state, err := windows.WaitForSingleObject(second, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) {
		t.Fatal("second job interrupted", err)
	}
	if _, err := io.WriteString(two, "finish\r"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-two.done:
		if two.Wait() != 23 {
			t.Fatal("second shell lost input")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second shell did not exit")
	}
}

// HOPTERN_TEST_GIT_BASH accepts "auto" or the full path of a trusted
// Git for Windows bin/bash.exe, including a PortableGit extraction.
func TestGitBashInstalled(t *testing.T) {
	choice := os.Getenv("HOPTERN_TEST_GIT_BASH")
	if choice == "" {
		t.Skip("set HOPTERN_TEST_GIT_BASH to auto or a trusted Git for Windows launcher")
	}
	if choice == "auto" {
		choice = ""
	}
	path := GitBashPath(choice)
	if path == "" {
		t.Fatal("Git for Windows not found")
	}
	home := t.TempDir()
	for _, key := range []string{"USERPROFILE", "HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, home)
	}
	for _, key := range []string{"BASH_ENV", "ENV", "PROMPT_COMMAND", "CDPATH"} {
		t.Setenv(key, "")
	}
	t.Setenv("HISTFILE", "/dev/null")
	dir := filepath.Join(home, "初始 目录")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sh, err := StartGitBash(path, dir, 120, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	go io.Copy(io.Discard, sh)
	if _, err := io.WriteString(sh, "shopt -q login_shell && [[ $- == *i* ]] && git --version >/dev/null && printf 中文 > 验证.tmp && mv 验证.tmp ready\r"); err != nil {
		t.Fatal(err)
	}
	if string(waitGitFile(t, sh, filepath.Join(dir, "ready"))) != "中文" {
		t.Fatal("Git Bash Unicode round trip")
	}
}
