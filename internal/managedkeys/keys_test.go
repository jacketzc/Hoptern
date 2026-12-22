package managedkeys

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPrivateCreationAndReplacement(t *testing.T) {
	root := t.TempDir()
	raw := []byte("synthetic bytes")
	key, err := Create(root, raw, func(r Record) error {
		st, err := os.Stat(r.Path(root))
		if err != nil || st.Size() != 0 {
			t.Fatal("key bytes written before journal")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	path := key.Path(root)
	if err = key.Check(root, false, false); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" {
		for p, perm := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
			if st, err := os.Stat(p); err != nil || st.Mode().Perm() != perm {
				t.Fatal("wrong permissions")
			}
		}
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, raw) {
		t.Fatal("incorrect key")
	}
	if err = os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if key.Check(root, true, false) == nil {
		t.Fatal("removed replacement")
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path+".moved", path); err != nil {
		t.Fatal(err)
	}
	t.Run("hardlink", func(t *testing.T) {
		if err = os.Link(path, path+".alias"); err != nil {
			t.Skip("hard links unavailable")
		}
		defer os.Remove(path + ".alias")
		if key.Check(root, true, false) == nil {
			t.Fatal("removed shared object")
		}
	})
	if err = key.Check(root, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("key still present")
	}
}

func TestRefuseRedirectedDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "keys")); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, err := Create(root, []byte("synthetic"), func(Record) error { return nil }); err == nil {
		t.Fatal("accepted redirect")
	}
	if list, err := os.ReadDir(outside); err != nil || len(list) != 0 {
		t.Fatal("escaped root")
	}
}
