package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func portableFixture(t *testing.T) Data {
	t.Helper()
	dir := t.TempDir()
	d, f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	key := filepath.Join(dir, "id_fixture")
	if err = os.WriteFile(key, []byte("PRIVATE-BYTES"), 0600); err != nil {
		t.Fatal(err)
	}
	d.Settings.Language = "zh"
	d.Settings.LocalArgs = []string{"--login"}
	d.Settings.Keys = map[string]string{"new": "Ctrl+Shift+N"}
	d.Profiles = []Profile{
		{ID: "target", Name: "Target", User: "user", Host: "target.invalid", Port: 22, JumpID: "jump", Auth: "key", KeyPath: key, Favorite: true, Group: "Lab", CredentialRef: "SECRET-ID", Binding: "SECRET-BINDING"},
		{ID: "jump", Name: "Jump", User: "test", Host: "jump.invalid", Port: 2022},
	}
	d.Groups = []Group{{Path: "Lab", Folded: true}, {Path: "Empty"}}
	d.Mappings = []Mapping{{ID: "mapping", ProfileID: "target", Name: "Proxy", Kind: SOCKS, ListenIP: "127.0.0.1", Port: 1080, OnConnect: true, OnLaunch: true}}
	d.Recent = []string{"HISTORY"}
	d.Retired = []Retired{{Ref: "RETIRED-ID"}}
	return d
}

func TestBackupRoundTrip(t *testing.T) {
	original := portableFixture(t)
	raw, err := json.Marshal(original.Backup(BackupParts{true, true, true, true}))
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"PRIVATE-BYTES", "SECRET-ID", "SECRET-BINDING", "HISTORY", "RETIRED-ID", "CredentialRef", "Binding", "Retired", "Recent", "Layout"} {
		if bytes.Contains(raw, []byte(word)) {
			t.Fatalf("unexpected %s", word)
		}
	}
	b, err := DecodeBackup(raw)
	if err != nil {
		t.Fatal(err)
	}
	b.Mappings[0].OnLaunch = true
	b.Mappings[0].OnConnect = true
	next, summary, err := b.Merge(Data{Version: 2}, Skip)
	if err != nil || summary.New != 2 || summary.Mappings != 1 {
		t.Fatal(summary, err)
	}
	dir := t.TempDir()
	if err = next.Save(dir); err != nil {
		t.Fatal(err)
	}
	got, f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, j, r := got.Profiles[0], got.Profiles[1], got.Mappings[0]
	if p.ID == "target" || j.ID == "jump" || p.JumpID != j.ID || !p.Favorite || p.KeyPath != original.Profiles[0].KeyPath || p.CredentialRef != "" || p.Binding != "" || r.ID == "mapping" || r.ProfileID != p.ID || r.OnLaunch || r.OnConnect {
		t.Fatal("route, favorite, key, credential or activation state")
	}
	if !reflect.DeepEqual(got.Settings, original.Settings) || !reflect.DeepEqual(got.Groups, original.Groups) {
		t.Fatal("settings or empty groups lost")
	}
}

