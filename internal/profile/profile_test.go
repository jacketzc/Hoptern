package profile

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestQuick(t *testing.T) {
	for addr, host := range map[string]string{"me@host:22": "host", "me@[::1]:22": "::1", "ssh://me@[::1]": "::1", "::1": "::1", "host": "host"} {
		p, e := Parse(addr)
		if e != nil || p.Host != host || p.Port != 22 {
			t.Fatal(addr, p, e)
		}
	}
	for _, s := range []string{"u:pass@host", "a@b@h", "u@host:0", "u@[::1]:65536", "u@", "ssh://x:y@host", "host/path", "*:22", "u@h:abc"} {
		if _, e := Parse(s); e == nil {
			t.Error("invalid address accepted")
		}
	}
}

func TestRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hoptern")
	d, f, e := Load(dir)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = Load(dir); e == nil {
		t.Fatal("missing lock")
	}
	p, _ := Parse("me@[::1]:2022")
	p.KeyPath = filepath.Join(dir, "id")
	p.Group = "lab"
	if e = p.Prepare(); e != nil {
		t.Fatal(e)
	}
	d = d.With(p, false)
	p.Name = "edited"
	d = d.With(p, false)
	if e = d.Save(dir); e != nil {
		t.Fatal(e)
	}
	f.Close()
	got, f, e := Load(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if !reflect.DeepEqual(d, got) || len(got.Profiles) != 1 || len(got.With(p, true).Profiles) != 0 {
		t.Fatal(got)
	}
	path := filepath.Join(dir, "profiles.json")
	b, _ := os.ReadFile(path)
	info, _ := os.Stat(path)
	if strings.ContainsAny(string(b), "\x00") || strings.Contains(strings.ToLower(string(b)), "pass") || os.PathSeparator == '/' && info.Mode().Perm() != 0600 {
		t.Fatal("unsafe file")
	}
}

func TestCorruptProfilesArePreserved(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "profiles.json")
	for _, bad := range []string{"{", "null", `{"Version":99}`} {
		if e := os.WriteFile(file, []byte(bad), 0600); e != nil {
			t.Fatal(e)
		}
		if _, lock, e := Load(dir); e == nil {
			lock.Close()
			t.Fatal("invalid store accepted")
		}
		if b, e := os.ReadFile(file); e != nil || string(b) != bad {
			t.Fatal("invalid store overwritten")
		}
	}
}

func TestProfileLockRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.Symlink(target, filepath.Join(dir, "lock")); err != nil {
		t.Fatal(err)
	}
	if _, lock, err := Load(dir); err == nil {
		lock.Close()
		t.Fatal("accepted redirected lock")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("lock created outside profile: %v", err)
	}
}

func TestExperienceDefaultsAndMigration(t *testing.T) {
	dir := t.TempDir()
	check := func() Data {
		t.Helper()
		d, f, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		p := d.Settings
		wantTray := runtime.GOOS == "windows"
		if !p.EnterCopy || p.WorkspaceLayout != "Islands" || p.HistoryMiB != 10 {
			t.Fatal("missing workspace defaults")
		}
		if !p.RestoreWindow || p.Tray != wantTray || p.HideOnClose != wantTray || p.ShowHidden || p.DoubleClickEdit || p.GlobalTransfers != 4 || p.HostTransfers != 2 || p.RateLimit != 0 || p.Notifications != "batch" {
			t.Fatalf("defaults %+v", p)
		}
		return d
	}
	check()
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(`{"Version":2,"Settings":{"Zoom":125,"Points":14,"Language":"zh","RightPaste":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	d := check()
	if !d.LegacyRate || !d.Settings.RightPaste || d.Settings.Points != 14 || d.Settings.Zoom != 125 || d.Settings.Language != "zh" {
		t.Fatal("old preferences lost")
	}
	d.Settings.RestoreWindow = false
	d.Settings.Tray, d.Settings.HideOnClose = false, false
	d.Settings.EnterCopy, d.Settings.WorkspaceLayout, d.Settings.HistoryMiB = false, "Classic", 101
	d.Settings.HostTransfers = 3
	if err := d.Save(dir); err != nil {
		t.Fatal(err)
	}
	got, lock, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if got.Settings.EnterCopy || got.Settings.WorkspaceLayout != "Classic" || got.Settings.HistoryMiB != 101 {
		t.Fatal("explicit settings lost")
	}
	if got.LegacyRate || got.Settings.RestoreWindow || got.Settings.Tray || got.Settings.HideOnClose || got.Settings.HostTransfers != 3 {
		t.Fatal("explicit preferences lost")
	}
}

func TestTrayPreferences(t *testing.T) {
	for _, tc := range []struct {
		fields string
		tray   bool
		hide   bool
	}{
		{`"Tray":false`, false, false},
		{`"Tray":true`, true, runtime.GOOS == "windows"},
		{`"Tray":false,"HideOnClose":true`, false, true},
		{`"Tray":true,"HideOnClose":false`, true, false},
		{`"HideOnClose":false`, runtime.GOOS == "windows", false},
	} {
		dir := t.TempDir()
		raw := `{"Version":2,"Settings":{"Zoom":100,"Points":12,` + tc.fields + `}}`
		if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		d, lock, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		lock.Close()
		if d.Settings.Tray != tc.tray || d.Settings.HideOnClose != tc.hide {
			t.Errorf("unexpected close behavior for %s", tc.fields)
		}
	}
}
