package profile

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestGitBashDevicePreference(t *testing.T) {
	dir := t.TempDir()
	d, lock, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.Settings.GitBashPath != "" {
		lock.Close()
		t.Fatal("auto-detection must start with an empty setting")
	}
	d.Settings.GitBashPath = filepath.Join(dir, "便携 Git", "bin", "bash.exe")
	d.Settings.Keys = map[string]string{"gitBash": "Ctrl+Shift+G"}
	err = d.Save(dir)
	lock.Close()
	if err != nil {
		t.Fatal(err)
	}
	got, lock, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if got.Settings.GitBashPath != d.Settings.GitBashPath {
		t.Fatal("lost explicit local choice")
	}
	raw, err := json.Marshal(got.Backup(BackupParts{Preferences: true}))
	if err != nil || bytes.Contains(raw, []byte("GitBashPath")) {
		t.Fatal("exported device-specific installation", err)
	}
	b, err := DecodeBackup(raw)
	if err != nil {
		t.Fatal(err)
	}
	b.Preferences.GitBashPath = "foreign"
	base := Data{Version: 2, Settings: Settings{GitBashPath: "local"}}
	next, _, err := b.Merge(base, Skip)
	if err != nil || next.Settings.GitBashPath != "local" || next.Settings.Keys["gitBash"] != "Ctrl+Shift+G" {
		t.Fatal("import replaced local path or lost shortcut", err)
	}
}
