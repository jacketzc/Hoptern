package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/profile"
	"golang.org/x/crypto/ssh"
)

func jumpImportSource() importSource {
	d := profile.Data{Version: 2, Profiles: []profile.Profile{
		{ID: "J", Name: "Gateway", Host: "127.0.0.1", Port: 2221, User: "jump", Auth: "password"},
		{ID: "T", Name: "Target", Host: "127.0.0.1", Port: 2222, User: "target", Auth: "password", JumpID: "J"},
	}}
	return importSource{Payload: archive.Payload{
		Backup: d.Backup(profile.BackupParts{Profiles: true}),
		Auth: map[string]archive.Secret{
			"J": {Password: rand.Text()},
			"T": {Password: rand.Text()},
		},
	}}
}

func TestImportJumpPolicy(t *testing.T) {
	src := jumpImportSource()
	v := newImportView(src)
	original, err := src.Backup.Plan(profile.Data{Version: 2}, profile.Skip)
	if err != nil {
		t.Fatal(err)
	}
	base := original.Data
	for i, p := range base.Profiles {
		base.Profiles[i].CredentialRef = rand.Text()
		base.Profiles[i].Binding = base.Binding(p)
	}
	for _, mode := range []profile.DuplicatePolicy{profile.Skip, profile.Rename, profile.Overwrite} {
		for _, replace := range []bool{true, false} {
			v.replaceSecrets.Set(replace)
			for _, config := range []bool{false, true, false} {
				v.configOnly.Set(config)
				for _, checked := range []bool{false, true, false} {
					v.checked["J"].Set(checked)
					plan, req := jumpImportPlan(t, v, base, mode)
					restore := !config && (mode == profile.Rename || mode == profile.Overwrite && replace)
					jump, target := plan.IDs["J"], plan.IDs["T"]
					if (req.secrets[target] != "") != restore || (req.secrets[jump] != "") != (restore && checked) {
						t.Fatalf("wrong scope for mode %d, replace %t, config %t, jump %t", mode, replace, config, checked)
					}
					p, ok := plan.Data.Find(target)
					if !ok || p.JumpID != jump || len(plan.Data.Retired) != 0 {
						t.Fatal("changed route or retired unchanged login")
					}
					for _, old := range base.Profiles {
						p, ok := plan.Data.Find(old.ID)
						if !ok || p.CredentialRef != old.CredentialRef || p.Binding != old.Binding {
							t.Fatal("lost original credential before commit")
						}
					}
				}
			}
		}
	}
	// Overwrite consent for T must not replace J's local credential.
	v.replaceSecrets.Set(true)
	plan, req := jumpImportPlan(t, v, base, profile.Overwrite)
	store := &restoreVault{}
	var j restoreJournal
	saved, err := j.commit(req, t.TempDir(), t.TempDir(), store)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := base.Find(plan.IDs["J"])
	got, ok := saved.Find(old.ID)
	if !ok || got.Binding != old.Binding || got.CredentialRef != old.CredentialRef || len(store.put) != 1 || store.put[0].ID != plan.IDs["T"] {
		t.Fatal("overwrite consent reached unchecked jump")
	}
	v.src.Backup.Profiles[0].Host = "127.0.0.2"
	changed, req := jumpImportPlan(t, v, base, profile.Overwrite)
	got, _ = changed.Data.Find(old.ID)
	if got.CredentialRef != "" || req.secrets[old.ID] != "" || len(changed.Data.Retired) != 2 {
		t.Fatal("changed route must retire the old bindings without restoring jump credentials")
	}
}

