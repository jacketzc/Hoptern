package main

import (
	"slices"
	"testing"
)

func TestWindowsFilePlaces(t *testing.T) {
	for _, name := range []string{`\\host\share`, `\\host\中文\folder`} {
		if !validShare(name) {
			t.Fatalf("rejected %q", name)
		}
	}
	for _, name := range []string{`\\host`, `\\host\`, `\\?\C:\`, `\\.\Device`, `relative`} {
		if validShare(name) {
			t.Fatalf("accepted %q", name)
		}
	}
	seen := 0
	drives := accessibleDrives(1<<2|1<<4|1<<25, func(name string) bool { seen++; return name != `E:\` })
	if seen != 3 || !slices.Equal(drives, []string{`C:\`, `Z:\`}) {
		t.Fatal("drive filtering", drives)
	}
}

func TestWindowsFileParent(t *testing.T) {
	for dir, parent := range map[string]string{
		`C:\`: "", `C:\folder`: `C:\`, `\\host\share\`: "", `\\host\share`: "", `\\host\share\child`: `\\host\share\`,
	} {
		p := filePane{dir: dir}
		if got := p.parentDir(); got != parent {
			t.Errorf("parent of %q = %q, want %q", dir, got, parent)
		}
	}
}
