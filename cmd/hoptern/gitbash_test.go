package main

import (
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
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

func TestGitBashInactiveShortcutRoundTrip(t *testing.T) {
	// Exercise the Linux command set on Windows builders too.
	if runtime.GOOS == "windows" {
		original, all := commands, allCommands
		t.Cleanup(func() { commands, allCommands = original, all })
		commands = slices.DeleteFunc(slices.Clone(commands), func(c command) bool { return c.id == "gitBash" })
		allCommands = slices.Concat(commands, fileCommands)
	}
	a, w := fixtureWindow(t)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	const binding = "Ctrl+Shift+G"
	parts := profile.BackupParts{Preferences: true}
	b := a.data.Backup(parts)
	b.Preferences.Keys = map[string]string{"gitBash": binding}
	a.reviewBackup(b, profile.BackupSummary{}, nil)
	w.Frame()
	click("I trust the programs, arguments and settings in this backup")
	click("Import")
	mappingWait(t, w, func() bool { return !a.writing && !a.modal.Peek() })
	if a.data.Settings.Keys["gitBash"] != binding {
		t.Fatal("import dropped the Windows binding")
	}

	a.settings()
	w.Frame()
	click("Shortcuts")
	if w.HasExactText("Git Bash") {
		t.Fatal("inactive shortcut visible")
	}
	click("Send Ctrl+K to focused terminal")
	click("Apply")
	if a.modal.Peek() || !a.data.Settings.TerminalCtrlK {
		t.Fatal("unrelated preference was not applied")
	}
	if a.keyText("gitBash") != "" || a.shortcut(ui.Ctrl|ui.Shift, ui.KeyG) {
		t.Fatal("inactive shortcut became active")
	}
	file := filepath.Join(t.TempDir(), "preferences.json")
	if err := saveBackup(file, a.data.Backup(parts)); err != nil {
		t.Fatal(err)
	}
	exported, err := readBackup(file)
	if err != nil {
		t.Fatal(err)
	}
	if exported.Preferences.Keys["gitBash"] != binding {
		t.Fatal("applying preferences dropped the Windows binding from the export")
	}
}
