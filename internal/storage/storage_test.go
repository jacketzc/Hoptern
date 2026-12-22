package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirectories(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(v, home)
	}
	for _, v := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(v, "")
	}
	check := func(c, d, k string) {
		t.Helper()
		config, data, cache, err := Directories()
		if err != nil || config != filepath.Join(home, c) || data != filepath.Join(home, d) || cache != filepath.Join(home, k) {
			t.Fatal("unexpected directories", config, data, cache, err)
		}
	}
	if os.PathSeparator == '\\' {
		t.Setenv("APPDATA", filepath.Join(home, "漫游"))
		t.Setenv("LOCALAPPDATA", filepath.Join(home, "本地"))
		check("漫游/Hoptern", "本地/Hoptern", "本地/Hoptern/Cache")
	} else {
		check(".config/hoptern", ".local/share/hoptern", ".cache/hoptern")
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "c"))
		t.Setenv("XDG_DATA_HOME", filepath.Join(home, "d"))
		t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "k"))
		check("c/hoptern", "d/hoptern", "k/hoptern")
	}
}
