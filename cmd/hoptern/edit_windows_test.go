package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateEditDirectory(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "private")
	if err := privateEditDir(dir); err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp(dir, "working-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := privateEditDir(dir); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(parent, "ordinary")
	if err := os.Mkdir(shared, 0700); err != nil {
		t.Fatal(err)
	}
	if privateEditDir(shared) == nil {
		t.Fatal("accepted unprotected inherited permissions")
	}
}

func TestWindowsDefaultTextEditor(t *testing.T) {
	for _, tc := range []struct {
		name string
		exe  string
		ok   bool
	}{
		{"user choice", `C:\Program Files\Notepad++\notepad++.exe`, true},
		{"system choice", `C:\Windows\System32\NOTEPAD.EXE`, true},
		{"code", `D:\Tools\Code.exe`, true},
		{"no association", "", false},
		{"relative", `notepad.exe`, false},
		{"unc", `\\share\app\notepad.exe`, false},
		{"command", `"C:\Windows\notepad.exe" "%1"`, false},
		{"script", `C:\Tools\open.cmd`, false},
		{"interpreter", `C:\Windows\System32\cmd.exe`, false},
		{"launcher", `C:\Windows\explorer.exe`, false},
		{"unknown host", `C:\Tools\launcher.exe`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := defaultTextEditor(func(ext string) (string, error) {
				if ext != ".txt" {
					t.Fatalf("unexpected association %q", ext)
				}
				return tc.exe, nil
			})
			if tc.ok && (err != nil || got != tc.exe) || !tc.ok && (err == nil || got != "") {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
	if got, err := defaultTextEditor(func(string) (string, error) { return `C:\Windows\notepad.exe`, os.ErrNotExist }); err == nil || got != "" {
		t.Fatal("used fallback after query failure")
	}
}
