package main

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/credential"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

// Only interactive logins of saved profiles receive a login object. Tests
// instead have a request that owns the editor's nested dialog.
type authFlow struct {
	a     *app
	probe *probeRequest
	login *loginSecrets
	get   func(context.Context, string, string, string) (string, error)
}

type authQuestion struct {
	host                    string
	jump                    bool
	name, instruction       string
	questions               []string
	echo                    []bool
	fingerprint, secretKind string
	unavailable, remember   bool
}

type authAnswer struct {
	values   []string
	remember bool
}

func (f authFlow) prompts(d profile.Data, p profile.Profile, input string) remote.Prompts {
	out := remote.Prompts{Trust: f.a.trust}
	if r := f.probe; r != nil {
		out.Trust = func(ctx context.Context, addr, fp string) bool {
			host, jump := strings.CutPrefix(addr, "Jump: ")
			_, err := f.ask(ctx, authQuestion{host: host, jump: jump, fingerprint: fp})
			return err == nil
		}
	}
	if f.login != nil {
		out.RetrySecret = f.login.retry
	}
	host := func(e remote.Endpoint) string {
		return e.User + "@" + net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
	}
	out.Challenge = func(ctx context.Context, e remote.Endpoint, jump bool, name, instruction string, questions []string, echo []bool) ([]string, error) {
		if len(echo) != len(questions) {
			return nil, errors.New("invalid authentication challenge")
		}
		answer, err := f.ask(ctx, authQuestion{host: host(e), jump: jump, name: name, instruction: instruction, questions: questions, echo: echo})
		return answer.values, err
	}
	out.Secret = func(ctx context.Context, e remote.Endpoint, jump bool) (string, error) {
		source := p
		if jump {
			source, _ = d.Find(e.ID)
		} else if input != "" {
			return input, nil
		}
		q := authQuestion{host: host(e), jump: jump, secretKind: "password"}
		if e.Auth == "key" {
			q.secretKind = "key"
		}
		q.remember = f.login != nil && f.login.eligible(e, jump)
		if source.CredentialRef != "" && e.CredentialRef == source.CredentialRef && source.Binding == d.Binding(source) {
			if !q.remember || !f.login.rejected[e.ID] {
				get := f.get
				if get == nil {
					get = credential.New().Get
				}
				if v, err := get(ctx, e.ID, source.Binding, e.CredentialRef); err == nil {
					if q.remember {
						f.login.loaded[e.ID] = true
					}
					return v, nil
				}
			}
			q.unavailable = true
		}
		answer, err := f.ask(ctx, q)
		if err != nil {
			return "", err
		}
		value := answer.values[0]
		if q.remember && answer.remember && value != "" {
			f.login.values[e.ID] = value
		}
		return value, nil
	}
	return out
}

// Wait only on the handshake goroutine. Every round owns a fresh answer
// channel, including informational challenges with no input fields.
func (f authFlow) ask(ctx context.Context, q authQuestion) (authAnswer, error) {
	a, r := f.a, f.probe
	answer := make(chan authAnswer, 1)
	a.post(func() {
		if ctx.Err() != nil || r != nil && !r.active() {
			answer <- authAnswer{}
			return
		}
		d := &dialog{ctx: ctx}
		d.cancel = func() {
			d.cancel = nil
			if r != nil && r.active() && r.child.Peek() == nil {
				r.stop()
			}
			answer <- authAnswer{}
		}
		d.build = func() {
			submit := func(v authAnswer) {
				if ctx.Err() != nil || d.cancel == nil {
					return
				}
				if r == nil {
					if !a.modal.Peek() || len(a.dialogs) == 0 || a.dialogs[0] != d {
						return
					}
					a.finish()
				} else {
					if !r.active() || r.child.Peek() != d {
						return
					}
					d.cancel = nil
					r.child.Set(nil)
				}
				answer <- v
			}
			var dismiss func()
			if r != nil {
				dismiss = func() {
					if r.active() && r.child.Peek() == d {
						r.child.Set(nil)
					}
				}
			}
			q.render(a, dismiss, submit)
		}
		if r != nil {
			r.child.Set(d)
		} else {
			a.watchDialog(ctx, d)
			a.show(d)
		}
	})
	select {
	case v := <-answer:
		if v.values == nil {
			return authAnswer{}, context.Canceled
		}
		return v, nil
	case <-ctx.Done():
		return authAnswer{}, ctx.Err()
	}
}

func (q authQuestion) render(a *app, dismiss func(), send func(authAnswer)) {
	role := a.tr("目标", "Target")
	if q.jump {
		role = a.tr("跳板", "Jump")
	}
	ui.Text(role+" · "+q.host).Style(s.FontWeight(s.Bold), s.Width(s.Fill))
	verb := a.tr("继续", "Continue")
	if q.fingerprint != "" {
		verb = a.tr("信任并连接", "Trust and connect")
		q.instruction = a.tr("首次连接，核对主机指纹", "First connection · verify host key") + "\n" + q.fingerprint
	}
	if q.unavailable {
		q.instruction = a.tr("已存凭据不可用，请重新输入。", "Saved credential unavailable. Enter it again.")
	}
	if q.secretKind != "" {
		label := a.tr("密码", "Password")
		if q.secretKind == "key" {
			label = a.tr("私钥口令", "Key passphrase")
		}
		q.questions, q.echo = []string{label}, []bool{false}
	}
	remember := ui.NewSignal(false)
	values := make([]*ui.Signal[string], len(q.questions))
	submit := func() {
		v := authAnswer{values: make([]string, len(values)), remember: remember.Peek()}
		for i, value := range values {
			v.values[i] = value.Peek()
			value.Set("")
		}
		send(v)
	}
	ui.Column().Style(s.Overflow(s.Scroll), s.Shrink(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
		if q.name != "" || q.instruction != "" {
			ui.Text(strings.TrimSpace(q.name+"\n"+q.instruction)).Style(s.Width(s.Fill), s.NoShrink(true))
		}
		for i, label := range q.questions {
			values[i] = ui.NewSignal("")
			ui.Text(label)
			input := ui.TextInput(values[i]).Password(!q.echo[i])
			input.Label(label).Style(s.Width(s.Fill), s.NoShrink(true))
			if i == 0 {
				input.Focus()
			}
			if i == len(values)-1 {
				input.OnSubmit(submit)
			}
		}
		if q.remember {
			ui.Checkbox(remember, a.tr("记住", "Remember"))
		}
	})
	confirm := func() { ui.PrimaryButton(verb).OnClick(submit) }
	if dismiss == nil {
		cancel := a.actions(confirm)
		if len(values) == 0 {
			cancel.Focus()
		}
		return
	}
	dialogButtons(ui.Row()).Style(s.Gap(6), s.Align(s.Center), s.Justify(s.End), s.NoShrink(true)).Children(func() {
		cancel := ui.Button(a.tr("取消", "Cancel")).OnClick(dismiss)
		if len(values) == 0 {
			cancel.Focus()
		}
		confirm()
	})
}
