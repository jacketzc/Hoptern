package main

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

func TestRememberAuthenticatedLogin(t *testing.T) {
	a, w := jumpEditor(t)
	a.ssh = remote.New(a.dir)
	t.Cleanup(a.ssh.Close)
	p := mixedPeer(t)
	a.data = a.data.With(p, false)
	login := newLoginSecrets(a.data, p)
	flow := authFlow{a: a, login: login}
	prompts := flow.prompts(a.data, p, "")
	r, err := a.ssh.Reserve(t.Context(), a.destination(p), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan *remote.Shell, 1)
	go func() {
		sh, _ := r.OpenWith(prompts)
		opened <- sh
	}()
	mappingWait(t, w, func() bool { return w.HasText("Trust and connect") })
	jumpClick(t, w, "Trust and connect")
	mappingWait(t, w, func() bool { return w.HasExactText("Remember") })
	secret := rand.Text()
	w.Type(secret)
	jumpClick(t, w, "Remember")
	jumpClick(t, w, "Continue")
	mappingWait(t, w, func() bool { return len(opened) != 0 })
	sh := <-opened
	if sh == nil {
		t.Fatal("loopback login failed")
	}
	defer sh.Close()
	if len(a.saves) != 0 || login.values[p.ID] != secret {
		t.Fatal("prompt wrote before login success or lost input")
	}
	a.rememberLogin(t.Context(), login)
	w.Frame()
	if !a.writing || len(a.saves) != 1 {
		t.Fatal("missing credential transaction")
	}
	req := <-a.saves
	if req.secrets[p.ID] != secret || len(req.secrets) != 1 {
		t.Fatal("wrong credential staged")
	}
	vault := &testVault{}
	saved, err := a.restore.commit(req, a.dir, a.dir, vault)
	req.complete(saved, err)
	w.Frame()
	current, _ := a.data.Find(p.ID)
	if err != nil || current.CredentialRef == "" || current.Binding != a.data.Binding(current) || !a.ssh.Connected(destination(req.data, p)) {
		t.Fatal("credential publication failed or disturbed shell")
	}
	next := authFlow{a: a, login: newLoginSecrets(a.data, current), get: func(_ context.Context, id, binding, ref string) (string, error) {
		if id != p.ID || binding != current.Binding || ref != vault.ref {
			t.Fatal("wrong keyring lookup")
		}
		return secret, nil
	}}
	if value, err := next.prompts(a.data, current, "").Secret(t.Context(), effective(current, a.data.Settings), false); err != nil || value != secret {
		t.Fatal("next login did not read saved credential")
	}
}

func TestRememberLoginScope(t *testing.T) {
	a, w := jumpEditor(t)
	j := profile.Profile{ID: "j", Name: "Jump", User: "tester", Host: "127.0.0.1", Port: 22, Auth: "key"}
	p := profile.Profile{ID: "p", Name: "Target", User: "tester", Host: "127.0.0.1", Port: 23, Auth: "password", JumpID: j.ID}
	a.sshConfigs = []profile.Profile{p}
	if newLoginSecrets(a.data, p) != nil {
		t.Fatal("read-only profile eligible")
	}
	a.sshConfigs = nil
	a.data = a.data.With(j, false)
	if newLoginSecrets(a.data, p) != nil {
		t.Fatal("temporary route eligible")
	}
	a.data = a.data.With(p, false)
	login := newLoginSecrets(a.data, p)
	prompts := authFlow{a: a, login: login}.prompts(a.data, p, "")
	jumpSecret := rand.Text()
	for _, tc := range []struct {
		jump, offer, choose, challenge bool
		prompts                        remote.Prompts
	}{
		{true, true, true, false, prompts},
		{false, true, false, false, prompts},
		{false, false, false, true, prompts},
		{false, false, false, false, a.prompts(a.data, p, "")},
	} {
		e := effective(p, a.data.Settings)
		value := rand.Text()
		if tc.jump {
			value = jumpSecret
			e = effective(j, a.data.Settings)
		}
		done := make(chan error, 1)
		go func() {
			if tc.challenge {
				_, err := tc.prompts.Challenge(t.Context(), e, false, "", "", []string{"One time code"}, []bool{false})
				done <- err
				return
			}
			_, err := tc.prompts.Secret(t.Context(), e, tc.jump)
			done <- err
		}()
		mappingWait(t, w, func() bool { return w.HasText("Continue") })
		if w.HasExactText("Remember") != tc.offer || tc.jump != w.HasText("Key passphrase") {
			t.Fatal("incorrect remember scope")
		}
		w.Type(value)
		if tc.choose {
			jumpClick(t, w, "Remember")
		}
		jumpClick(t, w, "Continue")
		mappingWait(t, w, func() bool { return len(done) != 0 })
		if <-done != nil {
			t.Fatal("manual prompt failed")
		}
	}
	if len(login.values) != 1 || login.values[j.ID] != jumpSecret || len(a.saves) != 0 {
		t.Fatal("unchecked, challenged or background input was retained")
	}
}

