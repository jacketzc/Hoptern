package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jacketzc/Hoptern/internal/winfile"
	"golang.org/x/sys/windows"
)

func TestWindowsBrowserIdentity(t *testing.T) {
	name := filepath.Join(t.TempDir(), "同名.txt")
	if err := os.WriteFile(name, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	reader, err := winfile.Open(name, windows.FILE_GENERIC_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	original, err := localEntryInfo(name)
	if err != nil {
		t.Fatal(err)
	}
	e := fileEntry{original, name}
	if err := checkFileEntry(nil, e); err != nil {
		t.Fatal(err)
	}
	// Keep the old object open and replace its name with an equally sized
	// file with the exact same timestamp. Only its identity distinguishes it.
	if err := os.Rename(name, name+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("b"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(name, original.ModTime(), original.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := checkFileEntry(nil, e); !errors.Is(err, errStaleEntry) {
		t.Fatal("replacement accepted", err)
	}
}
