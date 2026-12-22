package localpty

import (
	"bytes"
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

func TestWindowsShellSelection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("USERPROFILE", dir)
	candidates := []string{filepath.Join(dir, "pwsh.exe"), filepath.Join(dir, "powershell.exe"), filepath.Join(dir, "cmd.exe")}
	for i := len(candidates) - 1; i >= 0; i-- {
		if err := os.WriteFile(candidates[i], nil, 0600); err != nil {
			t.Fatal(err)
		}
		path, _, _, err := firstShell(dir, candidates...)
		if err != nil || path != candidates[i] {
			t.Fatalf("unexpected shell %q: %v", path, err)
		}
	}
	if _, _, _, err := Resolve("cmd.exe", ""); err == nil {
		t.Fatal("relative program accepted")
	}
	if _, _, _, err := Resolve(filepath.Join(dir, "missing.exe"), dir); err == nil {
		t.Fatal("explicit unavailable shell replaced")
	}
	if _, _, _, err := Resolve("", candidates[0]); err == nil {
		t.Fatal("file accepted as directory")
	}
	if path, wd, _, err := Resolve(candidates[0], ""); err != nil || path != candidates[0] || wd != dir {
		t.Fatal("explicit program or default home ignored")
	}
	if s, err := Start(candidates[0], dir, 80, 24); err == nil {
		s.Close()
		t.Fatal("invalid executable launched")
	}
}

const helperFlag = "-test.run=^TestConPTYHelper$"
const fixtureArg = "自定义 \"quoted\" \\"

// The test binary itself supplies an interactive program and a second process.
// No installed shell profiles or user startup scripts are involved.
func TestConPTYHelper(t *testing.T) {
	if len(os.Args) != 4 || os.Args[1] != helperFlag || os.Args[2] != "--" {
		return
	}
	if os.Args[3] == "child" {
		time.Sleep(30 * time.Second)
		return
	}
	wd, err := os.Stat(".")
	want, homeErr := os.Stat(os.Getenv("USERPROFILE"))
	if err != nil || homeErr != nil || !os.SameFile(wd, want) || os.Args[3] != fixtureArg {
		os.Exit(2)
	}
	checkSize := func(cols, rows int16) bool {
		var info windows.ConsoleScreenBufferInfo
		if windows.GetConsoleScreenBufferInfo(windows.Handle(os.Stdout.Fd()), &info) != nil {
			return false
		}
		return info.Window.Right-info.Window.Left+1 == cols && info.Window.Bottom-info.Window.Top+1 == rows
	}
	if !checkSize(80, 24) {
		os.Exit(3)
	}
	child := exec.Command(os.Args[0], helperFlag, "--", "child")
	if child.Start() != nil {
		os.Exit(4)
	}
	if os.WriteFile("child.tmp", []byte(strconv.Itoa(child.Process.Pid)), 0600) != nil ||
		os.Rename("child.tmp", "ready") != nil {
		os.Exit(5)
	}

	var cmd string
	if _, err := fmt.Fscan(os.Stdin, &cmd); err != nil || cmd != "finish" {
		os.Exit(6)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !checkSize(113, 31) {
		if time.Now().After(deadline) {
			os.Exit(7)
		}
		time.Sleep(10 * time.Millisecond)
	}
	fmt.Println("CONPTY_OK")
	os.Exit(23)
}

func TestConPTY(t *testing.T) {
	for _, action := range []string{"exit", "close"} {
		t.Run(action, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "工作 目录")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("USERPROFILE", dir)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			s, err := StartArgs(exe, []string{helperFlag, "--", fixtureArg}, dir, 80, 24)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := s.Close(); err != nil {
					t.Error(err)
				}
			})
			deadline := time.After(10 * time.Second)
			var pid uint64
			for pid == 0 {
				select {
				case <-s.done:
					t.Fatalf("test program exited early (%d)", s.Wait())
				case <-deadline:
					t.Fatal("waiting for test program")
				case <-time.After(20 * time.Millisecond):
					if raw, err := os.ReadFile(filepath.Join(dir, "ready")); err == nil {
						pid, err = strconv.ParseUint(string(raw), 10, 32)
						if err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			child, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(child)
			if action == "exit" {
				if s.Resize(0, 1) == nil || s.Resize(1, 32768) == nil {
					t.Fatal("invalid size accepted")
				}
				if err := s.Resize(113, 31); err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(s, "finish\r"); err != nil {
					t.Fatal(err)
				}
				select {
				case <-s.done:
				case <-time.After(10 * time.Second):
					t.Fatal("waiting for exit")
				}
				if code := s.Wait(); code != 23 || s.Wait() != code {
					t.Fatalf("unexpected exit %d", s.Wait())
				}
				data, err := io.ReadAll(s)
				if err != nil || !bytes.Contains(data, []byte("CONPTY_OK")) {
					t.Fatal("lost final output", err)
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if state, err := windows.WaitForSingleObject(child, 3000); err != nil || state != windows.WAIT_OBJECT_0 {
				t.Fatal("child still active", err)
			}
			if err := s.Resize(80, 24); err == nil {
				t.Fatal("closed console resized")
			}
		})
	}
}