func TestRememberStaleCredentialRetry(t *testing.T) {
	a, w := jumpEditor(t)
	p := profile.Profile{ID: "one", Name: "Saved", Port: 22, Host: "127.0.0.1", User: "fixture", CredentialRef: rand.Text()}
	p.Binding = a.data.Binding(p)
	a.data = a.data.With(p, false)
	e := effective(p, a.data.Settings)
	old, fresh := rand.Text(), rand.Text()
	login := newLoginSecrets(a.data, p)
	f := authFlow{a: a, login: login, get: func(context.Context, string, string, string) (string, error) { return old, nil }}
	prompts := f.prompts(a.data, p, "")
	if v, err := prompts.Secret(t.Context(), e, false); err != nil || v != old || !prompts.RetrySecret(e, false) || prompts.RetrySecret(e, false) {
		t.Fatal("retry was not limited to the rejected vault input")
	}
	done := make(chan bool, 1)
	go func() {
		v, err := prompts.Secret(t.Context(), e, false)
		done <- err == nil && v == fresh
	}()
	mappingWait(t, w, func() bool { return w.HasText("Saved credential unavailable") })
	w.Type(fresh)
	jumpClick(t, w, "Remember")
	jumpClick(t, w, "Continue")
	mappingWait(t, w, func() bool { return len(done) != 0 })
	if !<-done || login.values[p.ID] != fresh {
		t.Fatal("wrong replacement input")
	}
	// A second successful opener has the same original binding.
	other := newLoginSecrets(a.data, p)
	other.values[p.ID] = rand.Text()
	a.rememberLogin(t.Context(), login)
	a.rememberLogin(t.Context(), other)
	w.Frame()
	if len(a.saves) != 1 {
		t.Fatal("concurrent saves not serialized")
	}
	req := <-a.saves
	v := &testVault{}
	saved, err := a.restore.commit(req, a.dir, a.dir, v)
	req.complete(saved, err)
	for range 4 {
		w.Frame()
	}
	current, _ := a.data.Find(p.ID)
	if err != nil || current.CredentialRef != v.ref || current.CredentialRef == p.CredentialRef || a.writing || a.modal.Peek() {
		t.Fatal("stale opener overwrote replacement")
	}
	if len(a.saves) > 0 && len((<-a.saves).secrets) > 0 {
		t.Fatal("duplicate credential transaction")
	}
}

func TestRememberRejectsChangesAndFailure(t *testing.T) {
	a, w := jumpEditor(t)
	j := profile.Profile{ID: "j", User: "fixture", Host: "127.0.0.1", Port: 22}
	p := profile.Profile{ID: "p", User: "fixture", Host: "127.0.0.1", Port: 23, JumpID: j.ID, CredentialRef: rand.Text()}
	a.data = a.data.With(j, false)
	p.Binding = a.data.Binding(p)
	a.data = a.data.With(p, false)
	login := newLoginSecrets(a.data, p)
	login.values[p.ID] = rand.Text()
	base := a.data
	changed := j
	changed.User = "other"
	latest := p
	latest.CredentialRef = rand.Text()
	for _, d := range []profile.Data{base.With(changed, false), base.With(latest, false), base.With(p, true)} {
		a.data = d
		a.rememberLogin(t.Context(), login)
	}
	a.data = base
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a.rememberLogin(ctx, login)
	if len(a.dialogs) != 0 || len(a.saves) != 0 {
		t.Fatal("stale or cancelled login reached writer")
	}
	a.rememberLogin(t.Context(), login)
	w.Frame()
	if len(a.saves) == 0 {
		t.Fatal("valid login not staged")
	}
	req := <-a.saves
	v := &testVault{fail: true}
	saved, err := a.restore.commit(req, a.dir, a.dir, v)
	req.complete(saved, err)
	w.Frame()
	current, _ := a.data.Find(p.ID)
	if err == nil || current != p || a.notice.Peek().kind != failed || a.writing {
		t.Fatal("vault failure lost prior credential or missing warning")
	}
}
