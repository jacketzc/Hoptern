package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strconv"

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
type localConfig struct {
	path, dir string
	args      []string
	gitBash   bool
}
type tab struct {
	group         *paneGroup
	output        *loggedStream
	recording     *ui.Signal[bool]
	mappingFilter *ui.Signal[string]
	mappingMarks  map[string]*ui.Signal[bool]
	files         *filePage
	queueView     *queueView
	exactFind     bool
	findState     *paneFind
	find          *ui.Signal[bool]
	matches       *ui.Signal[string]
	custom        string
	view          ui.Element
	local         *localConfig
	label         string
	generation    remote.Generation
	actual        remote.Target
	details       string
	temporary     bool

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
		if t.mappingFilter == nil && t.queueView == nil && t.p.ID == id {
			n = max(n, t.ordinal+1)
		}
	}
	return n
}

func (t *tab) name() string {
	if t.custom != "" {
		return t.custom
	}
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

func (a *app) open(p profile.Profile, old *tab) {
	a.connect(p, "", old, true)
}

// Resolve an incomplete jump before opening its dependent. Never create a
// terminal or SFTP tab for a draft, even if the editor is cancelled.
func (a *app) needsSetup(p profile.Profile) bool {
	if p.JumpID != "" {
		if jump, ok := a.saved(p.JumpID); ok && jump.Method() == "pending" {
			a.editor(jump)
			return true
		}
	}
	if p.Method() == "pending" {
		a.editor(p)
		return true
	}
	return false
}

func (a *app) saved(id string) (profile.Profile, bool) {
	if p, ok := a.data.Find(id); ok {
		return p, true
	}
	return a.configProfile(id)
}

func endpoint(p profile.Profile) string {
	return p.User + "@" + net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
}

func route(t remote.Target) string {
	label := t.User + "@" + net.JoinHostPort(t.Host, strconv.Itoa(t.Port)) + " · " + t.Auth
	if t.KeyPath != "" {
		label += " · " + t.KeyPath
	}
	if t.AgentFingerprint != "" {
		label += " · " + t.AgentFingerprint
	}
	if t.Jump.ID != "" {
		label = t.Jump.User + "@" + net.JoinHostPort(t.Jump.Host, strconv.Itoa(t.Jump.Port)) + " · " + t.Jump.Auth + " → " + label
	}
	return label
}

func (t *tab) description() string {
	if t.mappingFilter != nil || t.globalQueue() {
		return t.title()
	}
	if t.files != nil {
		return t.title() + " · " + endpoint(t.p)
	}
	if t.local != nil {
		return t.title() + " · " + t.local.path
	}
	return t.title() + " · SSH " + endpoint(t.p)
}

func (a *app) reopen(t *tab, replace bool) {
	a.reopenAt(t, replace, noEdge)
}

func (a *app) reopenAt(t *tab, replace bool, edge paneEdge) {
	if !a.liveTab(t) {
		return
	}
	if t.mappingFilter != nil || t.queueView != nil {
		if replace && t.files != nil {
			a.reconnectFiles(t)
		}
		return
	}
	var old *tab
	if replace {
		old = t
	}
	launch := func(p profile.Profile) {
		if !a.liveTab(t) {
			return
		}
		// Recheck after any confirmation and before allocating a shell.
		if edge != noEdge && a.splitCandidate(t, nil, edge) == nil {
			a.splitTooSmall()
			return
		}
		var next *tab
		if t.local != nil {
			if old == nil {
				next = a.duplicateLocal(t)
			} else {
				cfg := *t.local
				if cfg.gitBash && t.term == nil {
					cfg = a.gitBashConfig()
				}
				next = a.startLocal(cfg, old)
			}
		} else {
			next = a.connect(p, "", old, false)
		}
		if edge != noEdge && next != nil {
			a.joinPane(t, next, edge)
		}
	}
	if t.local != nil {
		launch(t.p)
		return
	}
	p, ok := a.saved(t.p.ID)
	if !ok {
		p = t.p
		p.CredentialRef, p.Binding = "", ""
	}
	next := a.destination(p)
	if next != a.liveRoute(t.actual) {
		a.ask(a.tr("连接配置已更改，使用新配置？", "Settings changed. Use the new configuration?")+"\n"+route(t.actual)+"\n→ "+route(next), a.tr("使用新配置", "Use new settings"), func() { launch(p) }, nil)
		return
	}
	launch(p)
}

func (a *app) newTab(p profile.Profile, old *tab) (*tab, context.Context) {
	return a.newWorkspaceTab(p, old, nil)
}

func (a *app) newWorkspaceTab(p profile.Profile, old *tab, filter *ui.Signal[string]) (*tab, context.Context) {
	if a.closing {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &tab{p: p, cancel: cancel, points: a.data.Settings.Points, state: ui.NewSignal(a.tr("正在连接…", "Connecting…")), size: ui.NewSignal(""), failed: ui.NewSignal(false)}
	t.find = ui.NewSignal(false)
	t.matches = ui.NewSignal("")
	if p.Terminal.Points > 0 {
		t.points = p.Terminal.Points
	}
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
		a.replacePane(old, t)
		t.points, t.ordinal = old.points, old.ordinal
		if old.p.Terminal.Points != p.Terminal.Points {
			t.points = p.Terminal.Points
			if t.points == 0 {
				t.points = a.data.Settings.Points
			}
		}
		t.label = old.label
		t.custom = old.custom
		a.dispose(old)
	}
	if filter != nil {
		t.mappingFilter = filter
		t.label = a.mappingTitle()
		t.state.Set(t.label)
		t.ordinal = 1
	}
	a.selectTab(t)
	bump(a.revision)
	if a.c.Size().Peek().Width < 700 {
		a.sidebar.Set(false)
	}

	return t, ctx
}

func (a *app) localTerminal() {
	s := a.data.Settings
	a.startLocal(localConfig{path: s.LocalShell, dir: s.LocalDir, args: s.LocalArgs}, nil)
}

// duplicateLocal returns the new tab immediately so a split can place it
// while its independent PTY is still starting.
func (a *app) duplicateLocal(source *tab) *tab {
	if source == nil || source.local == nil || !slices.Contains(a.tabs, source) {
		return nil
	}
	return a.startLocal(*source.local, nil)
}

func (a *app) startLocal(cfg localConfig, old *tab) *tab {
	t, ctx := a.newTab(profile.Profile{}, old)
	if t == nil {
		return nil
	}
	if old == nil {
		t.ordinal = 1
		for _, other := range a.tabs {
			if other.local != nil && other.local.gitBash == cfg.gitBash {
				t.ordinal = max(t.ordinal, other.ordinal+1)
			}
		}
	}
	t.local = &cfg
	t.label = a.tr("本地", "Local")
	if cfg.gitBash {
		t.label = "Git Bash"
	}
	a.jobs.Go(func() {
		sh, resolved, warn, err := cfg.launch(ctx)
		if sh != nil {
			a.jobs.Go(func() {
				<-ctx.Done()
				if err := sh.Close(); err != nil {
					a.post(func() {
						a.notice.Set(failure(a.tr("无法确认本地作业已退出", "Could not confirm local job cleanup")))
					})
				}
			})
		}
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				t.failed.Set(true)
				if cfg.gitBash {
					t.state.Set(a.gitBashError(cfg.path, err))
				} else {
					t.state.Set(err.Error())
				}
				return
			}
			t.local = &resolved
			if !cfg.gitBash {
				t.label = a.tr("本地 · ", "Local · ") + filepath.Base(resolved.path)
			}
			if warn != "" {
				a.notice.Set(message{text: warn})
			}
			a.attach(ctx, t, sh)
		})
	})
	return t
}

