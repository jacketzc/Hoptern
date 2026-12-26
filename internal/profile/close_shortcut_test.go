package profile

import (
	"encoding/json"
	"testing"
)

func TestCloseWithCtrlWMigration(t *testing.T) {
	dir := t.TempDir()
	d, lock, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	if d.Settings.CloseWithCtrlW {
		t.Fatal("expected opt-in")
	}
	d.Settings.CloseWithCtrlW = true
	d.Settings.Keys = map[string]string{"close": "Ctrl+Shift+G"}
	if err := d.Save(dir); err != nil {
		t.Fatal(err)
	}
	d, lock, err = Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if !d.Settings.CloseWithCtrlW || d.Settings.Keys["close"] != "Ctrl+Shift+G" {
		t.Fatal("independent binding lost at restart")
	}
	for _, present := range []bool{false, true} {
		source := portableFixture(t)
		source.Settings.CloseWithCtrlW = false
		b := source.Backup(BackupParts{Preferences: true, Profiles: true})
		if !present {
			b.Preferences.CloseWithCtrlW = nil
		}
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		b, err = DecodeBackup(raw)
		if err != nil {
			t.Fatal(err)
		}
		part, _, err := b.Subset(map[string]bool{"target": true}, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if present {
			*b.Preferences.CloseWithCtrlW = true
		}
		plan, err := part.Plan(d, Skip)
		if err != nil || plan.Data.Settings.CloseWithCtrlW == present {
			t.Fatal("absent or explicit backup preference lost", err)
		}
	}
}
