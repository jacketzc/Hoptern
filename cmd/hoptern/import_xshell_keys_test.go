package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/xshell"
	"golang.org/x/crypto/ssh"
)

func localImportKey(t *testing.T, name string, encrypted bool) string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if encrypted {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte(rand.Text()))
	} else {
		block, err = ssh.MarshalPrivateKey(private, "")
	}
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func localImportFixture(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, s := range []struct{ name, fields string }{
		{"alpha", "UserName=test\nUserKey=team\nPassphrase=not-imported"},
		{"bravo", "UserKey=TEAM.pri\nMethod=PublicKey"},
		{"ops", "UserName=test\nUserKey=ops"},
		{"password", "UserName=test\nMethod=Password\nPassword=not-imported"},
	} {
		w, err := z.Create("Xshell/" + s.name + ".xsh")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("[SessionInfo]\nVersion=8.1\n[Connection]\nProtocol=SSH\nHost=" + s.name + ".invalid\n[Connection:Authentication]\n" + s.fields)); err != nil {
			t.Fatal(err)
		}
	}
	key, err := z.Create("Common/SECSH/UserKeys/team.pri")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = key.Write([]byte("not-imported")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "export.xts")
	if err = os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImportXshellLocalKeys(t *testing.T) {
	rows, count, err := xshell.ReadPreview([]string{localImportFixture(t)})
	if err != nil || count != 1 || len(rows) != 4 {
		t.Fatal("invalid fixture")
	}
	src := fromXshell(rows)
	src.privateKeys = count
	team := localImportKey(t, "team.pem", true)
	ops := localImportKey(t, "renamed.key", false)
	bad := filepath.Join(t.TempDir(), "test.pri")
	if err := os.WriteFile(bad, []byte("not-imported"), 0600); err != nil {
		t.Fatal(err)
	}
	a, w := fixtureWindow(t)
	a.previewWithPicker(src, nil, func(o mygo.OpenDialogOptions) ([]string, error) {
		if o.Directory || !o.Multiple {
			t.Error("expected multi-file picker")
		}
		return []string{team, ops, bad}, nil
	})
	w.Frame()
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	wait := func(label string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			w.Frame()
			if w.HasText(label) {
				return
			}
		}
		t.Fatal("did not reach " + label)
	}
	click("Choose OpenSSH keys…")
	wait("Files skipped: 1")
	if !w.HasText("Shared key × 2") || !w.HasText("team.pem") || !w.HasText("Keys linked for 2 of 3") || w.HasText("not-imported") {
		t.Fatal("missing shared-key suggestion or exposed source data")
	}
	click("Clear key links")
	if w.HasText("team.pem") {
		t.Fatal("key links not cleared")
	}
	click("Choose OpenSSH keys…")
	wait("Shared key × 2")
	r, _ := w.Find("Select all")
	w.Scroll(r.Center(), 0, 360)
	click("Choose on first open")
	click("renamed.key")
	if !w.HasText("Keys linked for 3 of 3") {
		t.Fatal("manual choice did not update the key summary")
	}
	click("Import")
	wait("Imported 4")
	click("Done")
	if len(a.tabs) != 0 || len(a.data.Profiles) != 4 {
		t.Fatal("expected four profiles and no open sessions")
	}
	for _, p := range a.data.Profiles {
		a.open(p, nil)
		w.Frame()
		if p.Name == "password" {
			if !w.HasText("Remember password on save") || p.KeyPath != "" {
				t.Fatal("password session received a key or lost password setup")
			}
		} else if !w.HasText("Remember passphrase on save") || w.HasText("Choose a local private key") {
			t.Fatal("key was not prefilled on first open")
		}
		click("Cancel")
	}
	a.shutdown()
	<-a.shutdownDone
	if a.shutdownErr != nil {
		t.Fatal(a.shutdownErr)
	}
	raw, err := os.ReadFile(filepath.Join(a.dir, "profiles.json"))
	if err != nil || bytes.Contains(raw, []byte("not-imported")) || bytes.Contains(raw, []byte("PRIVATE KEY")) {
		t.Fatal("invalid persisted configuration")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	saved, lock, err := profile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	want := map[string]string{"alpha": team, "bravo": team, "ops": ops, "password": ""}
	for _, p := range saved.Profiles {
		if p.KeyPath != want[p.Name] || p.Method() != "pending" || p.CredentialRef != "" || remote.Validate(destination(saved, p)) == nil {
			t.Fatal("wrong local path or draft bypassed first-use setup")
		}
	}
	b := saved.Backup(profile.BackupParts{Profiles: true})
	plain, err := json.Marshal(b)
	if err != nil || bytes.Contains(plain, []byte("PRIVATE KEY")) {
		t.Fatal("invalid plain backup")
	}
	decoded, err := profile.DecodeBackup(plain)
	if err != nil || len(decoded.Profiles) != 4 {
		t.Fatal("draft key paths must survive a plain backup")
	}
	for _, p := range decoded.Profiles {
		if p.Auth != "pending" || p.KeyPath != want[p.Name] {
			t.Fatal("backup changed draft authentication")
		}
	}
	b.Profiles[0].AuthHint = "password"
	plain, err = json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := profile.DecodeBackup(plain); err == nil {
		t.Fatal("password drafts cannot carry key paths")
	}
}

