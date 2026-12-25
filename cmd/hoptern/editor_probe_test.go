package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

// Leave the SSH banner pending while the editor processes other events.
func stalledProbe(t *testing.T) profile.Profile {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return profile.Profile{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, User: "fixture", Name: "Draft"}
}

func TestEditorProbeOwnsDraft(t *testing.T) {
	a, w := jumpEditor(t)
	a.ssh = remote.New(a.dir)
	t.Cleanup(func() { a.ssh.Close(); a.jobs.Wait() })
	p := mixedPeer(t)
	p.ID, p.Name = "", "Draft"
	a.editor(p)
	w.Frame()
	owner := a.dialogs[0]
	secret := rand.Text()
	w.Type(secret)
	jumpClick(t, w, "Remember password on save")
	jumpClick(t, w, "Advanced")
	jumpClick(t, w, "Test")
	a.ask("queued", "OK", func() {}, nil)
	mappingWait(t, w, func() bool { return w.HasText("Trust and connect") })
	if len(a.dialogs) != 2 || a.dialogs[0] != owner || !w.HasText("Target · ") || w.HasText("queued") {
		t.Fatal("host confirmation displaced the editor or the queue")
	}
	if !w.Focused("Cancel") {
		t.Fatal("trust must default to cancel")
	}
	w.Key(0, ui.KeyRight)
	if !w.Focused("Trust and connect") {
		t.Fatal("nested authentication actions unreachable")
	}
	w.Key(0, ui.KeyEnter)
	mappingWait(t, w, func() bool { return w.HasText("Connection test succeeded") })
	if a.dialogs[0] != owner || !w.HasText("Effective 15 s") || len(a.saves) != 0 || len(a.data.Profiles) != 0 {
		t.Fatal("test changed page, dialog, or saved data")
	}
	jumpClick(t, w, "Basic")
	jumpType(t, w, "Name", "Updated")
	jumpType(t, w, "Group", "Synthetic")
	if !w.HasText("Connection test succeeded") {
		t.Fatal("metadata edit cleared test result")
	}
	jumpClick(t, w, "Save")
	select {
	case req := <-a.saves:
		saved, ok := req.data.Find(req.id)
		if !ok || saved.Group != "Synthetic" || saved.Name != "Updated" || req.input != secret {
			t.Fatal("explicit save lost the draft, password or remember choice")
		}
	default:
		t.Fatal("explicit save was not sent to writer")
	}
}

func TestEditorProbeInvalidation(t *testing.T) {
	a, w := fixtureWindow(t)
	p := stalledProbe(t)
	a.editor(p)
	w.Frame()
	owner := a.dialogs[0]
	jumpClick(t, w, "Test")
	first := a.testing
	if first == nil || !w.Focused("Password") {
		t.Fatal("test moved focus")
	}
	w.Key(0, ui.KeyEnter)
	w.Frame()
	jumpType(t, w, "Name", "Updated")
	jumpClick(t, w, "Port mappings")
	if a.testing != first || len(a.tabs) != 0 || len(a.data.Profiles) != 0 || a.dialogs[0] != owner {
		t.Fatal("implicit submit, metadata edit or navigation interrupted the test")
	}
	jumpClick(t, w, "Basic")
	jumpType(t, w, "Username", "changed")
	if a.testing != nil || w.HasText("Testing…") || w.HasText("Test cancelled") {
		t.Fatal("identity change did not invalidate the test")
	}
	jumpClick(t, w, "Test")
	second := a.testing
	first.complete(nil)
	if second == nil || a.testing != second || w.HasText("Connection test succeeded") {
		t.Fatal("old result affected restarted test")
	}
	jumpClick(t, w, "Close")
	if a.testing != nil || a.modal.Peek() {
		t.Fatal("close did not revoke test")
	}
	a.editor(p)
	w.Frame()
	jumpClick(t, w, "Test")
	third := a.testing
	second.complete(context.Canceled)
	a.post(func() { first.complete(context.DeadlineExceeded) })
	late := make(chan error, 1)
	go func() {
		_, err := (authFlow{a: a, probe: second}).ask(t.Context(), authQuestion{host: "obsolete"})
		late <- err
	}()
	mappingWait(t, w, func() bool { return len(late) != 0 })
	if !errors.Is(<-late, context.Canceled) || third == nil || a.testing != third || a.dialogs[0] == owner || !w.HasText("Stop test") || w.HasText("obsolete") {
		t.Fatal("closed editor affected replacement")
	}
	jumpClick(t, w, "Stop test")
}

func TestEditorProbeNestedRounds(t *testing.T) {
	a, w := fixtureWindow(t)
	p := stalledProbe(t)
	a.editor(p)
	w.Frame()
	jumpClick(t, w, "Test")
	r := a.testing
	if r == nil {
		t.Fatal("missing test")
	}
	j := profile.Profile{ID: "jump", User: "tester", Host: "127.0.0.1", Port: 22, Auth: "key", CredentialRef: rand.Text()}
	d := profile.Data{Profiles: []profile.Profile{j}}
	d.Profiles[0].Binding = d.Binding(j)
	flow := authFlow{a: a, probe: r, get: func(context.Context, string, string, string) (string, error) {
		return "", errors.New("synthetic vault unavailable")
	}}
	prompts := flow.prompts(d, p, "")
	done := make(chan error, 1)
	go func() {
		e := effective(j, d.Settings)
		if _, err := prompts.Secret(t.Context(), e, true); err != nil {
			done <- err
			return
		}
		for _, name := range []string{"Round one", "Round two"} {
			if _, err := prompts.Challenge(t.Context(), effective(p, d.Settings), false, name, "", []string{"Code"}, []bool{false}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	mappingWait(t, w, func() bool { return w.HasText("Key passphrase") })
	if !w.HasText("Jump · ") || !w.HasText("Saved credential unavailable") || w.HasExactText("Remember") {
		t.Fatal("wrong jump credential prompt")
	}
	w.Type(rand.Text())
	jumpClick(t, w, "Continue")
	mappingWait(t, w, func() bool { return w.HasText("Round one") })
	if !w.HasText("Target · ") || w.HasExactText("Remember") {
		t.Fatal("wrong challenge controls")
	}
	w.Type(rand.Text())
	jumpClick(t, w, "Continue")
	mappingWait(t, w, func() bool { return w.HasText("Round two") })
	w.Key(0, ui.KeyEscape)
	mappingWait(t, w, func() bool { return len(done) > 0 && a.testing == nil })
	if !errors.Is(<-done, context.Canceled) || !a.modal.Peek() || !w.HasText("Test cancelled") || !w.Focused("Password") {
		t.Fatal("Escape did not cancel only the child and restore editor focus")
	}
}

func TestEditorProbeTimeout(t *testing.T) {
	a, w := fixtureWindow(t)
	p := stalledProbe(t)
	p.Timeout = 1
	a.editor(p)
	w.Frame()
	jumpClick(t, w, "Test")
	mappingWait(t, w, func() bool { return a.testing == nil })
	if !a.modal.Peek() || !w.HasText("Test failed") || !w.HasText("deadline exceeded") {
		t.Fatal("timeout did not stay in editor")
	}
}