func (cfg localConfig) launch(ctx context.Context) (*localpty.Shell, localConfig, string, error) {
	if cfg.gitBash {
		return cfg.launchGitBash(ctx)
	}
	path, dir, warn, err := localpty.Resolve(cfg.path, cfg.dir)
	var sh *localpty.Shell
	if err == nil && ctx.Err() == nil {
		sh, err = localpty.StartArgs(path, cfg.args, dir, 80, 24)
	}
	cfg.path, cfg.dir = path, dir
	return sh, cfg, warn, err
}

func (a *app) connect(p profile.Profile, secret string, old *tab, allowRemember bool) *tab {
	if a.closing || a.needsSetup(p) {
		return nil
	}
	t, ctx := a.newTab(p, old)
	if t == nil {
		return nil
	}
	_, saved := a.saved(p.ID)
	t.temporary = !saved
	t.actual = a.destination(p)
	flow := authFlow{a: a}
	if allowRemember {
		flow.login = newLoginSecrets(a.data, p)
	}
	prompts := flow.prompts(a.allData(), p, secret)
	r, err := a.ssh.Reserve(ctx, t.actual, 80, 24)
	if err != nil {
		t.failed.Set(true)
		t.state.Set(err.Error())
		return t
	}
	t.generation = r.Generation
	a.jobs.Go(func() {
		shell, err := r.OpenWith(prompts)
		prompts = remote.Prompts{}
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
			t.details = shell.Details()
			a.attach(ctx, t, shell)
			if t.term != nil {
				if _, ok := a.saved(t.p.ID); ok {
					if a.currentRoute(t.actual) {
						a.autoMappings(t.p.ID)
						if a.queue != nil {
							a.filePool.Allow(t.p.ID)
							a.reconnectTransfers(t.actual)
						}
					}
					a.data = a.data.RecentSuccess(t.p.ID)
					a.save()
					a.rememberLogin(ctx, flow.login)
				}
			}
		})
	})
	return t
}

func (a *app) trust(ctx context.Context, addr, fp string) bool {
	answer := make(chan bool, 1)
	a.post(func() {
		if ctx.Err() != nil {
			return
		}
		d := a.ask(a.tr("首次连接，核对主机指纹", "First connection · verify host key")+"\n"+addr+"\n"+fp, a.tr("信任并连接", "Trust and connect"), func() { answer <- true }, func() { answer <- false })
		a.watchDialog(ctx, d)
	})
	select {
	case b := <-answer:
		return b
	case <-ctx.Done():
		return false
	}
}

