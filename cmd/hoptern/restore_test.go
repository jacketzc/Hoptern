package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/credential"
	"github.com/jacketzc/Hoptern/internal/profile"
)

type restoreVault struct {
	testVault
	put      []profile.Retired
	failAt   int
	afterPut func()
}

// Simulate a process exit inside a vault write by inspecting the durable
// intent before the simulated service returns its definitive reference.
type inspectingVault struct {
	testVault
	check func()
}

func (v *inspectingVault) PutJournaled(ctx context.Context, id, binding, value string, prepare func(string) error) (string, error) {
	if err := prepare("pending:fresh"); err != nil {
		return "", err
	}
	v.check()
	return "fresh", nil
}

func TestRestoreBeforeVaultReply(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	req := restoreRequest(t, dir)
	delete(req.secrets, "local-jump")
	var j restoreJournal
	checked := false
	v := &inspectingVault{check: func() {
		d := req.previous
		var restart restoreJournal
		if err := restart.resume(dir, &d); err != nil {
			t.Fatal(err)
		}
		if len(d.Retired) != 1 || d.Retired[0].Ref != "pending:fresh" || d.Retired[0].ID != "local-target" {
			t.Fatal("missing pre-dispatch intent")
		}
		checked = true
	}}
	if _, err := j.commit(req, dir, root, v); err != nil || !checked {
		t.Fatal("write did not prepare journal", err)
	}
}

func TestRestoreReusedKeyRollback(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	req := restoreRequest(t, dir)
	var j restoreJournal
	key, err := j.stage(dir, root, req.keys["local-jump"])
	path := key.Path(root)
	if err != nil {
		t.Fatal(err)
	}
	j.Keys[0].State = keptKey
	j.dirty = true
	if _, err = j.commit(req, dir, root, &restoreVault{failAt: 1}); err == nil {
		t.Fatal("expected rollback")
	}
	if _, err = os.Stat(path); err != nil || len(j.Keys) != 1 || j.Keys[0].State != keptKey {
		t.Fatal("reused key was compensated", err)
	}
	// An external change blocks deletion and leaves the confirmed intent
	// for a retry. Reintroducing a reference revokes that intent.
	if err = os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	j.Keys[0].State = promptKey
	if _, err = j.settle(dir, root, req.previous, keyDecision{name: j.Keys[0].Name, remove: true}); err == nil {
		t.Fatal("removed changed key")
	}
	var restart restoreJournal
	if err = restart.resume(dir, &req.previous); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, req.keys["local-jump"], 0600); err != nil {
		t.Fatal(err)
	}
	req.data.Profiles[1].KeyPath = path
	if _, err = restart.settle(dir, root, req.data, keyDecision{}); err != nil || len(restart.Keys) != 1 || restart.Keys[0].State != activeKey {
		t.Fatal("stale deletion after restart", err)
	}
}

func (v *restoreVault) Put(ctx context.Context, id, binding, value string) (string, error) {
	v.fail = len(v.put)+1 == v.failAt
	ref, err := v.testVault.Put(ctx, id, binding, value)
	v.put = append(v.put, profile.Retired{ID: id, Binding: binding, Ref: ref})
	if v.afterPut != nil {
		v.afterPut()
	}
	if err != nil {
		return ref, credential.ErrLocked
	}
	return ref, nil
}

func restoreRequest(t *testing.T, dir string) writeRequest {
	t.Helper()
	d, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	target := profile.Profile{ID: "local-target", Host: "target.invalid", Port: 22, User: "user", Name: "Target", Auth: "password", CredentialRef: "original"}
	target.Binding = d.Binding(target)
	d = d.With(target, false)
	if err = d.Save(dir); err != nil {
		t.Fatal(err)
	}
	jump := profile.Profile{ID: "local-jump", Host: "jump.invalid", Port: 22, User: "user", Name: "Jump", Auth: "key", KeyPath: filepath.Join(dir, "placeholder")}
	target.JumpID = jump.ID
	next := d.With(target, false).With(jump, false)
	return writeRequest{data: next, previous: d, secrets: map[string]string{jump.ID: "synthetic-passphrase", target.ID: "synthetic-password"}, keys: map[string][]byte{jump.ID: []byte("synthetic-key")}}
}

