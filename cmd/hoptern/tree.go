package main

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/sshconfig"
)

type draggedProfile string
type draggedGroup string

type treeSource uint8

const (
	treeProfile treeSource = iota
	treeFavorite
	treeRecent
	treeSearch
	treeSSHConfig
)

type treeRow struct {
	id     string
	source treeSource
}

func (a *app) initTreeRows() {
	a.recentExpanded = ui.NewSignal(false)
	a.selectedRow = ui.NewSignal(treeRow{})
	// The editor and Save as profile select by ID. Keep the clicked
	// reference for edits of the same profile, never for another ID.
	ui.Watch(a.selected.Get, func(id, _ string) {
		if a.selectedRow.Peek().id != id {
			a.selectedRow.Set(treeRow{id, treeProfile})
		}
	})
	a.activeRow = ui.NewMemo(a.activeTreeRow)
}

func (a *app) activeTreeRow() treeRow {
	t := a.current.Get()
	if t == nil || t.p.ID == "" {
		return treeRow{}
	}
	id := t.p.ID
	if a.query.Get() != "" {
		return treeRow{id, treeSearch}
	}
	a.treeRev.Get()
	if _, ok := a.configProfile(id); ok {
		return treeRow{id, treeSSHConfig}
	}
	p, ok := a.saved(id)
	if !ok {
		return treeRow{}
	}
	recent := a.recentExpanded.Get() && slices.Contains(a.data.Recent, id)
	if row := a.selectedRow.Get(); row.id == id {
		if row.source == treeFavorite && p.Favorite || row.source == treeRecent && recent {
			return row
		}
	}
	if !slices.ContainsFunc(a.data.Groups, func(g profile.Group) bool {
		return g.Folded && inGroup(p.Group, g.Path)
	}) {
		return treeRow{id, treeProfile}
	}
	if p.Favorite {
		return treeRow{id, treeFavorite}
	}
	if recent {
		return treeRow{id, treeRecent}
	}
	return treeRow{}
}

func (a *app) groupDialog(old, initial string) {
	value, problem := ui.NewSignal(initial), ui.NewSignal("")
	a.show(&dialog{build: func() {
		submit := func() {
			path := strings.Trim(value.Peek(), " /")
			d := a.data
			if old == "" {
				if path == "" || strings.Contains(path, "//") || slices.ContainsFunc(d.Groups, func(g profile.Group) bool { return g.Path == path }) {
					problem.Set(a.tr("分组名无效或重复", "Invalid or duplicate group"))
					return
				}
				d = d.AddGroup(path)
			} else {
				var err error
				d, err = d.MoveGroup(old, path)
				if err != nil {
					problem.Set(a.tr("无效移动或重名", "Invalid move or duplicate name"))
					return
				}
			}
			a.finish()
			a.data = d
			a.save()
		}
		field(a.tr("分组路径", "Group path"), value).OnSubmit(submit).Focus()
		ui.Text(problem).Style(s.TextColor(danger))
		a.actions(func() { ui.PrimaryButton(a.tr("保存", "Save")).OnClick(submit) })
	}})
}

func (a *app) profileDrop(from draggedProfile, group, before string) {
	p, ok := a.saved(string(from))
	if !ok || p.ID == before {
		return
	}
	p.Group = group
	d := a.data.With(p, false)
	if before != "" {
		list := slices.DeleteFunc(d.Profiles, func(v profile.Profile) bool { return v.ID == p.ID })
		i := slices.IndexFunc(list, func(v profile.Profile) bool { return v.ID == before })
		if i < 0 {
			return
		}
		d.Profiles = slices.Insert(list, i, p)
	}
	a.data = d
	a.save()
}

func (a *app) groupDrop(from draggedGroup, index int) {
	list := slices.Clone(a.data.Groups)
	i := slices.IndexFunc(list, func(g profile.Group) bool { return g.Path == string(from) })
	if i < 0 || i == index {
		return
	}
	v := list[i]
	list = slices.Delete(list, i, i+1)
	a.data.Groups = slices.Insert(list, index, v)
	a.save()
}

// sshConfigGroup renders the read-only group with the same row style as a
// regular group. It is always first and exposes only a refresh action.
func (a *app) sshConfigGroup() {
	folded := a.sshConfigFolded
	ui.Row().Style(s.Height(treeRowHeight), s.Width(s.Fill), s.PaddingLeft(4), s.Gap(5), s.Align(s.Center), s.Hover(s.Background(bar))).OnClick(func() {
		a.sshConfigFolded = !a.sshConfigFolded
		bump(a.treeRev)
	}).ContextMenu(func(m *ui.Menu) {
		m.Item(a.tr("刷新", "Refresh")).OnClick(a.refreshSSHConfig)
	}).Children(func() {
		if folded {
			icon("chevron-right", 16)
		} else {
			icon("chevron-down", 16)
		}
		icon("folder", 16)
		ui.Text(sshconfig.Group).Style(s.SingleLine(true))
	})
	if !folded {
		for _, p := range a.sshConfigs {
			a.node(p, 1, treeSSHConfig)
		}
	}
}