func (a *app) attach(ctx context.Context, t *tab, shell terminalStream) {
	t.output = &loggedStream{terminalStream: shell}
	t.recording = ui.NewSignal(false)
	var term *terminal.Terminal
	var err error
	term, err = terminal.New(terminal.Options{
		Conn: t.output, NoExitMessage: true, Font: a.fontFor(t), Scrollback: a.data.Settings.HistoryMiB << 20,
		NoClipboardWrite: true, ClipboardRead: terminal.ClipboardDeny,
		OnSearch: func(status terminal.SearchStatus) {
			if t.exactFind {
				return
			}
			t.matches.Set(fmt.Sprintf("%d / %d", status.Selected, status.Total))
		}, OnDrop: func(paths []string) bool { a.dropSSH(t, paths); return true },
		OnPaste: func(d transfer.Data) bool {
			a.terminalPaste(ctx, t, term, d)
			return true
		},
		OnZoom: func(z terminal.Zoom) bool {
			n := t.points + z.Steps
			if z.Reset {
				n = a.data.Settings.Points
				if t.p.Terminal.Points > 0 {
					n = t.p.Terminal.Points
				}
			}
			t.points = max(8, min(32, n))
			t.term.SetFont(a.fontFor(t))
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
					a.clearShellUpload(t)
					t.stopRecording()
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
	a.appearance(t)
	if t.local != nil {
		t.state.Set(t.name())
	} else {
		t.state.Set("SSH")
	}
	bump(a.revision)
}

func (a *app) dispose(t *tab) {
	a.clearShellUpload(t)
	t.stopRecording()
	if t.files != nil {
		a.stopBrowser(t)
	}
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
	next := detachPane(t)
	a.tabs = slices.Delete(a.tabs, i, i+1)
	a.dispose(t)
	if a.current.Peek() == t {
		if next == nil && len(a.tabs) > 0 {
			next = a.tabs[min(i, len(a.tabs)-1)]
			if next.group != nil {
				next = next.group.focus
			}
		}
		if next == nil {
			a.current.Set(nil)
		} else {
			a.selectTab(next)
		}
	}
	bump(a.revision)
}

func (a *app) affected(id string, source *tab) []*tab {
	var out []*tab
	for _, t := range a.tabs {
		if t.mappingFilter == nil && t.queueView == nil && t.local == nil && t.p.ID == id && !t.failed.Peek() && (source == nil || source.generation == t.generation) {
			out = append(out, t)
		}
	}
	if source != nil && !slices.Contains(out, source) {
		return nil
	}
	return out
}

func (a *app) sessionCount(id string) int { return len(a.affected(id, nil)) }

func (a *app) requestDisconnect(p profile.Profile) { a.confirmDisconnect(p.ID, nil) }

func (a *app) confirmDisconnect(id string, source *tab) {
	set := a.affected(id, source)
	n, pages := 0, 0
	if source == nil {
		n = a.pendingTasks(id)
		for _, t := range a.tabs {
			if t.files != nil && t.p.ID == id {
				pages++
			}
		}
	}
	maps := a.matchingMappings(id, source)
	// A terminal-scoped action expires with its source. A surviving
	// mapping alone cannot authorize retirement of unlisted siblings.
	if len(set) == 0 && (source != nil || len(maps)+n+pages == 0) {
		return
	}
	counts := map[remote.Generation]int{}
	for _, t := range set {
		counts[t.generation]++
	}
	msg := a.tr("断开以下会话？", "Disconnect these sessions?")
	for _, t := range set {
		if n := counts[t.generation]; n > 0 {
			msg += fmt.Sprintf("\n%s × %d", route(t.actual), n)
			delete(counts, t.generation)
		}
	}
	if len(maps) > 0 {
		msg += fmt.Sprintf(a.tr("\n将停止 %d 条端口映射。", "\n%d port mappings will stop."), len(maps))
	}
	if n+pages > 0 {
		msg += fmt.Sprintf(a.tr("\n文件页 %d · 未完成传输 %d（将暂停）", "\nFile tabs %d · unfinished transfers %d (will pause)"), pages, n)
	}
	a.ask(msg, a.tr("断开", "Disconnect"), func() {
		if len(maps) != len(a.matchingMappings(id, source)) || !slices.Equal(set, a.affected(id, source)) {
			a.confirmDisconnect(id, source)
			return
		}
		if source == nil {
			a.stopFiles(id)
			a.jobs.Go(a.ssh.RetireProfile(id))
		} else {
			a.jobs.Go(a.ssh.Retire(source.actual, source.generation))
		}
		for _, run := range a.matchingMappings(id, source) {
			a.stopMapping(run.rule.ID)
		}
		for _, t := range set {
			a.clearShellUpload(t)
			t.stopRecording()
			t.cancel()
			t.failed.Set(true)
			t.state.Set(a.tr("已断开", "Disconnected"))
		}
		bump(a.treeRev)
	}, nil)
}
