package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

func TestNativeLibrary(t *testing.T) {
	path := os.Getenv("MYGO_GHOSTTY_VT")
	if path == "" {
		t.Skip("requires the candidate library")
	}
	b, err := os.ReadFile(path)
	if err != nil || filepath.Base(path) != nativeLibrary || fmt.Sprintf("%x", sha256.Sum256(b)) != nativeDigest {
		t.Fatal("unexpected terminal library", err)
	}
	if err = terminal.Load(); err != nil {
		t.Fatal(err)
	}
}