func TestImportXshellKeyBoundaries(t *testing.T) {
	first := localImportFixture(t)
	rows, err := xshell.Read([]string{first, localImportFixture(t)})
	if err != nil || len(rows) != 8 {
		t.Fatal("invalid multi-archive fixture")
	}
	team := localImportKey(t, "team", false)
	other := localImportKey(t, "team.key", false)
	k, failures := readXshellKeys([]string{team})
	if failures != 0 || k == nil {
		t.Fatal("expected valid local key")
	}
	k.match(fromXshell(rows))
	a, b := rows[0].Profile.ID, rows[1].Profile.ID
	if k.byID[a].Peek() != "" || k.byID[a] == k.byID[rows[4].Profile.ID] || k.byID[a] != k.byID[b] {
		t.Fatal("cross-archive label collision should require independent choices")
	}
	v := newImportView(fromXshell(rows[:4]))
	k, _ = readXshellKeys([]string{team, other})
	k.match(v.src)
	if k.byID[a].Peek() != "" {
		t.Fatal("ambiguous filenames auto-selected")
	}
	k.byID[a].Set(other)
	v.localKeys.Set(k)
	v.checked[b].Set(false)
	sel, err := v.snapshot().selection()
	if err != nil || len(sel.Profiles) != 3 || sel.Profiles[0].KeyPath != other || v.src.Backup.Profiles[0].KeyPath != "" {
		t.Fatal("manual link or selection isolation failed")
	}
	req := v.request()
	if !req.localKeysUnchanged(sel, profile.ImportPlan{}) {
		t.Fatal("selected key should validate")
	}
	replacement, err := os.ReadFile(team)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, replacement, 0600); err != nil {
		t.Fatal(err)
	}
	if req.localKeysUnchanged(sel, profile.ImportPlan{}) {
		t.Fatal("a different valid key replaced the selected one")
	}
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	if req.localKeysUnchanged(sel, profile.ImportPlan{}) || !req.localKeysUnchanged(sel, profile.ImportPlan{Skipped: map[string]bool{a: true}}) {
		t.Fatal("changed key must block only non-skipped imports")
	}
}

func TestImportXshellLiteralKeyNames(t *testing.T) {
	var paths []string
	for _, name := range []string{"team", "team.pri"} {
		path := filepath.Join(t.TempDir(), name+".xsh")
		raw := "[SessionInfo]\nVersion=8.1\n[Connection]\nProtocol=SSH\nHost=test.invalid\n[Connection:Authentication]\nUserKey=" + name
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	rows, err := xshell.Read(paths)
	if err != nil || len(rows) != 2 || rows[0].KeyLabel == rows[1].KeyLabel {
		t.Fatal("unproven suffix equivalence merged distinct references")
	}
	first, second := localImportKey(t, "team.pem", false), localImportKey(t, "team.pri.pem", false)
	keys, failed := readXshellKeys([]string{first, second})
	if failed != 0 {
		t.Fatal("invalid test keys")
	}
	keys.match(fromXshell(rows))
	for _, row := range rows {
		choice := keys.byID[row.Profile.ID]
		if choice == nil || filepath.Base(choice.Peek()) != row.Profile.Name+".pem" {
			t.Fatal("literal names should receive independent matching keys")
		}
		choice.Set("")
	}
}

func TestImportXshellOverwriteCredential(t *testing.T) {
	for _, method := range []string{"password", "key"} {
		t.Run(method, func(t *testing.T) {
			old := profile.Profile{ID: "saved", Group: "Xshell", Name: "node", Host: "node.invalid",
				User: "test", Port: 22, Auth: method, CredentialRef: "fixture"}
			if method == "key" {
				old.KeyPath = localImportKey(t, "team.pem", true)
			}
			base := profile.Data{Version: 2}
			old.Binding = base.Binding(old)
			base = base.With(old, false)
			incoming := profile.Profile{ID: "source", Name: old.Name, Host: old.Host, User: old.User, Port: old.Port, Auth: method}
			v := newImportView(fromXshell([]xshell.Record{{Profile: incoming}}))
			b, err := v.snapshot().selection()
			if err != nil {
				t.Fatal(err)
			}
			b.Profiles[0].KeyPath = old.KeyPath
			req := v.request()
			plan, err := req.plan(b, base, profile.Overwrite)
			p, ok := plan.Data.Find(old.ID)
			if err != nil || !ok || p.Auth != method || p.AuthHint != "" || p.Binding != old.Binding ||
				p.CredentialRef != old.CredentialRef || len(plan.Data.Retired) != 0 {
				t.Fatal("unchanged direct login lost its vault binding")
			}
			if b.Profiles[0].Auth != "pending" {
				t.Fatal("preview changed source")
			}
			plan, err = req.plan(b, base, profile.Rename)
			p, ok = plan.Data.Find(plan.IDs[incoming.ID])
			if err != nil || !ok || p.Auth != "pending" || p.CredentialRef != "" {
				t.Fatal("renamed copy bypassed confirmation")
			}
			if method == "key" {
				b.Profiles[0].KeyPath = ""
			} else {
				b.Profiles[0].Host = "other.invalid"
			}
			plan, err = req.plan(b, base, profile.Overwrite)
			p, ok = plan.Data.Find(old.ID)
			if err != nil || !ok || p.Auth != "pending" || p.CredentialRef != "" || len(plan.Data.Retired) != 1 {
				t.Fatal("changed identity inherited a confirmed login")
			}
		})
	}
}

func TestImportXshellCancelKeyPicker(t *testing.T) {
	rows, err := xshell.Read([]string{localImportFixture(t)})
	if err != nil {
		t.Fatal(err)
	}
	a, w := fixtureWindow(t)
	a.previewWithPicker(fromXshell(rows), nil, func(mygo.OpenDialogOptions) ([]string, error) {
		return nil, nil
	})
	w.Frame()
	if err := w.Click("Choose OpenSSH keys…"); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		w.Frame()
		if w.HasText("Optional. In Xshell") {
			break
		}
	}
	if !w.HasText("Optional. In Xshell") || w.HasText("Clear key links") || len(a.data.Profiles) != 0 {
		t.Fatal("cancel changed the preview or wrote profiles")
	}
}
