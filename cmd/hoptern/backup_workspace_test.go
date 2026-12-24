package main

import (
	"testing"
	"time"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/update"
)

func TestImportWorkspaceWithLocalUpdates(t *testing.T) {
	for _, apply := range []bool{false, true} {
		t.Run(map[bool]string{true: "preferences", false: "connections"}[apply], func(t *testing.T) {
			a, w := fixtureWindow(t)
			if err := a.updates.client.SetAutomatic(true); err != nil {
				t.Fatal(err)
			}
			source := importFixture()
			source.Settings = a.data.Settings
			source.Settings.WorkspaceLayout = "Classic"
			source.Settings.HistoryMiB = 101
			source.Settings.EnterCopy = false
			b := source.Backup(profile.BackupParts{Profiles: true, Preferences: true})
			a.reviewBackup(b, profile.BackupSummary{New: 1}, nil)
			w.Frame()
			option := "Replace local preferences"
			if apply {
				option = "I trust the programs, arguments and settings in this backup"
			}
			if err := w.Click(option); err != nil {
				t.Fatal(err)
			}
			w.Frame()
			if err := w.Click("Import"); err != nil {
				t.Fatal(err)
			}
			until := time.Now().Add(5 * time.Second)
			for time.Now().Before(until) {
				w.Frame()
				if !a.writing && !a.modal.Peek() {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			p := a.data.Settings
			if len(a.data.Profiles) != 1 || a.writing || a.modal.Peek() || len(a.tabs) != 0 {
				t.Fatal("import failed or started a session")
			}
			if a.islands.Peek() == apply || p.EnterCopy == apply || p.HistoryMiB != map[bool]int{true: 101, false: 10}[apply] {
				t.Fatal("workspace preferences not applied as selected")
			}
			if !a.updates.client.Automatic() || !update.New(a.storageDir(), t.TempDir(), "0.1.2", false).Automatic() {
				t.Fatal("local update setting lost on import or restart")
			}
		})
	}
}
