package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestRestoreWindowsEmbeddedPath(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	req := restoreRequest(t, dir)
	req.data.Profiles[1].KeyPath = "/keys/absent"
	external := req
	external.keys = nil
	if !errors.Is(external.validate(), profile.Invalid) {
		t.Fatal("accepted a passphrase for an unresolved external path")
	}
	var j restoreJournal
	d, err := j.commit(req, dir, root, &restoreVault{})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(d.Profiles[1].KeyPath) != filepath.Join(root, "keys") ||
		d.Binding(d.Profiles[0]) != d.Profiles[0].Binding || req.data.Profiles[1].KeyPath != "/keys/absent" {
		t.Fatal("expected local key and final jump binding without changing the import plan")
	}
}

func TestRestoreWin32IntermediateDot(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	var j restoreJournal
	key, err := j.stage(dir, root, []byte("synthetic"))
	if err != nil {
		t.Fatal(err)
	}
	path := key.Path(root)
	alias := filepath.Join(root, "keys.", key.Name)
	// Exercise the same Win32 file read used by SSH authentication.
	if b, err := os.ReadFile(alias); err != nil || string(b) != "synthetic" {
		t.Fatal("Win32 did not resolve the fixture alias", err)
	}
	d := profile.Data{Profiles: []profile.Profile{{ID: "ordinary", KeyPath: path}, {ID: "alias", KeyPath: alias}}}
	if _, err := j.settle(dir, root, d, keyDecision{}); err != nil {
		t.Fatal(err)
	}
	d = d.Drop(d.Profiles[0])
	if !usedKey(root, key, d) {
		t.Error("missed dotted directory in UI")
	}
	if same, err := key.Alias(root, alias); err != nil || !same {
		t.Error("missed file identity through dotted directory", err)
	}
	if prompts, err := j.settle(dir, root, d, keyDecision{}); err != nil || len(prompts) != 0 {
		t.Error("offered deletion of a shared key", err)
	}
	j.Keys[0].State = deletingKey
	if _, err := j.settle(dir, root, d, keyDecision{}); err != nil || len(j.Keys) != 1 || j.Keys[0].State != activeKey {
		t.Fatal("failed to revoke deletion for dotted path", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreUnrelatedExternalKey(t *testing.T) {
	t.Run("single", func(t *testing.T) { checkExternalKeyRecovery(t, false) })
	t.Run("hardlink", func(t *testing.T) { checkExternalKeyRecovery(t, true) })
}

func checkExternalKeyRecovery(t *testing.T, linked bool) {
	t.Helper()
	dir, root := t.TempDir(), t.TempDir()
	external := filepath.Join(root, "external")
	if err := os.WriteFile(external, []byte("synthetic external"), 0600); err != nil {
		t.Fatal(err)
	}
	retained := []string{external}
	if linked {
		if err := os.Link(external, external+".link"); err != nil {
			if errors.Is(err, os.ErrPermission) {
				t.Skip("hard link creation denied")
			}
			t.Fatal(err)
		}
		retained = append(retained, external+".link")
	}
	var j restoreJournal
	active, err := j.stage(dir, root, []byte("synthetic active"))
	if err != nil {
		t.Fatal(err)
	}
	d := profile.Data{Profiles: []profile.Profile{{ID: "active", KeyPath: active.Path(root)}, {ID: "external", KeyPath: external}}}
	if _, err = j.settle(dir, root, d, keyDecision{}); err != nil {
		t.Fatal(err)
	}
	orphan, err := j.stage(dir, root, []byte("synthetic orphan"))
	if err != nil {
		t.Fatal(err)
	}
	d = d.Drop(d.Profiles[0])
	var restart restoreJournal
	if err = restart.resume(dir, &d); err != nil {
		t.Fatal(err)
	}
	prompts, err := restart.settle(dir, root, d, keyDecision{})
	if err != nil || len(prompts) != 1 || prompts[0] != active {
		t.Fatal("external key suppressed the last-reference prompt", err)
	}
	if _, err = os.Stat(orphan.Path(root)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan cleanup blocked", err)
	}
	for _, path := range append(retained, active.Path(root)) {
		if _, err = os.Stat(path); err != nil {
			t.Fatal("removed a retained file", err)
		}
	}
}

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
