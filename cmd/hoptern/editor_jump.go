package main

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

type jumpChange struct {
	jump            profile.Profile
	targets         []profile.Profile
	connect, manage bool
}

// Only the jump has been edited. Check the same bindings as Reconcile,
// excluding credentials that were already invalid before this edit.
func affectedJumpTargets(before, after profile.Data, id string) []profile.Profile {
	var targets []profile.Profile
	seen := map[string]bool{}
	for _, p := range before.Profiles {
		if p.JumpID != id || p.CredentialRef == "" || seen[p.ID] {
			continue
		}
		if p.Binding == before.Binding(p) && p.Binding != after.Binding(p) {
			targets = append(targets, p)
			seen[p.ID] = true
		}
	}
	return targets
}

func (a *app) jumpConfirmation(pending *ui.Signal[*jumpChange], confirm func(*jumpChange)) {
	// A nested modal keeps the original editor and its draft mounted.
	ui.DialogFor(pending, func(change *jumpChange, panel ui.Element) {
		a.trackDialogPanel(panel)
		cancel := func() { pending.Set(nil) }
		panel.Style(s.Width(600), s.MaxWidth(s.Percent(96)), s.MaxHeight(s.Percent(95)), s.Padding(16), s.Gap(12))
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Text(fmt.Sprintf(a.tr("保存后，%d 个连接需要重新输入凭据", "Saved credentials will be cleared · %d affected"), len(change.targets))).Style(s.Grow(1), s.MinWidth(0), s.FontWeight(s.Semibold))
			closeLabel := a.tr("关闭", "Close")
			ui.ButtonBase().Label(closeLabel).Tooltip(closeLabel).Style(s.Width(28), s.Height(28), s.Align(s.Center), s.Justify(s.Center)).OnClick(cancel).Children(func() { icon("x", 16) })
		})
		ui.Column().Style(s.Width(s.Fill), s.Shrink(1), s.MinHeight(0), s.Overflow(s.Scroll), s.Gap(8)).Children(func() {
			message := fmt.Sprintf(a.tr("更改跳板机「%s」后，Hoptern 将清除以下连接在本机保存的密码或私钥口令。下次连接时需要重新输入。", "Changing jump host “%s” will clear the locally saved passwords or key passphrases for these connections. You will need to re-enter them next time."), change.jump.Name)
			ui.Text(message).Style(s.Width(s.Fill), s.NoShrink(true))
			labels := make([]string, len(change.targets))
			counts := make(map[string]int)
			for i, p := range change.targets {
				group := p.Group
				if group == "" {
					group = a.tr("未分组", "Ungrouped")
				}
				labels[i] = group + " / " + p.Name + " · " + endpoint(p)
				counts[labels[i]]++
			}
			for i, label := range labels {
				if counts[label] > 1 {
					label += " · ID: " + change.targets[i].ID
				}
				ui.Text(label).Style(s.Width(s.Fill), s.NoShrink(true))
			}
		})
		if change.manage {
			ui.Text(a.tr("保存后将打开端口映射管理。", "Port mappings will open after saving.")).Style(s.Width(s.Fill), s.NoShrink(true))
		} else if change.connect {
			ui.Text(a.tr("保存后将连接此跳板机。", "Hoptern will connect to this jump host after saving.")).Style(s.Width(s.Fill), s.NoShrink(true))
		}
		dialogButtons(ui.Row()).Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Justify(s.End), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Button(a.tr("取消", "Cancel")).OnClick(cancel).Focus()
			ui.Button(a.tr("清除凭据并保存", "Clear credentials and save")).OnClick(func() {
				if pending.Peek() != change {
					return
				}
				pending.Set(nil)
				confirm(change)
			})
		})
	})
}
