package transfer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsPaths(t *testing.T) {
	local, remote := Paths(false), Paths(true)
	for _, name := range []string{`C:\目录\a.txt`, `\\server\share\中文\a.txt`} {
		if !local.valid(name) || remote.valid(name) || local.Join(local.Dir(name), local.Base(name)) != name {
			t.Fatal(name)
		}
	}
	for _, name := range []string{`C:abc`, `\root`, `\\.\pipe\bad`, `C:\foo\NUL`} {
		if local.valid(name) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"CON", strings.Repeat("📁", 128), "aux.txt", "LPT1", "a:stream", "a?b", "a.", "a ", `a\b`, "a\n"} {
		if local.ValidName(name) || !remote.ValidName(name) {
			t.Fatal(name)
		}
	}
	if local.Key(`C:\a`) != local.Key(`c:\A`) || remote.Key("/a") == remote.Key("/A") {
		t.Fatal("case folding")
	}
}

func TestWindowsConflictingNames(t *testing.T) {
	for _, name := range []string{"CON.txt", "existing.txt"} {
		m := queue(t, t.TempDir(), fixture)
		req := request(t, false, []byte("incoming"))
		dir := filepath.Dir(req.Destination)
		file := filepath.Join(dir, "Existing.txt")
		must(t, os.WriteFile(file, []byte("original"), 0600))
		req.SetDestination(dir, name)
		must(t, m.Enqueue([]Request{req}))
		j := await(t, m, 0, state(Conflict))
		if m.Action(j.ID, "overwrite", "", false) == nil {
			t.Fatal("unapproved alias replacement")
		}
		must(t, m.Action(j.ID, "rename", "改名.txt", false))
		await(t, m, 0, state(Completed))
		checkFile(t, file, []byte("original"))
		checkFile(t, filepath.Join(dir, "改名.txt"), []byte("incoming"))
	}
}
