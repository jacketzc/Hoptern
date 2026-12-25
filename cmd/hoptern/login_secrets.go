package main

import (
	"context"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

// One reservation, never a tab or a shared transport. Only the opener
// which actually authenticated receives Secret callbacks. A successful
// OpenWith hands the answers to the UI thread.
type loginSecrets struct {
	target, jump     profile.Profile
	route            remote.Target
	loaded, rejected map[string]bool
	values           map[string]string
}

func newLoginSecrets(d profile.Data, p profile.Profile) *loginSecrets {
	saved, ok := d.Find(p.ID)
	if !ok || saved != p || p.ID == "" || !d.ValidJump(p) || p.Method() == "pending" {
		return nil
	}
	j, _ := d.Find(p.JumpID)
	for _, v := range []profile.Profile{p, j} {
		if v.CredentialRef != "" && v.Binding != d.Binding(v) {
			return nil
		}
	}
	return &loginSecrets{
		target: p, jump: j, route: destination(d, p),
		loaded: make(map[string]bool), rejected: make(map[string]bool), values: make(map[string]string),
	}
}

func (l *loginSecrets) eligible(e remote.Endpoint, jump bool) bool {
	p := l.target
	if jump {
		p = l.jump
	}
	return p.ID != "" && p.ID == e.ID && p.Method() == e.Auth &&
		p.Host == e.Host && p.Port == e.Port && p.User == e.User && p.KeyPath == e.KeyPath &&
		p.AgentFingerprint == e.AgentFingerprint && p.CredentialRef == e.CredentialRef &&
		(e.Auth == "key" || e.Auth == "password")
}

func (l *loginSecrets) retry(e remote.Endpoint, jump bool) bool {
	if !l.eligible(e, jump) || !l.loaded[e.ID] || l.rejected[e.ID] {
		return false
	}
	l.rejected[e.ID] = true
	return true
}

func (l *loginSecrets) current(d profile.Data) bool {
	p, ok := d.Find(l.target.ID)
	if !ok || p != l.target || !d.ValidJump(p) || destination(d, p) != l.route {
		return false
	}
	if p.JumpID != "" {
		if j, ok := d.Find(p.JumpID); !ok || j != l.jump {
			return false
		}
	}
	for id := range l.values {
		v, ok := d.Find(id)
		if !ok || (id != p.ID && id != p.JumpID) || (v.Binding != "" && v.Binding != d.Binding(v)) {
			return false
		}
	}
	return true
}

// Take the same modal writer slot as an editor save. A simultaneous login
// or edit can finish first, so compare both references again at the front
// of the queue before allowing the writer to create any vault items.
func (a *app) rememberLogin(ctx context.Context, l *loginSecrets) {
	if l == nil || len(l.values) == 0 || ctx.Err() != nil || a.closing || !l.current(a.data) {
		return
	}
	d := &dialog{ctx: ctx}
	d.build = func() {
		ui.Text(a.tr("正在将凭据存入系统密钥环…", "Saving credentials in the system keyring…"))
		if a.writing {
			return
		}
		if ctx.Err() != nil || !l.current(a.data) {
			a.post(func() {
				if len(a.dialogs) != 0 && a.dialogs[0] == d {
					a.finish()
				}
			})
			return
		}
		a.writing = true
		req := writeRequest{previous: a.data, data: a.data, secrets: l.values, ctx: ctx}
		l.values = nil
		select {
		case <-a.saves: // superseded plain snapshot, including recent logins
		default:
		}
		req.complete = func(saved profile.Data, err error) {
			a.writing = false
			if err == nil {
				saved.Recent, saved.Layout = a.data.Recent, a.data.Layout
				a.publishLogin(saved)
			} else {
				a.data.Retired = saved.Retired
				if ctx.Err() == nil {
					a.notice.Set(failure(a.tr("连接已建立，凭据保存失败。请检查系统密钥环和配置目录。", "Connected, but credentials were not saved. Check the system keyring and configuration directory.")))
				}
			}
			a.finish()
			a.save()
		}
		a.saves <- req
	}
	a.show(d)
}