func (a *app) recentGroup() {
	title := a.tr("最近连接", "Recent")
	ui.ButtonBase().Label(title).Style(
		s.Height(treeRowHeight), s.Width(s.Fill), s.PaddingLeft(4), s.Gap(5), s.Justify(s.Start),
		s.Hover(s.Background(bar)), s.Focused(s.Background(bar)),
	).OnClick(func() { a.recentExpanded.Set(!a.recentExpanded.Peek()) }).ContextMenu(func(m *ui.Menu) {
		m.Item(a.tr("清空最近", "Clear recent")).OnClick(func() {
			a.recentExpanded.Set(false)
			a.data.Recent = nil
			a.save()
		})
	}).Children(func() {
		ui.DynamicOn(a.recentExpanded.Get, func(open bool) {
			if open {
				icon("chevron-down", 16)
			} else {
				icon("chevron-right", 16)
			}
		})
		icon("history", 16)
		ui.Text(title).Style(s.FontWeight(s.Bold))
	})
	ui.Show(a.recentExpanded.Get, func() {
		for i, id := range a.data.Recent {
			if slices.Contains(a.data.Recent[:i], id) {
				continue
			}
			if p, ok := a.saved(id); ok {
				a.node(p, 1, treeRecent)
			}
		}
	})
}

func (a *app) treeContents() {
	a.treeRev.Get()
	q := strings.ToLower(a.query.Get())
	matches := func(p profile.Profile) bool {
		return strings.Contains(strings.ToLower(p.Name+" "+p.Host+" "+p.User+" "+p.Group), q)
	}
	if q != "" {
		for _, p := range a.data.Profiles {
			if matches(p) {
				a.node(p, 0, treeSearch)
			}
		}
		for _, p := range a.sshConfigs {
			if matches(p) {
				a.node(p, 0, treeSSHConfig)
			}
		}
		return
	}
	a.sshConfigGroup()
	if slices.ContainsFunc(a.data.Profiles, func(p profile.Profile) bool { return p.Favorite }) {
		ui.Row().Style(s.Height(treeRowHeight), s.Align(s.Center), s.Gap(6)).Children(func() {
			icon("star", 16)
			ui.Text(a.tr("收藏", "Favorites")).Style(s.FontWeight(s.Bold))
		})
		for _, p := range a.data.Profiles {
			if p.Favorite {
				a.node(p, 1, treeFavorite)
			}
		}
	}
	if len(a.data.Recent) > 0 {
		a.recentGroup()
	}
	var draw func(string, int)
	draw = func(parent string, depth int) {
		for i, g := range a.data.Groups {
			path := g.Path
			cut := strings.LastIndex(path, "/")
			if path[:max(0, cut)] != parent {
				continue
			}
			ui.Row().Style(s.Height(treeRowHeight), s.Width(s.Fill), s.PaddingLeft(4+12*depth), s.Gap(5), s.Align(s.Center), s.Hover(s.Background(bar))).Drag(draggedGroup(path)).OnDrop(func(v draggedGroup, _ ui.Point) { a.groupDrop(v, i) }).OnDrop(func(v draggedProfile, _ ui.Point) { a.profileDrop(v, path, "") }).OnClick(func() {
				list := slices.Clone(a.data.Groups)
				list[i].Folded = !g.Folded
				a.data.Groups = list
				a.save()
			}).ContextMenu(func(m *ui.Menu) {
				m.Item(a.tr("新建连接…", "New connection…")).OnClick(func() {
					a.editProfile(profile.Profile{Group: path}, profileEditorOptions{revealOnSave: true})
				})
				m.Item(a.tr("新建子组", "New subgroup")).OnClick(func() { a.groupDialog("", path+"/") })
				m.Item(a.tr("重命名或移动", "Rename or move")).OnClick(func() { a.groupDialog(path, path) })
				m.Item(a.tr("导出分组…", "Export group…")).OnClick(func() { a.exportSelection(nil, path) })
				m.Item(a.tr("删除组及内容", "Delete group and contents")).OnClick(func() { a.deleteProfiles(nil, path) })
			}).Children(func() {
				if g.Folded {
					icon("chevron-right", 16)
				} else {
					icon("chevron-down", 16)
				}
				icon("folder", 16)
				ui.Text(path[cut+1:]).Style(s.SingleLine(true))
			})
			if !g.Folded {
				draw(path, depth+1)
			}
		}
		for _, p := range a.data.Profiles {
			if p.Group == parent {
				a.node(p, depth, treeProfile)
			}
		}
	}
	draw("", 0)
}

