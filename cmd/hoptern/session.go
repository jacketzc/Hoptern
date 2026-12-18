package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

type tab struct {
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

func (t *tab) title() string {
	if t.ordinal > 1 {
		return fmt.Sprintf("%s · %d", t.p.Name, t.ordinal)
	}
	return t.p.Name
}

func target(p profile.Profile) remote.Target {
	return remote.Target{ID: p.ID, Host: p.Host, User: p.User, Port: p.Port, KeyPath: p.KeyPath}
}

func (a *app) open(p profile.Profile, old *tab) {
	if a.disconnecting[p.ID] == nil && a.ssh.Connected(target(p)) {
		a.connect(p, "", old)
		return
	}
	a.authenticate(p, old)
}

func (a *app) connect(p profile.Profile, secret string, old *tab) {
	if a.closing {
		return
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
			return
		}
		a.tabs[i] = t
		t.points, t.ordinal = old.points, old.ordinal
		a.dispose(old)
	}
	a.current.Set(t)
	bump(a.revision)
	if a.c.Size().Peek().Width < 700 {
		a.sidebar.Set(false)
	}
	// Only a previous disconnect for this profile can block a new open.
	pending := a.disconnecting[p.ID]
	a.jobs.Go(func() {
		if !waitDisconnect(ctx, pending) {
			return
		}
		shell, err := a.ssh.Open(ctx, target(p), secret, a.trust, 80, 24)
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

func (a *app) attach(ctx context.Context, t *tab, shell *remote.Shell) {
	live := func() bool { return ctx.Err() == nil && !t.failed.Peek() }
	term, err := terminal.New(terminal.Options{
		Conn: shell, Font: a.font(t.points), Scrollback: 10 << 20,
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
			a.post(func() {
				if ctx.Err() == nil {
					t.failed.Set(true)
					t.state.Set(a.tr("连接已断开", "Disconnected"))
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
	t.state.Set("SSH")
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

func (a *app) sessionCount(id string) int {
	count := 0
	for _, t := range a.tabs {
		// A pending connection has no terminal yet.
		if t.p.ID == id && !t.failed.Peek() {
			count++
		}
	}
	return count
}

func (a *app) requestDisconnect(p profile.Profile) {
	count := a.sessionCount(p.ID)
	if count < 2 {
		a.disconnect(p.ID)
		return
	}
	message := a.tr("断开「%s」的 %d 个会话？", "Disconnect all sessions for “%s” (%d)?")
	a.ask(fmt.Sprintf(message, p.Name, count), a.tr("断开主机", "Disconnect host"), func() {
		if a.sessionCount(p.ID) != count {
			a.requestDisconnect(p)
			return
		}
		a.disconnect(p.ID)
	}, nil)
}

func (a *app) disconnect(id string) {
	for _, t := range a.tabs {
		if t.p.ID == id && !t.failed.Peek() {
			t.cancel()
			t.failed.Set(true)
			t.state.Set(a.tr("已断开", "Disconnected"))
		}
	}
	if a.disconnecting[id] != nil {
		return
	}
	done := make(chan struct{})
	a.disconnecting[id] = done
	a.jobs.Go(func() {
		a.ssh.Disconnect(id)
		close(done)
		a.post(func() { delete(a.disconnecting, id) })
	})
}

func waitDisconnect(ctx context.Context, done <-chan struct{}) bool {
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return false
		}
	}
	return ctx.Err() == nil
}
