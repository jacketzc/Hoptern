package main

import (
	"context"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/localpty"
)

var gitBashCommands = []command{{"gitBash", "Git Bash", "Git Bash", ""}}

func (a *app) gitBashMenu(m *ui.Menu) {
	label := "Git Bash"
	if key := a.keyText("gitBash"); key != "" {
		label += "    " + key
	}
	m.Item(label).Icon(menuIcon("terminal")).OnClick(a.gitBashTerminal)
}

func (a *app) gitBashSettings(path *ui.Signal[string]) {
	picker := ui.NewSignal(message{})
	formField("Git Bash", path, func() {
		formButton(a.tr("浏览…", "Browse…"), func() { a.pickLocalPath(false, path, picker) })
	}).Placeholder(a.tr("自动检测，或选择 Git 的 bin\\bash.exe", "Auto-detect or choose Git’s bin\\bash.exe")).OnChange(func() { picker.Set(message{}) })

	// Avoid blocking the UI on a disconnected drive. NewAsync discards
	// stale results when the input changes or the page closes.
	result := ui.NewAsync(path.Get, func(ctx context.Context, value string) (string, error) {
		select {
		case <-ctx.Done():
			return "", nil
		case <-time.After(150 * time.Millisecond):
			return localpty.GitBashPath(value), nil
		}
	})
	status := func() string {
		if problem := picker.Get().text; problem != "" {
			return problem
		}
		var found string
		if ui.IsPending(func() { found = result.Get() }) {
			return a.tr("正在检测 Git Bash…", "Checking for Git Bash…")
		}
		if found == "" {
			return a.gitBashError(path.Get(), errGitBashPath)
		}
		return a.tr("已检测到 · ", "Detected · ") + found
	}
	formRow("", func() {
		ui.Text(status).Tooltip(status).Style(s.TextColor(formHint), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
	})
}

func (cfg localConfig) launchGitBash(ctx context.Context) (*localpty.Shell, localConfig, string, error) {
	path := localpty.GitBashPath(cfg.path)
	if path == "" {
		return nil, cfg, "", errGitBashPath
	}
	path, dir, _, err := localpty.Resolve(path, cfg.dir)
	if err != nil || ctx.Err() != nil {
		return nil, cfg, "", err
	}
	cfg.path, cfg.dir = path, dir
	sh, err := localpty.StartGitBash(path, dir, 80, 24)
	return sh, cfg, "", err
}
