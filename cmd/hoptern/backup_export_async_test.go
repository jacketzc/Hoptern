package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/credential"
	"github.com/jacketzc/Hoptern/internal/profile"
)

// Release the worker only after the UI has changed. The deadline is a
// deadlock guard, not part of the ordering being tested.
func exportBarrier(t *testing.T) (pause func(), entered <-chan struct{}, release func()) {
	started, gate := make(chan struct{}), make(chan struct{})
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	return func() {
		close(started)
		select {
		case <-gate:
		case <-time.After(5 * time.Second):
			t.Error("export blocked the UI")
		}
	}, started, release
}

func awaitExportWorker(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("worker timeout")
	}
}

func TestBackupExportLatestProjection(t *testing.T) {
	a, w := fixtureWindow(t)
	a.data = exportFixture()
	f := a.newExportForm(nil, "")
	pause, started, release := exportBarrier(t)
	project := f.actions.project
	var calls atomic.Int32
	f.actions.project = func(parts profile.BackupParts, ids, groups map[string]bool) (profile.Backup, []string, error) {
		switch calls.Add(1) {
		case 1:
			pause()
		case 2:
			if len(ids) != 1 || !ids["two"] {
				t.Error("intermediate projection was not coalesced")
			}
		default:
			t.Error("unexpected validation")
		}
		return project(parts, ids, groups)
	}
	f.showExport()
	awaitExportWorker(t, started)
	w.Frame()
	for _, label := range []string{"Clear all", "Select all", "Clear all"} {
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	f.tree.selectMatching("other", ui.CheckOn)
	f.refresh()
	f.page.Set(1)
	w.Frame()
	f.prepare()
	if f.plan.Peek() != nil || f.busy.Peek() || f.review.Peek() != nil || calls.Load() != 1 {
		t.Fatal("pending validation permitted stale review")
	}
	release()
	awaitExport(t, w, func() bool { return f.plan.Peek() != nil })
	p := f.plan.Peek()
	if calls.Load() != 2 || !p.valid() || len(p.backup.Profiles) != 1 || p.backup.Profiles[0].ID != "two" {
		t.Fatal("stale selection replaced current projection")
	}
	if !w.HasText("Saved passwords") {
		t.Fatal("security page did not refresh")
	}
	f.cancelForm()
	w.Frame()
}

func TestBackupExportCancelInFlight(t *testing.T) {
	for _, stage := range []string{"vault", "encode", "key picker", "save picker"} {
		t.Run(stage, func(t *testing.T) {
			a, w := fixtureWindow(t)
			dir := t.TempDir()
			key := filepath.Join(dir, "synthetic")
			target := filepath.Join(dir, "cancelled.hoptern")
			d := exportFixture()
			d.Profiles[0].KeyPath = key
			d.Profiles[1].CredentialRef = "fixture"
			d.Profiles[1].Binding = d.Binding(d.Profiles[1])
			a.data = d
			f := a.newExportForm(nil, "")
			f.showExport()
			awaitExport(t, w, func() bool { return f.plan.Peek() != nil })
			if !f.plan.Peek().valid() {
				t.Fatal("invalid test projection")
			}
			pause, started, release := exportBarrier(t)
			var encodes, lookups atomic.Int32
			rawKey := []byte("synthetic")
			f.actions.get = func(ctx context.Context, _, _, _ string) (string, error) {
				lookups.Add(1)
				pause()
				if ctx.Err() != context.Canceled {
					t.Error("vault context still live")
				}
				return "fixture", nil
			}
			f.actions.readKey = func(string) ([]byte, error) { return rawKey, nil }
			f.actions.encode = func(p archive.Payload, _ string) ([]byte, error) {
				encodes.Add(1)
				if stage == "encode" {
					if len(p.Keys) != 1 {
						t.Error("test key was not collected")
					}
					pause()
				}
				return []byte("synthetic ciphertext"), nil
			}
			f.actions.open = func(mygo.OpenDialogOptions) ([]string, error) { pause(); return []string{key}, nil }
			f.actions.save = func(mygo.SaveDialogOptions) (string, error) { pause(); return target, nil }
			f.password.Set("synthetic fixture")
			f.confirm.Set(f.password.Peek())
			if stage == "save picker" {
				f.prepare()
				awaitExport(t, w, func() bool { return f.review.Peek() != nil })
			}
			// Wait for the posted completion before checking the replacement.
			done := make(chan struct{}, 2)
			var jobs atomic.Int32
			f.actions.run = func(job func()) {
				jobs.Add(1)
				a.jobs.Go(func() { job(); done <- struct{}{} })
			}
			switch stage {
			case "vault":
				f.passwords.Set(true)
				f.prepare()
			case "encode":
				f.keys.Set(true)
				f.picked[key] = key
				f.prepare()
			case "key picker":
				f.keys.Set(true)
				f.pick(key)
			case "save picker":
				f.saveAs()
			}
			awaitExportWorker(t, started)
			w.Frame()
			if err := w.Click("Cancel"); err != nil {
				t.Fatal(err)
			}
			w.Frame()
			if f.ctx.Err() != context.Canceled || f.password.Peek() != "" || f.confirm.Peek() != "" {
				t.Fatal("cancel did not retire form")
			}
			other := &dialog{build: func() { ui.Text("Replacement") }}
			a.show(other)
			w.Frame()
			release()
			awaitExportWorker(t, done)
			w.Frame()
			w.Frame()
			if !a.modal.Peek() || len(a.dialogs) != 1 || a.dialogs[0] != other || !w.HasText("Replacement") || jobs.Load() != 1 {
				t.Fatal("late callback disturbed replacement or started publication")
			}
			if len(f.picked) != 0 || len(f.ciphertext) != 0 || f.problem.Peek() != (message{}) {
				t.Fatal("late result retained")
			}
			if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("cancelled export published")
			}
			if stage == "vault" && (lookups.Load() != 1 || encodes.Load() != 0) {
				t.Fatal("vault cancellation carried on to encryption")
			}
			if stage == "encode" && (encodes.Load() != 1 || rawKey[0] != 0 || f.review.Peek() != nil) {
				t.Fatal("cancelled encryption retained key or review")
			}
		})
	}
}