func TestImportJumpKeyConsent(t *testing.T) {
	src := jumpImportSource()
	for i, p := range src.Backup.Profiles {
		src.Backup.Profiles[i].Auth = "key"
		src.Backup.Profiles[i].KeyPath = filepath.Join(t.TempDir(), "key")
		src.Auth[p.ID] = archive.Secret{KeyID: "shared"}
	}
	src.Keys = map[string][]byte{"shared": {1}}
	v := newImportView(src)
	v.checked["J"].Set(false)
	base := profile.Data{}
	required := func() importApprovals {
		plan, req := jumpImportPlan(t, v, base, profile.Rename)
		return approvals(plan, base, req.keys)
	}
	v.required.Set(required())
	v.keyConsent.Set(true)
	confirmed := v.request()
	if confirmed.confirmed.keySources == "" || !confirmed.confirmed.covers(required()) {
		t.Fatal("approval should survive allocation of fresh local IDs")
	}
	v.checked["J"].Set(true)
	if v.request().confirmed.covers(required()) || len(confirmed.auth) != 1 {
		t.Fatal("stale approval expanded to a second profile sharing the same key")
	}
	v.checked["J"].Set(false)
	v.configOnly.Set(true)
	if r := v.request(); len(r.keys) != 0 || len(r.auth) != 0 || required().keySources != "" {
		t.Fatal("configuration-only import retained key material")
	}

	// Hold preview calculation while several edits replace its queued
	// snapshot. Import must check the current selection against the old
	// confirmation even before the latest preview can reset the checkbox.
	a, w := fixtureWindow(t)
	v.configOnly.Set(false)
	v.previewBusy = true
	policies := []string{"Skip", "Rename", "Overwrite"}
	policy := ui.NewSignal(policies[0])
	a.show(&dialog{form: true, build: func() { a.importRows(v, policy, policies, nil) }})
	w.Frame()
	for _, checked := range []bool{true, false, true} {
		v.checked["J"].Set(checked)
		w.Frame()
	}
	if v.pendingPreview == nil || !v.keyConsent.Peek() {
		t.Fatal("expected queued preview and original approval")
	}
	problem := ui.NewSignal(message{})
	a.applyBackup(v.snapshot(), profile.Skip, nil, problem, v.request())
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && a.writing; {
		w.Frame()
		time.Sleep(time.Millisecond)
	}
	if a.writing || problem.Peek().text != "Confirm key protection or public listeners in the preview" || len(a.data.Profiles) != 0 {
		t.Fatal("immediate submission was not stopped by the stale approval")
	}
	run := v.pendingPreview
	v.pendingPreview = nil
	run()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && v.previewBusy; {
		w.Frame()
		time.Sleep(time.Millisecond)
	}
	if v.previewBusy || v.keyConsent.Peek() || v.required.Peek() != required() {
		t.Fatal("latest preview did not revoke the stale approval")
	}
}

func TestImportJumpPreview(t *testing.T) {
	a, w := fixtureWindow(t)
	src := jumpImportSource()
	delete(src.Auth, "T")
	path := localImportKey(t, "jump.pem", false)
	key, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	id := archive.KeyID(key)
	src.Backup.Profiles[0].Auth, src.Backup.Profiles[0].KeyPath = "key", path
	src.Auth["J"] = archive.Secret{KeyID: id}
	src.Keys = map[string][]byte{id: key}
	a.previewImport(src, nil)
	wait := func(done func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			w.Frame()
			if done() {
				return
			}
		}
		t.Fatal("import preview did not settle")
	}
	consent := "I understand that unencrypted keys will rely on local file permissions"
	wait(func() bool { return w.HasText(consent) && w.HasText("Key links 1") })
	for _, label := range []string{consent, "Gateway · / · jump@127.0.0.1:2221 · key · Ready, Includes authentication data"} {
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	wait(func() bool { return w.HasText("Required jump, configuration only") && w.HasText("Key links 0") })
	if w.HasText(consent) || w.HasText("Includes authentication data") {
		t.Fatal("unchecked dependency still advertises authentication data")
	}
	if err := w.Click("Import"); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return !a.writing && w.HasText("Profiles saved 2 (pending 1)") })
	if len(a.tabs) != 0 || len(a.runs) != 0 || len(a.data.Profiles) != 2 || !w.HasText("Passwords or passphrases 0 · Key links 0") {
		t.Fatal("incorrect import result or unexpected connection")
	}
}

