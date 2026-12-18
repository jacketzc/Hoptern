package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/localpty"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

type terminalStream interface {
	io.ReadWriteCloser
	Resize(int, int) error
}
type localConfig struct{ path, dir string }
type tab struct {
	view       ui.Element
	local      *localConfig
	label      string
	generation remote.Generation
	actual     remote.Target

	p               profile.Profile
	term            *terminal.Terminal
	cancel          context.CancelFunc
	points, ordinal int
	state, size     *ui.Signal[string]
	failed          *ui.Signal[bool]
}

// Only open tabs reserve numbers. Reconnect inherits the original number.
func nextOrdinal(tabs []*tab, id string) int {
	n := 1
	for _, t := range tabs {
		if t.p.ID == id {
			n = max(n, t.ordinal+1)
		}
	}
	return n
}

func (t *tab) name() string {
	if t.label != "" {
		return t.label
	}
	return t.p.Name
}
func (t *tab) title() string {
	if t.ordinal > 1 {
		return fmt.Sprintf("%s · %d", t.name(), t.ordinal)
	}
	return t.name()
}

func target(p profile.Profile) remote.Target {
	return remote.Target{ID: p.ID, Host: p.Host, User: p.User, Port: p.Port, KeyPath: p.KeyPath}
}

func (a *app) open(p profile.Profile, old *tab) {
	if a.ssh.Connected(target(p)) {
		a.connect(p, "", old)
		return
	}
	a.authenticate(p, old)
}

func (a *app) saved(id string) (profile.Profile, bool) {
	for _, p := range a.data.Profiles {
		if p.ID == id {
			return p, true
		}
	}
	return profile.Profile{}, false
}
func endpoint(p profile.Profile) string {
	return p.User + "@" + net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
}
func identity(p profile.Profile) string {
	kind := "password"
	if p.KeyPath != "" {
		kind = "key · " + p.KeyPath
	}
	return endpoint(p) + " · " + kind
}
func (t *tab) description() string {
	if t.local != nil {
		return t.title() + " · " + t.local.path
	}
	return t.title() + " · SSH " + endpoint(t.p)
}

func (a *app) reopen(t *tab, replace bool) {
	var old *tab
	if replace {
		old = t
	}
	if t.local != nil {
		a.startLocal(*t.local, old)
		return
	}
	if p, ok := a.saved(t.p.ID); ok {
		if target(p) != t.actual {
			a.ask(a.tr("连接配置已更改，使用新配置？", "Settings changed. Use the new configuration?")+"\n"+identity(t.p)+" → "+identity(p), a.tr("使用新配置", "Use new settings"), func() { a.open(p, old) }, nil)
			return
		}
		a.open(p, old)
		return
	}
	a.open(t.p, old)
}
func (a *app) newTab(p profile.Profile, old *tab) (*tab, context.Context) {
	if a.closing {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &tab{p: p, cancel: cancel, points: a.data.Settings.Points, state: ui.NewSignal(a.tr("正在连接…", "Connecting…")), size: ui.NewSignal(""), failed: ui.NewSignal(false)}
	if old == nil {
		t.ordinal = nextOrdinal(a.tabs, p.ID)
		a.tabs = append(a.tabs, t)
	} else {
		i := slices.Index(a.tabs, old)
		if i < 0 {
			cancel()
			return nil, nil
		}
		a.tabs[i] = t
		t.points, t.ordinal = old.points, old.ordinal
		t.label = old.label
		a.dispose(old)
	}
	a.current.Set(t)
	bump(a.revision)
	if a.c.Size().Peek().Width < 700 {
		a.sidebar.Set(false)
	}

	return t, ctx
}
func (a *app) localTerminal() {
	a.startLocal(localConfig{a.data.Settings.LocalShell, a.data.Settings.LocalDir}, nil)
}
func (a *app) startLocal(cfg localConfig, old *tab) {
	t, ctx := a.newTab(profile.Profile{}, old)
	if t == nil {
		return
	}
	t.local = &cfg
	t.label = a.tr("本地", "Local")
	a.jobs.Go(func() {
		path, dir, warn, err := localpty.Resolve(cfg.path, cfg.dir)
		var sh *localpty.Shell
		if err == nil && ctx.Err() == nil {
			sh, err = localpty.Start(path, dir, 80, 24)
		}
		if sh != nil {
			a.jobs.Go(func() { <-ctx.Done(); sh.Close() })
		}
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				t.failed.Set(true)
				t.state.Set(err.Error())
				return
			}
			t.local = &localConfig{path, dir}
			t.label = a.tr("本地 · ", "Local · ") + filepath.Base(path)
			if warn != "" {
				a.notice.Set(warn)
			}
			a.attach(ctx, t, sh)
		})
	})
}
func (a *app) connect(p profile.Profile, secret string, old *tab) {
	t, ctx := a.newTab(p, old)
	if t == nil {
		return
	}
	t.actual = target(p)
	r, err := a.ssh.Reserve(ctx, t.actual, 80, 24)
	if err != nil {
		t.failed.Set(true)
		t.state.Set(err.Error())
		return
	}
	t.generation = r.Generation
	a.jobs.Go(func() {
		shell, err := r.Open(secret, a.trust)
		secret = ""
		if ctx.Err() != nil {
			if shell != nil {
				shell.Close()
			}
			return
		}
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				t.failed.Set(true)
				t.state.Set(a.tr("连接失败", "Connection failed") + " · " + err.Error())
				return
			}
			a.attach(ctx, t, shell)
		})
	})
}

