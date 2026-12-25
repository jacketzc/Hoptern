package main

import (
	"context"
	"strings"
	"time"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

func effective(p profile.Profile, s profile.Settings) remote.Endpoint {
	e := remote.Endpoint{ID: p.ID, Host: p.Host, Port: p.Port, User: p.User, KeyPath: p.KeyPath, Auth: p.Method(), AgentFingerprint: p.AgentFingerprint, CredentialRef: p.CredentialRef, Timeout: p.Timeout, Keepalive: p.Keepalive, Algorithms: p.Algorithms, Legacy: p.Legacy}
	if e.Timeout == 0 {
		e.Timeout = s.Timeout
	}
	if e.Keepalive == 0 {
		e.Keepalive = s.Keepalive
	}
	for i, group := range e.Algorithms {
		if group == "" {
			e.Algorithms[i] = s.Algorithms[i]
		}
	}
	return e
}

func destination(d profile.Data, p profile.Profile) remote.Target {
	e := effective(p, d.Settings)
	t := remote.Target{ID: e.ID, Host: e.Host, Port: e.Port, User: e.User, KeyPath: e.KeyPath, Auth: e.Auth, AgentFingerprint: e.AgentFingerprint, CredentialRef: e.CredentialRef, Timeout: e.Timeout, Keepalive: e.Keepalive, Algorithms: e.Algorithms, Legacy: e.Legacy}
	if p.JumpID != "" {
		j, ok := d.Find(p.JumpID)
		if !ok || !d.ValidJump(p) {
			t.Jump.ID = p.JumpID
		} else {
			t.Jump = effective(j, d.Settings)
		}
	}
	return t
}

func (a *app) watchDialog(ctx context.Context, d *dialog) {
	d.ctx = ctx
	context.AfterFunc(ctx, func() {
		a.post(func() {
			if len(a.dialogs) > 0 && a.dialogs[0] == d {
				a.modal.Set(false)
			}
		})
	})
}

func (a *app) prompts(d profile.Data, p profile.Profile, input string) remote.Prompts {
	return authFlow{a: a}.prompts(d, p, input)
}

type vault interface {
	Put(context.Context, string, string, string) (string, error)
	Delete(context.Context, string, string, string) error
}

func retire(d profile.Data, p profile.Profile) profile.Data {
	if p.CredentialRef != "" {
		d.Retired = append(d.Retired[:len(d.Retired):len(d.Retired)], profile.Retired{ID: p.ID, Binding: p.Binding, Ref: p.CredentialRef})
	}
	return d
}

// Serialized by the configuration writer. Publish a new reference only after
// its keyring item exists. Delete superseded items only after atomic rename.
func persist(previous, d profile.Data, dir, id, input string, store vault) (profile.Data, error) {
	var j restoreJournal
	if err := j.resume(dir, &previous); err != nil {
		return previous, err
	}
	return j.commit(writeRequest{previous: previous, data: d, id: id, input: input}, dir, dir, store)
}

func cleanup(d profile.Data, store vault) []profile.Retired {
	if len(d.Retired) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var pending []profile.Retired
	for _, v := range d.Retired {
		if p, ok := d.Find(v.ID); ok && sameCredential(p.CredentialRef, v.Ref) {
			continue
		}
		if ctx.Err() != nil || store.Delete(ctx, v.ID, v.Binding, v.Ref) != nil {
			pending = append(pending, v)
		}
	}
	return pending
}

func preferenceText(t remote.Target) string {
	var out []string
	for i, name := range algorithmNames {
		group := t.Algorithms[i]
		if group == "" {
			group = strings.Join(remote.Options(false)[i], ", ")
		}
		out = append(out, name+" · "+group)
	}
	return strings.Join(out, "\n")
}
