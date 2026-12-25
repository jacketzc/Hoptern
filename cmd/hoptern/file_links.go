package main

import (
	"path"
	"strings"
	"unicode/utf8"
)

// Sample OSC 7 only at the user's request. The terminal's report is a
// path hint on the already authenticated route, never a connection target.
func (a *app) filesFromTerminal(t *tab) {
	if !a.currentRoute(t.actual) {
		a.notice.Set(failure(a.tr("连接设置已变更，请从连接树打开", "Connection settings changed. Open from Connections.")))
		return
	}
	var dir string
	if t.term != nil && !t.failed.Peek() {
		dir = t.term.Dir()
	}
	if !path.IsAbs(dir) || !utf8.ValidString(dir) || strings.ContainsRune(dir, 0) || path.Clean(dir) != dir {
		dir = ""
		a.notice.Set(message{text: a.tr("终端未报告可用目录，使用上次位置或主目录", "No usable shell directory. Using the last folder or home.")})
	}
	p, _ := a.saved(t.actual.ID)
	a.openFilesAt(p, dir)
}

// SSH shell requests cannot set a working directory. Let the server start
// the user's login shell without sending shell text or assuming POSIX syntax.
func (a *app) fileTerminal(t *tab, dir string) {
	if !a.currentRoute(t.actual) || a.closing {
		a.notice.Set(failure(a.tr("连接设置已变更，请重新打开", "Connection settings changed. Reopen the profile.")))
		return
	}
	p, _ := a.saved(t.actual.ID)
	a.open(p, nil)
	if dir != "" {
		a.notice.Set(message{text: a.tr("SSH 无法指定起始目录，已使用登录目录。所选目录", "SSH starts in the login directory. Selected folder") + " · " + fileText(dir)})
	}
}
