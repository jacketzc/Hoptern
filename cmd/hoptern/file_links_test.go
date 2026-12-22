package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func TestFileKeyScope(t *testing.T) {
	a, tab, w := browserWindow(t)
	p := tab.files.local
	dir := t.TempDir()
	folder := filepath.Join(dir, "child")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "item"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.readFiles(tab, p, dir)
	awaitFiles(t, w, p)
	p.table.Focus()
	w.Key(ui.Ctrl, ui.KeyA)
	w.Frame()
	if p.selected.PeekLen() != 2 {
		t.Fatal("select all")
	}
	w.Key(ui.Ctrl, ui.KeyL)
	w.Frame()
	w.Type("unfinished")
	w.Key(ui.Ctrl|ui.Shift, ui.KeyN)
	w.Key(0, ui.KeyDelete)
	w.Frame()
	if a.modal.Peek() || !p.addressBox.FocusWithin() {
		t.Fatal("file shortcut escaped address input")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if !p.table.FocusWithin() || p.address.Peek() != dir {
		t.Fatal("address cancel")
	}
	w.Key(ui.Ctrl, ui.KeyF)
	w.Frame()
	w.Type("child")
	awaitFiles(t, w, p)
	w.Key(0, ui.KeyEscape)
	awaitFiles(t, w, p)
	if p.filter.Peek() != "" || !p.table.FocusWithin() {
		t.Fatal("filter cancel")
	}
	w.Key(ui.Ctrl|ui.Shift, ui.KeyN)
	w.Frame()
	if !a.modal.Peek() || !w.HasText("New folder") {
		t.Fatal("new folder shortcut")
	}
	w.Key(0, ui.KeyEscape)
	w.Frame()
	if err := w.Click("child"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	w.Key(0, ui.KeyEnter)
	awaitFiles(t, w, p)
	if p.dir != folder {
		t.Fatal("enter did not open folder")
	}
	w.Key(0, ui.KeyBackspace)
	awaitFiles(t, w, p)
	if p.dir != dir {
		t.Fatal("backspace did not return to parent")
	}
}

func TestQueueAttention(t *testing.T) {
	tasks := []transfer.Task{
		{ID: "parent", State: transfer.Failed, Reason: transfer.ChildFailed},
		{ID: "failed", Parent: "parent", State: transfer.Failed},
		{ID: "missing", Parent: "parent", State: transfer.Paused, Reason: transfer.MissingLocal},
		{ID: "manual", State: transfer.Paused},
		{ID: "conflict", State: transfer.Conflict},
	}
	if ids := queueIssues(tasks, ""); !slices.Equal(ids, []string{"failed", "missing", "conflict"}) {
		t.Fatal(ids)
	}
	a, _, _ := browserWindow(t)
	if a.queueStatus(transfer.Task{State: transfer.Verifying, Phase: transfer.Publish, Offset: 5, Size: 5}) != "Publishing" {
		t.Fatal("lost publication stage")
	}
}