func TestRestoreCommitAndRestart(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	req := restoreRequest(t, dir)
	var j restoreJournal
	v := &restoreVault{}
	d, err := j.commit(req, dir, root, v)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.put) != 2 || len(v.deleted) != 0 || len(d.Retired) != 1 || d.Retired[0].Ref != "original" {
		t.Fatal("premature retirement")
	}
	for i, p := range d.Profiles {
		if p.ID != v.put[i].ID || p.CredentialRef != v.put[i].Ref || p.Binding != v.put[i].Binding || d.Binding(p) != p.Binding {
			t.Fatal("incorrect final binding")
		}
	}
	path := d.Profiles[1].KeyPath
	if filepath.Dir(path) != filepath.Join(root, "keys") || path == req.data.Profiles[1].KeyPath {
		t.Fatal("unresolved key path or mutated request")
	}
	for _, name := range []string{"profiles.json", "restore.json"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || bytes.Contains(b, []byte("synthetic-")) {
			t.Fatal("unexpected serialized material")
		}
	}
	// Simulate exit between the profile rename and journal update.
	loaded, f, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var resumed restoreJournal
	if err = resumed.resume(dir, &loaded); err != nil {
		t.Fatal(err)
	}
	prompts, err := resumed.settle(dir, root, loaded, keyDecision{})
	if err != nil || len(prompts) != 0 || len(resumed.Keys) != 1 || resumed.Keys[0].State != activeKey || len(loaded.Retired) != 1 {
		t.Fatal("committed restore lost", err)
	}
	if len(cleanup(loaded, v)) != 0 || !slices.Equal(v.deleted, []string{"original"}) {
		t.Fatal("wrong retirement after restart")
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRollback(t *testing.T) {
	for _, mode := range []string{"locked", "save failure", "cancel", "missing target", "key failure"} {
		t.Run(mode, func(t *testing.T) {
			dir, root := t.TempDir(), t.TempDir()
			req := restoreRequest(t, dir)
			var j restoreJournal
			v := &restoreVault{}
			switch mode {
			case "locked":
				v.failAt = 2
				v.hidden = true
			case "save failure":
				v.afterPut = func() {
					path := filepath.Join(dir, "profiles.json")
					if len(v.put) == 2 {
						if err := os.Rename(path, path+".old"); err != nil {
							t.Fatal(err)
						}
						if err := os.Mkdir(path, 0700); err != nil {
							t.Fatal(err)
						}
					}
				}
			case "cancel":
				var cancel context.CancelFunc
				req.ctx, cancel = context.WithCancel(t.Context())
				defer cancel()
				v.afterPut = cancel
			case "missing target":
				req.secrets["source-id"] = "synthetic"
			case "key failure":
				if err := os.WriteFile(filepath.Join(root, "keys"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			d, err := j.commit(req, dir, root, v)
			if err == nil || !slices.Equal(d.Profiles, req.previous.Profiles) || slices.Contains(v.deleted, "original") {
				t.Fatal("incorrect rollback")
			}
			if mode == "locked" {
				if !errors.Is(err, credential.ErrLocked) || !slices.Equal(d.Retired, v.put) || len(d.Retired) != 2 {
					t.Fatal("missing retry queue")
				}
				loaded, f, err := profile.Load(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				var resumed restoreJournal
				if err = resumed.resume(dir, &loaded); err != nil || !slices.Equal(loaded.Retired, v.put) {
					t.Fatal("lost or duplicate queue on restart", err)
				}
				v.hidden = false
				if len(cleanup(loaded, v)) != 0 || len(v.deleted) != 2 {
					t.Fatal("cleanup did not retry")
				}
			} else if len(v.deleted) != len(v.put) || len(d.Retired) != 0 {
				t.Fatal("incomplete compensation")
			}
			if mode == "save failure" && len(v.put) != 2 || mode == "cancel" && len(v.put) != 1 || (mode == "missing target" || mode == "key failure") && len(v.put) != 0 {
				t.Fatal("unexpected vault writes")
			}
			if mode != "key failure" {
				files, err := os.ReadDir(filepath.Join(root, "keys"))
				if len(files) != 0 || err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal("orphan key", err)
				}
			}
		})
	}
}

func TestRestoreInterruptedBeforeCommit(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	req := restoreRequest(t, dir)
	var j restoreJournal
	key, err := j.stage(dir, root, []byte("synthetic-key"))
	path := key.Path(root)
	if err != nil {
		t.Fatal(err)
	}
	j.Pending = []profile.Retired{{ID: "local-target", Binding: "fixture", Ref: "pending:original"}, {ID: "local-target", Binding: "fixture", Ref: "new"}}
	j.dirty = true
	if err = j.flush(dir); err != nil {
		t.Fatal(err)
	}
	var restart restoreJournal
	d := req.previous
	if err = restart.resume(dir, &d); err != nil {
		t.Fatal(err)
	}
	if _, err = restart.settle(dir, root, d, keyDecision{}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan key")
	}
	v := &testVault{}
	if len(cleanup(d, v)) != 0 || !slices.Equal(v.deleted, []string{"new"}) {
		t.Fatal("active credential retired")
	}
}

func TestRestoreChangedDuringVaultWrite(t *testing.T) {
	for _, mode := range []string{"missing", "replaced", "modified", "truncated", "reused"} {
		t.Run(mode, func(t *testing.T) {
			dir, root := t.TempDir(), t.TempDir()
			req := restoreRequest(t, dir)
			var j restoreJournal
			raw := req.keys["local-jump"]
			if mode == "reused" {
				if _, err := j.stage(dir, root, raw); err != nil {
					t.Fatal(err)
				}
				j.Keys[0].State = keptKey
				j.dirty = true
			}
			var path string
			v := &restoreVault{}
			v.afterPut = func() {
				if len(v.put) != 2 {
					return
				}
				if len(j.Keys) != 1 {
					t.Fatal("expected one managed file")
				}
				path = j.Keys[0].Path(root)
				switch mode {
				case "missing":
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				case "truncated":
					if err := os.Truncate(path, 1); err != nil {
						t.Fatal(err)
					}
				case "replaced":
					if err := os.Rename(path, path+".moved"); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, raw, 0600); err != nil {
						t.Fatal(err)
					}
				default:
					if err := os.WriteFile(path, bytes.Repeat([]byte("x"), len(raw)), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			d, err := j.commit(req, dir, root, v)
			if path == "" || err == nil || !slices.Equal(d.Profiles, req.previous.Profiles) || len(d.Retired) != 0 {
				t.Fatal("published with changed key")
			}
			if !slices.Equal(v.deleted, []string{v.put[0].Ref, v.put[1].Ref}) {
				t.Fatal("incorrect compensation")
			}
			loaded, f, err := profile.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if !slices.Equal(loaded.Profiles, req.previous.Profiles) {
				t.Fatal("previous snapshot lost")
			}
			if mode != "missing" {
				if _, err = os.Stat(path); err != nil {
					t.Fatal("removed changed file", err)
				}
			}
		})
	}
}

func TestRestorePromptRestart(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	var j restoreJournal
	key, err := j.stage(dir, root, []byte("synthetic"))
	path := key.Path(root)
	if err != nil {
		t.Fatal(err)
	}
	d := profile.Data{Profiles: []profile.Profile{{ID: "one", KeyPath: path}}}
	if _, err = j.settle(dir, root, d, keyDecision{}); err != nil {
		t.Fatal(err)
	}
	d = d.Drop(d.Profiles[0])
	// Simulate shutdown after the writer posts the question but before the
	// UI handles it. Further saves must not queue a duplicate.
	if prompts, err := j.settle(dir, root, d, keyDecision{}); err != nil || len(prompts) != 1 {
		t.Fatal("missing prompt", err)
	}
	if prompts, err := j.settle(dir, root, d, keyDecision{}); err != nil || len(prompts) != 0 {
		t.Fatal("duplicate prompt", err)
	}
	var restart restoreJournal
	if err = restart.resume(dir, &d); err != nil {
		t.Fatal(err)
	}
	if prompts, err := restart.settle(dir, root, d, keyDecision{}); err != nil || len(prompts) != 1 {
		t.Fatal("lost unanswered prompt", err)
	}
	if _, err = restart.settle(dir, root, d, keyDecision{name: key.Name}); err != nil {
		t.Fatal(err)
	}
	var kept restoreJournal
	if err = kept.resume(dir, &d); err != nil {
		t.Fatal(err)
	}
	if prompts, err := kept.settle(dir, root, d, keyDecision{}); err != nil || len(prompts) != 0 || len(kept.Keys) != 1 || kept.Keys[0].State != keptKey {
		t.Fatal("explicit keep was not preserved", err)
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreLastReference(t *testing.T) {
	a, w := fixtureWindow(t)
	raw := []byte("synthetic")
	p := profile.Profile{ID: "one", Name: "One", Host: "one.invalid", Port: 22, User: "one", Auth: "key", KeyPath: filepath.Join(a.dir, "placeholder")}
	q := p
	q.ID = "two"
	wait := func(ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			w.Frame()
			if ok() {
				return
			}
		}
		t.Fatal("writer timeout")
	}
	save := func(d profile.Data) {
		a.data = d
		a.save()
		done := false
		a.saves <- writeRequest{data: d, complete: func(_ profile.Data, err error) {
			if err != nil {
				t.Error(err)
			}
			done = true
		}}
		wait(func() bool { return done })
	}
	done := false
	a.saves <- writeRequest{previous: a.data, data: a.data.With(p, false).With(q, false), keys: map[string][]byte{p.ID: raw, q.ID: raw}, complete: func(d profile.Data, err error) {
		if err != nil {
			t.Fatal(err)
		}
		a.data = d
		done = true
	}}
	wait(func() bool { return done })
	p, q = a.data.Profiles[0], a.data.Profiles[1]
	path := p.KeyPath
	files, err := os.ReadDir(filepath.Join(a.dir, "keys"))
	if err != nil || len(files) != 1 || q.KeyPath != path {
		t.Fatal("duplicate key", err)
	}
	save(a.data.Drop(p))
	if a.modal.Peek() {
		t.Fatal("prompt for shared file")
	}
	save(a.data.Drop(q))
	wait(func() bool { return w.HasText("Keep private key") })
	if err = w.Click("Keep private key"); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return !a.writing && !a.modal.Peek() })
	save(a.data.With(p, false))
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
	p.KeyPath = filepath.Join(a.dir, "external")
	save(a.data.With(p, false))
	wait(func() bool { return w.HasText("Delete private key") })
	if err = w.Click("Delete private key"); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { _, err := os.Stat(path); return !a.writing && errors.Is(err, os.ErrNotExist) })
}