func (a *app) trust(ctx context.Context, addr, fp string) bool {
	answer := make(chan bool, 1)
	a.post(func() {
		if ctx.Err() != nil {
			return
		}
		d := a.ask(a.tr("首次连接，核对主机指纹", "First connection · verify host key")+"\n"+addr+"\n"+fp, a.tr("信任并连接", "Trust and connect"), func() { answer <- true }, func() { answer <- false })
		d.ctx = ctx
		context.AfterFunc(ctx, func() {
			a.post(func() {
				if len(a.dialogs) > 0 && a.dialogs[0] == d {
					a.modal.Set(false)
				}
			})
		})
	})
	select {
	case b := <-answer:
		return b
	case <-ctx.Done():
		return false
	}
}

func (a *app) attach(ctx context.Context, t *tab, shell terminalStream) {
	live := func() bool { return ctx.Err() == nil && !t.failed.Peek() }
	term, err := terminal.New(terminal.Options{
		Conn: shell, NoExitMessage: true, Font: a.font(t.points), Scrollback: 10 << 20,
		NoClipboardWrite: true, ClipboardRead: terminal.ClipboardDeny,
		OnDrop: func([]string) bool { return true },
		OnPaste: func(d transfer.Data) bool {
			b, e := d.Read(transfer.Text)
			if e != nil || !live() {
				return true
			}
			text := string(b)
			paste := func() {
				if live() && a.current.Peek() == t {
					t.term.Paste(text)
				}
			}
			if strings.ContainsAny(text, "\r\n\x1b") {
				a.ask(a.tr("粘贴可能执行命令的多行或控制文本？", "Paste multiple lines or controls that may execute commands?"), a.tr("粘贴", "Paste"), paste, nil)
			} else {
				paste()
			}
			return true
		},
		OnZoom: func(z terminal.Zoom) bool {
			n := t.points + z.Steps
			if z.Reset {
				n = a.data.Settings.Points
			}
			t.points = max(8, min(32, n))
			t.term.SetFont(a.font(t.points))
			bump(a.treeRev)
			return true
		},
		OnResize: func(x, y int) {
			a.post(func() {
				if ctx.Err() == nil {
					t.size.Set(fmt.Sprintf("%d × %d", x, y))
				}
			})
		},
		OnExit: func(int) {
			status := ""
			if local, ok := shell.(*localpty.Shell); ok {
				status = fmt.Sprint(local.Wait())
			}
			a.post(func() {
				if ctx.Err() == nil {
					t.failed.Set(true)
					if status != "" {
						t.state.Set(t.name() + a.tr(" · 退出 ", " · exit ") + status)
					} else {
						t.state.Set(a.tr("连接已断开", "Disconnected"))
					}
					t.cancel()
					bump(a.treeRev)
				}
			})
		},
	})
	if err != nil {
		t.cancel()
		t.failed.Set(true)
		t.state.Set(a.tr("终端初始化失败", "Terminal unavailable"))
		return
	}
	t.term = term
	if t.local != nil {
		t.state.Set(t.name())
	} else {
		t.state.Set("SSH")
	}
	bump(a.revision)
}

func (a *app) font(pt int) terminal.Font {
	return terminal.Font{Size: float32(pt) * 96 / 72 / a.c.Zoom()}
}

func (a *app) dispose(t *tab) {
	t.cancel()
	if term := t.term; term != nil {
		a.jobs.Go(func() { term.Close() })
	}
}

func (a *app) closeTab(t *tab) {
	i := slices.Index(a.tabs, t)
	if i < 0 {
		return
	}
	a.tabs = slices.Delete(a.tabs, i, i+1)
	a.dispose(t)
	if a.current.Peek() == t {
		var next *tab
		if len(a.tabs) > 0 {
			next = a.tabs[min(i, len(a.tabs)-1)]
		}
		a.current.Set(next)
	}
	bump(a.revision)
}

func (a *app) affected(id string, source *tab) []*tab {
	var out []*tab
	for _, t := range a.tabs {
		if t.local == nil && t.p.ID == id && !t.failed.Peek() && (source == nil || source.generation == t.generation) {
			out = append(out, t)
		}
	}
	if source != nil && !slices.Contains(out, source) {
		return nil
	}
	return out
}
func (a *app) sessionCount(id string) int          { return len(a.affected(id, nil)) }
func (a *app) requestDisconnect(p profile.Profile) { a.confirmDisconnect(p.ID, nil) }
func (a *app) confirmDisconnect(id string, source *tab) {
	set := a.affected(id, source)
	if len(set) == 0 {
		return
	}
	counts := map[remote.Generation]int{}
	for _, t := range set {
		counts[t.generation]++
	}
	msg := a.tr("断开以下会话？", "Disconnect these sessions?")
	for _, t := range set {
		if n := counts[t.generation]; n > 0 {
			msg += fmt.Sprintf("\n%s × %d", endpoint(t.p), n)
			delete(counts, t.generation)
		}
	}
	a.ask(msg, a.tr("断开", "Disconnect"), func() {
		if !slices.Equal(set, a.affected(id, source)) {
			a.confirmDisconnect(id, source)
			return
		}
		for _, t := range set {
			t.cancel()
			t.failed.Set(true)
			t.state.Set(a.tr("已断开", "Disconnected"))
			a.jobs.Go(a.ssh.Retire(t.actual, t.generation))
		}
		bump(a.treeRev)
	}, nil)
}