func TestBackupExportPublication(t *testing.T) {
	a, w := fixtureWindow(t)
	d := exportFixture()
	d.Profiles[0].CredentialRef = "fixture"
	d.Profiles[0].Binding = d.Binding(d.Profiles[0])
	a.data = d
	f := a.newExportForm(nil, "")
	target := filepath.Join(t.TempDir(), "fixture.hoptern")
	f.actions.save = func(mygo.SaveDialogOptions) (string, error) { return target, nil }
	f.actions.get = func(context.Context, string, string, string) (string, error) {
		return strings.Repeat("x", exportSecretLimit+1), nil
	}
	var encoded atomic.Int32
	f.actions.encode = func(p archive.Payload, _ string) ([]byte, error) {
		encoded.Add(1)
		if len(p.Auth) != 0 {
			t.Error("unavailable credentials retained")
		}
		return []byte("synthetic ciphertext"), nil
	}
	f.showExport()
	awaitExport(t, w, func() bool { return f.plan.Peek() != nil })
	f.password.Set("synthetic fixture")
	f.confirm.Set(f.password.Peek())
	f.passwords.Set(true)
	f.prepare()
	awaitExport(t, w, func() bool { return !f.busy.Peek() })
	if f.problem.Peek().kind != failed || f.review.Peek() != nil || encoded.Load() != 0 {
		t.Fatal("over-limit collection was allowed into review or encryption")
	}
	f.actions.get = func(context.Context, string, string, string) (string, error) { return "", credential.ErrLocked }
	f.prepare()
	awaitExport(t, w, func() bool { return f.review.Peek() != nil })
	if encoded.Load() != 1 || f.review.Peek().missing != 1 || f.review.Peek().failed != 1 ||
		!w.HasText("Exclude unavailable and save…") || !w.HasText("Retry") || w.HasText("Save as…") {
		t.Fatal("unavailable secrets require explicit exclusion")
	}
	// Delay the committed write until a different modal owns the UI.
	pause, started, release := exportBarrier(t)
	runs := 0
	f.actions.run = func(job func()) {
		runs++
		if runs == 2 {
			a.jobs.Go(func() { pause(); job() })
		} else {
			a.jobs.Go(job)
		}
	}
	if err := w.Click("Exclude unavailable and save…"); err != nil {
		t.Fatal(err)
	}
	awaitExport(t, w, func() bool { return !a.modal.Peek() })
	awaitExportWorker(t, started)
	other := &dialog{build: func() { ui.Text("Replacement") }}
	a.show(other)
	w.Frame()
	release()
	awaitExport(t, w, func() bool { return a.notice.Peek().kind != info })
	raw, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(raw, []byte("synthetic ciphertext")) || a.notice.Peek().kind != passed || runs != 2 {
		t.Fatal("confirmed encrypted payload was not published exactly once")
	}
	if len(a.dialogs) != 1 || a.dialogs[0] != other || !a.modal.Peek() || !w.HasText("Replacement") {
		t.Fatal("write completion changed the replacement dialog")
	}
}
