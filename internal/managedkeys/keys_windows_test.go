package managedkeys

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPublicationPinsKeyAndDirectory(t *testing.T) {
	root := t.TempDir()
	key, err := Create(root, []byte("synthetic"), func(Record) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	path := key.Path(root)
	dir := filepath.Dir(path)
	called := false
	err = Publish(root, []Record{key}, func() error {
		called = true
		if err := os.Rename(path, path+".moved"); err == nil {
			t.Fatal("renamed a pinned key")
		}
		if err := os.Rename(dir, dir+".moved"); err == nil {
			t.Fatal("renamed the pinned key directory")
		}
		if err := os.WriteFile(path, []byte("changed"), 0600); err == nil {
			t.Fatal("wrote to a pinned key")
		}
		if err := os.Remove(path); err == nil {
			t.Fatal("deleted a pinned key")
		}
		return nil
	})
	if err != nil || !called {
		t.Fatal("failed to publish", err)
	}
	if err = key.Check(root, true, false); err != nil {
		t.Fatal("pin still held after publication", err)
	}
	if err = os.Rename(dir, dir+".moved"); err != nil {
		t.Fatal("parent still held after publication", err)
	}
}