func TestBackupDuplicatesAndReferences(t *testing.T) {
	src := portableFixture(t)
	b := src.Backup(BackupParts{Profiles: true, Favorites: true, Mappings: true})
	base, _, err := b.Merge(Data{Version: 2, Settings: src.Settings}, Skip)
	if err != nil {
		t.Fatal(err)
	}
	base.Mappings[0].OnLaunch = true
	base.Profiles[0].Timeout = 80
	base.Profiles[0].CredentialRef = "local"
	base.Profiles[0].Binding = base.Binding(base.Profiles[0])
	before, _ := json.Marshal(base)
	skipped, s, err := b.Merge(base, Skip)
	if err != nil || s.Duplicate != 2 || s.DuplicateMappings != 1 || !reflect.DeepEqual(skipped, base) {
		t.Fatal("skip", s, err)
	}
	renamed, s, err := b.Merge(base, Rename)
	if err != nil || s.New != 2 || len(renamed.Mappings) != 2 || renamed.Profiles[2].Name != "Target (2)" || renamed.Profiles[2].JumpID != renamed.Profiles[3].ID || renamed.Mappings[1].ProfileID != renamed.Profiles[2].ID || !renamed.Profiles[2].Favorite {
		t.Fatal("rename", s, err)
	}
	replaced, _, err := b.Merge(base, Overwrite)
	if err != nil || replaced.Profiles[0].ID != base.Profiles[0].ID || replaced.Profiles[0].Timeout != 0 || replaced.Profiles[0].CredentialRef != "local" || replaced.Mappings[0].ID != base.Mappings[0].ID || replaced.Mappings[0].OnLaunch {
		t.Fatal("overwrite", err)
	}
	b.Profiles[1].Host = "changed.invalid"
	if _, _, err = b.Merge(base, Skip); !errors.Is(err, ErrReference) {
		t.Fatal("linked through unrelated jump", err)
	}
	changed, _, err := b.Merge(base, Overwrite)
	if err != nil || changed.Profiles[0].CredentialRef != "" || len(changed.Retired) != 1 {
		t.Fatal("credential remained valid after jump replacement", err)
	}
	after, _ := json.Marshal(base)
	if !bytes.Equal(before, after) {
		t.Fatal("preview mutated original data")
	}
}

func TestBackupPartial(t *testing.T) {
	src := portableFixture(t)
	only := src.Backup(BackupParts{Favorites: true, Mappings: true})
	raw, _ := json.Marshal(only)
	if bytes.Contains(raw, []byte("target.invalid")) || bytes.Contains(raw, []byte("KeyPath")) {
		t.Fatal("unexpected SSH profile")
	}
	if _, _, err := only.Merge(Data{}, Skip); !errors.Is(err, ErrReference) {
		t.Fatal("accepted unmatched partial import")
	}
	base, _, err := src.Backup(BackupParts{Profiles: true}).Merge(Data{Version: 2}, Skip)
	if err != nil || base.Profiles[0].Favorite || len(base.Mappings) > 0 {
		t.Fatal(err)
	}
	next, _, err := only.Merge(base, Skip)
	if err != nil || !next.Profiles[0].Favorite || next.Mappings[0].ProfileID != base.Profiles[0].ID {
		t.Fatal("partial restore", err)
	}
	base.Profiles[0].Host = "other.invalid"
	if _, _, err = only.Merge(base, Skip); !errors.Is(err, ErrReference) {
		t.Fatal("partial identity mismatch accepted")
	}
}

func TestBackupRejectsBrokenInput(t *testing.T) {
	d := portableFixture(t)
	for i, mutate := range []func(*Backup){
		func(b *Backup) { b.Version++ },
		func(b *Backup) { b.Profiles[0].ID = b.Profiles[1].ID },
		func(b *Backup) { b.Profiles[0].JumpID = "missing" },
		func(b *Backup) { b.Profiles[1].JumpID = "target" },
		func(b *Backup) { b.Favorites[0] = "missing" },
		func(b *Backup) { b.Mappings[0].ProfileID = "missing" },
		func(b *Backup) { b.Mappings = append(b.Mappings, b.Mappings[0]) },
		func(b *Backup) { b.Profiles[0].KeyPath = "relative" },
		func(b *Backup) { b.Preferences.Zoom = 0 },
		func(b *Backup) { b.Preferences.GlobalTransfers = -1 },
	} {
		b := d.Backup(BackupParts{true, true, true, true})
		mutate(&b)
		raw, _ := json.Marshal(b)
		if _, err := DecodeBackup(raw); err == nil {
			t.Fatalf("mutation %d accepted", i)
		}
	}
	for _, raw := range []string{`{"Version":1,"Groups":[{"Path":"test"}],"Recent":[]}`, `{"Version":1,"Groups":[{"Path":"test"}]} {}`, `{"Version":1,"Profiles":[{"ID":"bad","Host":"x.invalid","User":"u","Port":22,"CredentialRef":"bad"}]}`} {
		if _, err := DecodeBackup([]byte(raw)); err == nil {
			t.Fatal("unknown or trailing data")
		}
	}
}
