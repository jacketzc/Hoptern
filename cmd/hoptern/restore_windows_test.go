package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestRestoreWindowsAliases(t *testing.T) {
	for _, prefix := range []string{"\\\\?\\", "\\\\.\\"} {
		t.Run(prefix, func(t *testing.T) {
			dir, root := t.TempDir(), t.TempDir()
			var j restoreJournal
			key, err := j.stage(dir, root, []byte("synthetic"))
			path := key.Path(root)
			if err != nil {
				t.Fatal(err)
			}
			d := profile.Data{Profiles: []profile.Profile{{ID: "ordinary", KeyPath: path}, {ID: "alias", KeyPath: prefix + path}}}
			if _, err = j.settle(dir, root, d, keyDecision{}); err != nil {
				t.Fatal(err)
			}
			d = d.Drop(d.Profiles[0])
			if !usedKey(root, j.Keys[0].Record, d) {
				t.Error("missed local alias in UI")
			}
			if prompts, err := j.settle(dir, root, d, keyDecision{}); err != nil || len(prompts) != 0 {
				t.Error("offered deletion for shared key", err)
			}
			// A previously authorized retry must recheck references too.
			j.Keys[0].State = deletingKey
			if _, err = j.settle(dir, root, d, keyDecision{}); err != nil || len(j.Keys) != 1 || j.Keys[0].State != activeKey {
				t.Fatal("failed to revoke deletion", err)
			}
			if _, err = os.Stat(path); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRestoreUnresolvedIdentity(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	var j restoreJournal
	key, err := j.stage(dir, root, []byte("synthetic"))
	path := key.Path(root)
	if err != nil {
		t.Fatal(err)
	}
	j.Keys[0].State = deletingKey
	d := profile.Data{Profiles: []profile.Profile{{ID: "unresolved", KeyPath: filepath.Join(root, "invalid\x00name")}}}
	if _, err = j.settle(dir, root, d, keyDecision{}); err == nil {
		t.Fatal("failed to defer ambiguous deletion")
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal("removed key on failed identity lookup")
	}
}
