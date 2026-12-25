package main

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestGitBashEntries(t *testing.T) {
	a, w := fixtureWindow(t)
	windows := runtime.GOOS == "windows"
	if a.keyText("gitBash") != "" || a.keyText("local") != "Ctrl+Shift+L" || validateKeys(nil) != nil {
		t.Fatal("unexpected default shortcuts")
	}
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	for _, label := range []string{"File", "New"} {
		click(label)
		if w.HasExactText("Git Bash") != windows || !w.HasText("Local terminal") {
			t.Fatal("incorrect platform menu", label)
		}
		w.Key(0, ui.KeyEscape)
		w.Frame()
	}
	a.data.Settings.GitBashPath = filepath.Join(t.TempDir(), "missing.exe")
	a.settings()
	w.Frame()
	click("Terminal")
	if w.HasExactText("Git Bash") != windows {
		t.Fatal("incorrect platform preference")
	}
	if windows {
		mappingWait(t, w, func() bool { return w.HasText("Invalid Git Bash path") })
	}
	click("Apply")
	if a.modal.Peek() || a.data.Settings.Keys["gitBash"] != "" {
		t.Fatal("optional shortcut or stale path blocked unrelated settings")
	}
	d := importFixture()
	d.Settings.Keys = map[string]string{"gitBash": "Ctrl+Shift+G"}
	if err := validateImport(d); err != nil {
		t.Fatal("Windows binding rejected during import", err)
	}
	a.data.Settings.Keys = d.Settings.Keys
	if !windows && (a.keyText("gitBash") != "" || a.shortcut(ui.Ctrl|ui.Shift, ui.KeyG)) {
		t.Fatal("Windows shortcut active on Linux")
	}
}