func TestImportJumpReexport(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	base, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	path := localImportKey(t, "shared.pem", false)
	key, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	keyID := archive.KeyID(key)
	src := jumpImportSource()
	src.Keys = map[string][]byte{keyID: key}
	for i, p := range src.Backup.Profiles {
		src.Backup.Profiles[i].Auth, src.Backup.Profiles[i].KeyPath = "key", path
		src.Auth[p.ID] = archive.Secret{KeyID: keyID}
	}
	original, req := jumpImportPlan(t, newImportView(src), base, profile.Skip)
	var journal restoreJournal
	vault := &restoreVault{}
	saved, err := journal.commit(req, dir, root, vault)
	if err != nil || len(journal.Keys) != 1 {
		t.Fatal("initial shared key restore failed", err)
	}
	jump, target := original.IDs["J"], original.IDs["T"]
	local, _ := saved.Find(jump)
	src.Backup = saved.Backup(profile.BackupParts{Profiles: true})
	src.Auth = map[string]archive.Secret{jump: {KeyID: keyID}, target: {KeyID: keyID}}
	v := newImportView(src)
	v.checked[jump].Set(false)
	for _, mode := range []profile.DuplicatePolicy{profile.Skip, profile.Overwrite} {
		plan, _ := jumpImportPlan(t, v, saved, mode)
		if p, ok := plan.Data.Find(jump); !ok || p.KeyPath != local.KeyPath || p.Method() != "key" {
			t.Fatal("unchanged local jump lost its confirmed key")
		}
	}
	for _, alias := range []bool{false, true} {
		if alias {
			sep := string(os.PathSeparator)
			v.src.Backup.Profiles[0].KeyPath = filepath.Dir(local.KeyPath) + sep + "." + sep + filepath.Base(local.KeyPath)
		}
		plan, req := jumpImportPlan(t, v, saved, profile.Rename)
		d, err := journal.commit(req, dir, root, vault)
		if err != nil {
			t.Fatal(err)
		}
		j, _ := d.Find(plan.IDs[jump])
		p, _ := d.Find(plan.IDs[target])
		if j.ID == "" || j.KeyPath != "" || j.Method() != "pending" || j.AuthHint != "key" {
			t.Errorf("renamed implicit jump inherited a usable private key (alias %t)", alias)
		}
		if p.JumpID != j.ID || p.KeyPath != local.KeyPath || len(journal.Keys) != 1 || len(vault.put) != 0 {
			t.Fatal("target lost key reuse or jump route")
		}
	}
}

func TestImportJumpDuplicateBadge(t *testing.T) {
	a, w := fixtureWindow(t)
	src := jumpImportSource()
	delete(src.Auth, "T")
	a.data = a.data.With(profile.Profile{ID: "local", Name: "Gateway", Host: "127.0.0.1", Port: 2221, User: "jump", Auth: "password"}, false)
	src.Backup.Profiles[0].Name = " Gateway "
	a.previewImport(src, nil)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		w.Frame()
		if w.HasText("Duplicates 1") && w.HasText("Passwords or passphrases 0") {
			if w.HasText("Includes authentication data") {
				t.Fatal("skipped jump advertised authentication data")
			}
			return
		}
	}
	t.Fatal("duplicate preview did not settle")
}

func jumpImportPlan(t *testing.T, v *importView, base profile.Data, mode profile.DuplicatePolicy) (profile.ImportPlan, writeRequest) {
	t.Helper()
	sel, req := v.snapshot(), v.request()
	b, err := sel.selection()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := req.plan(b, base, mode)
	if err != nil {
		t.Fatal(err)
	}
	secrets, keys := req.resolve(plan, base)
	return plan, writeRequest{previous: base, data: plan.Data, secrets: secrets, keys: keys}
}

