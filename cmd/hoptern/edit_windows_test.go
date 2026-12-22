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