func (a *app) extraNode(m *ui.Menu, p profile.Profile) {
	m.Item(a.tr("导出连接…", "Export connection…")).OnClick(func() { a.exportSelection(map[string]bool{p.ID: true}, "") })
	fav := a.tr("收藏", "Add favorite")
	if p.Favorite {
		fav = a.tr("移除收藏", "Remove favorite")
	}
	m.Item(fav).OnClick(func() { p.Favorite = !p.Favorite; a.data = a.data.With(p, false); a.save() })
	m.Item(a.tr("快速复制", "Quick copy")).OnClick(func() {
		q := a.profileCopy(p)
		if q.Prepare() == nil {
			a.data = a.data.With(q, false)
			a.save()
		}
	})
	m.Item(a.tr("移到根目录", "Move to root")).OnClick(func() { a.profileDrop(draggedProfile(p.ID), "", "") })
	m.Item(a.tr("切换批量选择", "Toggle batch selection")).Radio(a.marked[p.ID]).OnClick(func() {
		if a.marked[p.ID] {
			delete(a.marked, p.ID)
		} else {
			a.marked[p.ID] = true
		}
		bump(a.treeRev)
	})
	if len(a.marked) > 0 {
		m.Item(fmt.Sprintf(a.tr("导出所选 (%d)…", "Export selected (%d)…"), len(a.marked))).OnClick(func() { a.exportSelection(a.marked, "") })
		m.Item(fmt.Sprintf(a.tr("删除所选 (%d)", "Delete selected (%d)"), len(a.marked))).OnClick(func() { a.deleteProfiles(a.marked, "") })
	}
}

func inGroup(child, parent string) bool {
	return child == parent || strings.HasPrefix(child, parent+"/")
}

func (a *app) deleteProfiles(ids map[string]bool, group string) {
	del := map[string]bool{}
	active := 0
	for _, p := range a.data.Profiles {
		if ids[p.ID] || group != "" && inGroup(p.Group, group) {
			del[p.ID] = true
			active += a.sessionCount(p.ID)
		}
	}
	for _, p := range a.data.Profiles {
		if !del[p.ID] && del[p.JumpID] {
			a.ask(a.tr("请先修改此连接引用的跳板", "Change the jump reference first")+" · "+p.Name, a.tr("知道了", "OK"), func() {}, nil)
			return
		}
	}
	hasTasks := false
	msg := fmt.Sprintf(a.tr("删除 %s 及 %d 个档案？%d 个活动会话保持打开。已保存凭据将清除。", "Delete %s and %d profiles? %d active sessions stay open. Saved secrets will be cleared."), group, len(del), active)
	msg += a.tr("\n所属映射将停止并删除。", "\nAssociated port mappings will stop and be deleted.")
	for _, p := range a.data.Profiles {
		if del[p.ID] {
			msg += "\n" + p.Name
			if n := a.pendingTasks(p.ID); n > 0 {
				hasTasks = true
				msg += fmt.Sprintf(a.tr(" · %d 个传输将暂停，删除后无法恢复", " · %d transfers will pause and cannot resume after deletion"), n)
			}
		}
	}
	remove := func() {
		for _, p := range a.data.Profiles {
			if del[p.ID] {
				a.dropMappings(p.ID)
				a.data = a.data.Drop(p)
			}
		}
		if group != "" {
			a.data.Groups = slices.DeleteFunc(slices.Clone(a.data.Groups), func(g profile.Group) bool { return inGroup(g.Path, group) })
		}
		clear(a.marked)
		a.selected.Set("")
		a.save()
	}
	if !hasTasks {
		a.ask(msg, a.tr("删除", "Delete"), remove, nil)
		return
	}
	a.show(&dialog{build: func() {
		ui.Text(msg).Style(s.Overflow(s.Scroll), s.Shrink(1))
		ui.Text(a.tr("临时文件将保留。也可先查看传输并稍后删除档案。", "Partial files will be retained. You can inspect transfers before deleting profiles."))
		a.actions(func() {
			ui.Button(a.tr("查看传输", "View transfers")).OnClick(func() { a.finish(); a.openTransfers() })
			ui.PrimaryButton(a.tr("暂停并删除档案", "Pause and delete profiles")).OnClick(func() { a.finish(); remove() })
		})
	}})
}
