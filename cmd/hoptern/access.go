package main

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/credential"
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

func (a *app) questions(ctx context.Context, e remote.Endpoint, jump bool, name, instruction string, questions []string, echo []bool) ([]string, error) {
	if len(echo) != len(questions) {
		return nil, errors.New("invalid authentication challenge")
	}
	answer := make(chan []string, 1)
	a.post(func() {
		if ctx.Err() != nil {
			return
		}
		values := make([]*ui.Signal[string], len(questions))
		for i := range values {
			values[i] = ui.NewSignal("")
		}
		send := func(ok bool) {
			var result []string
			if ok {
				result = make([]string, len(values))
			}
			for i, value := range values {
				if ok {
					result[i] = value.Peek()
				}
				value.Set("")
			}
			answer <- result
		}
		d := &dialog{cancel: func() { send(false) }, build: func() {
			role := a.tr("目标", "Target")
			if jump {
				role = a.tr("跳板", "Jump")
			}
			ui.Text(role + " · " + e.User + "@" + net.JoinHostPort(e.Host, strconv.Itoa(e.Port))).Style(s.FontWeight(s.Bold))
			submit := func() { a.finish(); send(true) }
			ui.Column().Style(s.Overflow(s.Scroll), s.Shrink(1), s.Width(s.Fill), s.Gap(6)).Children(func() {
				if name != "" || instruction != "" {
					ui.Text(name + "\n" + instruction)
				}
				for i, q := range questions {
					ui.Text(q)
					input := ui.TextInput(values[i]).Password(!echo[i])
					input.Style(s.Width(s.Fill))
					if i == 0 {
						input.Focus()
					}
					if i == len(questions)-1 {
						input.OnSubmit(submit)
					}
				}
			})
			a.actions(func() { ui.PrimaryButton(a.tr("继续", "Continue")).OnClick(submit) })
		}}
		a.watchDialog(ctx, d)
		a.show(d)
	})
	select {
	case v := <-answer:
		if v != nil {
			return v, nil
		}
		return nil, context.Canceled
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *app) prompts(d profile.Data, p profile.Profile, input string) remote.Prompts {
	return remote.Prompts{Trust: a.trust, Challenge: a.questions, Secret: func(ctx context.Context, e remote.Endpoint, jump bool) (string, error) {
		source := p
		if jump {
			source, _ = d.Find(e.ID)
		} else if input != "" {
			return input, nil
		}
		warning := ""
		if source.CredentialRef != "" && e.CredentialRef == source.CredentialRef && source.Binding == d.Binding(source) {
			v, err := credential.New().Get(ctx, e.ID, source.Binding, e.CredentialRef)
			if err == nil {
				return v, nil
			}
			warning = "凭据不可用，请本次手动输入 / Credentials unavailable. Enter for this session"
		}
		label := "密码 / Password"
		if e.Auth == "key" {
			label = "私钥口令 / Key passphrase"
		}
		result, err := a.questions(ctx, e, jump, "", warning, []string{label}, []bool{false})
		if err != nil {
			return "", err
		}
		return result[0], nil
	}}
}

func (a *app) testProfile(p profile.Profile, input string, done func(message)) {
	if a.testing != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.testing = cancel
	a.probing.Set(true)
	t, prompts := destination(a.data, p), a.prompts(a.data, p, input)
	a.jobs.Go(func() {
		err := a.ssh.Test(ctx, t, prompts)
		cancel()
		a.post(func() {
			a.testing = nil
			a.probing.Set(false)
			msg := message{a.tr("测试成功", "Connection test succeeded"), passed}
			if errors.Is(err, context.Canceled) {
				msg = message{text: a.tr("测试已取消", "Test cancelled")}
			} else if err != nil {
				msg = failure(a.tr("测试失败", "Test failed") + " · " + err.Error())
			}
			done(msg)
		})
	})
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
	var added profile.Retired
	rollback := func(cause error) (profile.Data, error) {
		if added.Ref != "" && store.Delete(context.Background(), added.ID, added.Binding, added.Ref) != nil {
			previous.Retired = append(previous.Retired[:len(previous.Retired):len(previous.Retired)], added)
			if err := previous.Save(dir); err != nil {
				cause = errors.Join(cause, err)
			}
		}
		return previous, cause
	}
	if id != "" {
		p, ok := d.Find(id)
		if !ok {
			return d, profile.Invalid
		}
		binding := d.Binding(p)
		ref, err := store.Put(context.Background(), id, binding, input)
		added = profile.Retired{ID: id, Binding: binding, Ref: ref}
		if err != nil {
			return rollback(err)
		}
		d = retire(d, p)
		p.CredentialRef, p.Binding = ref, binding
		d = d.With(p, false)
	}
	if err := d.Save(dir); err != nil {
		return rollback(err)
	}
	return d, nil
}

func cleanup(d profile.Data, store vault) []profile.Retired {
	if len(d.Retired) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var pending []profile.Retired
	for _, v := range d.Retired {
		if p, ok := d.Find(v.ID); ok && p.CredentialRef == v.Ref {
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