func TestImportJumpCredentials(t *testing.T) {
	src := jumpImportSource()
	pass := rand.Text()
	raw, err := archive.Encode(src.Payload, pass)
	if err != nil {
		t.Fatal(err)
	}
	src.Payload, err = archive.Decode(raw, pass)
	if err != nil {
		t.Fatal(err)
	}
	_, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	phrase := rand.Text()
	block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte(phrase))
	if err != nil {
		t.Fatal(err)
	}
	key := pem.EncodeToMemory(block)
	keyID := archive.KeyID(key)
	for _, tc := range []struct {
		name                          string
		jumpKey, targetKey, checkJump bool
	}{
		{name: "password"},
		{name: "exclusive-key", jumpKey: true},
		{name: "shared-key", jumpKey: true, targetKey: true},
		{name: "both-selected", checkJump: true},
		{name: "both-share-key", jumpKey: true, targetKey: true, checkJump: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, root := t.TempDir(), t.TempDir()
			base, lock, err := profile.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			lock.Close()
			input := src
			if tc.jumpKey {
				input = jumpImportSource()
				path := filepath.Join(t.TempDir(), "source.pem")
				input.Keys = map[string][]byte{keyID: key}
				for i, p := range input.Backup.Profiles {
					if p.ID == "J" || tc.targetKey {
						input.Backup.Profiles[i].Auth = "key"
						input.Backup.Profiles[i].KeyPath = path
						input.Auth[p.ID] = archive.Secret{KeyID: keyID, Passphrase: phrase}
					}
				}
			}
			v := newImportView(input)
			v.checked["J"].Set(tc.checkJump)
			if !tc.checkJump && !tc.targetKey && len(v.request().keys) > 0 {
				t.Error("unselected key bytes retained in request")
			}
			plan, req := jumpImportPlan(t, v, base, profile.Skip)
			jump, target := plan.IDs["J"], plan.IDs["T"]
			if jump == "" || target == "" || jump == "J" || target == "T" || jump == target {
				t.Fatal("missing local IDs")
			}
			wantWrites := 1
			if tc.checkJump {
				wantWrites++
			}
			if len(req.secrets) != wantWrites || (req.secrets[jump] != "") != tc.checkJump {
				t.Errorf("resolved %d credentials, want %d", len(req.secrets), wantWrites)
			}
			wantKey := tc.targetKey || tc.checkJump && tc.jumpKey
			if (approvals(plan, base, req.keys).keySources != "") != wantKey {
				t.Error("private key approval does not match selection")
			}
			vault := &restoreVault{}
			var journal restoreJournal
			if _, err := journal.commit(req, dir, root, vault); err != nil {
				t.Fatal(err)
			}
			if len(vault.put) != wantWrites {
				t.Errorf("vault received %d writes, want %d", len(vault.put), wantWrites)
			}
			loaded, lock, err := profile.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			var resumed restoreJournal
			if err := resumed.resume(dir, &loaded); err != nil {
				t.Fatal(err)
			}
			p, ok := loaded.Find(target)
			if !ok || p.JumpID != jump || !loaded.ValidJump(p) || len(loaded.Retired) != 0 {
				t.Fatal("route or credential state changed on restart")
			}
			for source, id := range plan.IDs {
				p, ok := loaded.Find(id)
				if !ok {
					t.Fatal("missing profile")
				}
				if source == "J" && !tc.checkJump {
					if p.CredentialRef != "" || p.Binding != "" || p.KeyPath != "" || tc.jumpKey && (p.Auth != "pending" || p.AuthHint != "key") {
						t.Error("unchecked jump acquired a credential or managed key")
					}
					continue
				}
				auth := input.Auth[source]
				if p.CredentialRef == "" || p.Binding != loaded.Binding(p) || req.secrets[id] != auth.Password+auth.Passphrase {
					t.Error("selected credential missing or misbound")
				}
				if auth.KeyID != "" {
					content, err := os.ReadFile(p.KeyPath)
					if err != nil || filepath.Dir(p.KeyPath) != filepath.Join(root, "keys") || !bytes.Equal(content, input.Keys[auth.KeyID]) {
						t.Error("selected key was not restored")
					}
				}
			}
			for _, write := range vault.put {
				p, ok := loaded.Find(write.ID)
				if !ok || write.ID != target && !(tc.checkJump && write.ID == jump) || p.CredentialRef != write.Ref || p.Binding != write.Binding {
					t.Error("unexpected vault write or persisted reference")
				}
			}
			files, err := os.ReadDir(filepath.Join(root, "keys"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if len(files) != len(resumed.Keys) || len(files) > 1 || (len(files) == 1) != wantKey {
				t.Errorf("unexpected managed file count: %d", len(files))
			}
		})
	}
}
