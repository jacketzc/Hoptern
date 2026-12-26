package main

import (
	"fmt"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func (a *app) mappingTitle() string { return a.tr("端口映射", "Port mappings") }
func (a *app) mappingKind(kind string) string {
	switch kind {
	case profile.Local:
		return a.tr("本地转发", "Local")
	case profile.Remote:
		return a.tr("远程转发", "Remote")
	default:
		return "SOCKS5"
	}
}
func (a *app) mappingTarget(r profile.Mapping) string {
	if r.Kind == profile.SOCKS {
		return a.tr("客户端指定", "Client-specified")
	}
	return r.Target()
}
func (a *app) openMappings(id string) {
	if a.closing {
		return
	}
	for _, t := range a.tabs {
		if t.mappingFilter != nil {
			// The general entry returns to the current filter. Only a
			// profile-specific entry overrides it.
			if id != "" {
				t.mappingFilter.Set(id)
			}
			a.current.Set(t)
			return
		}
	}
	a.newWorkspaceTab(profile.Profile{}, nil, ui.NewSignal(id))
}

func (a *app) mappingProfile(id string) string {
	if p, ok := a.saved(id); ok {
		return p.Name + " · " + endpoint(p)
	}
	return a.tr("全部连接", "All profiles")
}

func (a *app) mappingPage(t *tab) ui.Element {
	filter := t.mappingFilter
	if t.mappingMarks == nil {
		t.mappingMarks = map[string]*ui.Signal[bool]{}
	}
	checked := t.mappingMarks
	batch := func(start bool) {
		for _, r := range a.mappingRules() {
			if filter.Peek() != "" && filter.Peek() != r.ProfileID || checked[r.ID] == nil || !checked[r.ID].Peek() {
				continue
			}
			if start {
				a.startMapping(r)
			} else {
				a.stopMapping(r.ID)
			}
		}
	}
	page := ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(4), s.When(a.islands.Get, s.Gap(islandGap)))
	size := page.Size()
	compact := func() bool { w := size.Get().Width; return w > 0 && w < 400 }
	return page.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.NoShrink(true), s.PaddingX(10), s.PaddingY(4), s.Gap(8), s.Align(s.Center), s.When(a.islands.Get, s.Background(side), s.Radius(islandRadius))).Children(func() {
			ui.Dynamic(func() {
				a.treeRev.Get()
				ids := []string{""}
				seen := map[string]bool{"": true}
				for _, p := range a.data.Profiles {
					if !seen[p.ID] {
						seen[p.ID] = true
						ids = append(ids, p.ID)
					}
				}
				for _, r := range a.sshConfigMappings {
					if !seen[r.ProfileID] {
						seen[r.ProfileID] = true
						ids = append(ids, r.ProfileID)
					}
				}
				ui.SelectNamed(filter, ids, a.mappingProfile).Style(s.Width(210), s.When(compact, s.Width(0), s.MinWidth(0), s.Grow(1)))
			})
			start, stop, create := a.tr("启动所选", "Start selected"), a.tr("停止所选", "Stop selected"), a.tr("新建映射", "New mapping")
			add := func() {
				if len(a.data.Profiles) == 0 {
					a.editor(profile.Profile{})
					return
				}
				a.mappingEditor(profile.Mapping{ProfileID: filter.Peek()})
			}
			ui.Show(compact, func() {
				action := func(name, label string, click func()) {
					ui.ButtonBase().Label(label).Tooltip(label).Style(s.Width(28), s.Height(28), s.Align(s.Center), s.Justify(s.Center), s.Radius(controlRadius), s.Hover(s.Background(selected)), s.Focused(s.Background(selected))).OnClick(click).Children(func() { icon(name, 16) })
				}
				action("play", start, func() { batch(true) })
				action("square", stop, func() { batch(false) })
				action("plus", create, add)
			}, func() {
				formButton(start, func() { batch(true) })
				formButton(stop, func() { batch(false) })
				ui.Box().Style(s.Grow(1))
				primaryAction(create).OnClick(add)
			})
		})
		// Keep the header and body in one horizontal viewport, with a
		// separate vertical viewport for the rules.
		viewport := ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(bg), s.Overflow(s.ScrollX),
			s.When(a.islands.Get, s.Radius(islandRadius)))
		scroll := ui.NewScrollState()
		viewport.TrackScroll(scroll).Children(func() {
			a.mappingTable(t, viewport.Size(), scroll)
		})
	})
}

func (a *app) mappingTable(t *tab, size ui.Reader[ui.Size], scroll *ui.ScrollState) {
	filter, checked := t.mappingFilter, t.mappingMarks
	const inset, selection, actions = 10, 32, 74
	widths := [...]int{128, 110, 86, 148, 148, 160}
	minWidth := 2*inset + selection + actions
	for _, width := range widths {
		minWidth += width
	}
	ui.Column().Style(s.Width(func() float32 { return max(float32(minWidth), size.Get().Width) }), s.Height(s.Fill)).Children(func() {
		cell := func(i int, str string) ui.Element {
			return ui.Text(str).Tooltip(str).Style(s.Width(widths[i]), s.Grow(1), s.NoShrink(true), s.SingleLine(true))
		}
		row := func() ui.Element {
			return ui.Row().Style(s.Width(s.Fill), s.Height(42), s.NoShrink(true), s.Align(s.Center), s.PaddingX(inset))
		}
		row().Style(s.Background(bar), s.When(a.islands.Get, s.Background(side)), s.TextColor(muted)).Children(func() {
			ui.Box().Style(s.Width(selection))
			for i, title := range []string{a.tr("名称", "Name"), a.tr("连接", "Profile"), a.tr("类型", "Type"), a.tr("监听地址", "Listen"), a.tr("目标", "Target"), a.tr("状态", "Status")} {
				cell(i, title)
			}
			ui.Text(a.tr("操作", "Actions")).Style(s.Width(actions))
		})
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Scroll)).Children(func() {
			ui.Dynamic(func() {
				a.treeRev.Get()
				a.mappingRev.Get()
				id := filter.Get()
				count := 0
				for _, r := range a.mappingRules() {
					if id != "" && r.ProfileID != id {
						continue
					}
					count++
					if checked[r.ID] == nil {
						checked[r.ID] = ui.NewSignal(false)
					}
					run := a.runs[r.ID]
					row().Style(s.Hover(s.Background(side))).Children(func() {
						ui.Box().Style(s.Width(selection)).Children(func() { ui.Checkbox(checked[r.ID], "") })
						name := r.Name
						if slices.Contains(a.temporaryRules, r) {
							name = a.tr("临时 · ", "Temp · ") + name
						}
						cell(0, name).Style(s.TextColor(accent), s.Cursor(s.CursorPointer)).OnClick(func() { a.mappingDetails(r) })
						p, _ := a.saved(r.ProfileID)
						if run.running() && !a.currentRoute(run.target) {
							// A profile edit does not move an existing SSH listener.
							cell(1, a.tr("旧配置 · ", "Previous · ")+p.Name).Tooltip(a.tr("仍在使用原连接，停止并重新启动后应用新配置。", "Using the previous connection. Stop and start to apply changes.") + "\n" + route(run.target))
						} else {
							cell(1, p.Name).Tooltip(a.mappingProfile(p.ID))
						}
						cell(2, a.mappingKind(r.Kind))
						cell(3, r.Listen())
						cell(4, a.mappingTarget(r))
						status := cell(5, a.mappingStatus(run))
						if run.running() && run.live.Listening.Load() && !run.live.TargetFailed.Load() {
							status.Style(s.TextColor(success))
						} else if run != nil && (run.err != nil || run.live != nil && run.live.TargetFailed.Load()) {
							status.Style(s.TextColor(danger))
						}
						ui.Row().Style(s.Width(actions), s.Align(s.Center)).Children(func() {
							if run.running() {
								tool("square", a.tr("停止", "Stop"), 16, func() { a.stopMapping(r.ID) })
							} else {
								tool("play", a.tr("启动", "Start"), 16, func() { a.startMapping(r) })
							}
							a.menuTool("ellipsis", a.tr("更多", "More")).PopoverMenuButton(func(m *ui.Menu) { a.mappingMenu(m, r) }, a.menuOptions())
						})
					})
				}
				if count == 0 {
					msg := a.tr("暂无映射。选择“新建映射”开始。", "No mappings yet. Choose New mapping to begin.")
					if len(a.data.Profiles) == 0 {
						msg = a.tr("请先新建并保存 SSH 连接。", "Create and save an SSH profile first.")
					}
					ui.Text(msg).Style(s.Width(func() float32 { return size.Get().Width }), s.MarginLeft(scroll.X), s.Padding(10), s.TextColor(muted))
				}
			})
		})
	})
}

func (a *app) mappingMenu(m *ui.Menu, r profile.Mapping) {
	m.Item(a.tr("详情", "Details")).OnClick(func() { a.mappingDetails(r) })
	m.Item(a.tr("复制监听地址", "Copy listen address")).OnClick(func() { a.c.WriteClipboard(r.Listen()) })
	if _, virtual := a.configMapping(r.ID); virtual {
		return
	}
	if slices.Contains(a.temporaryRules, r) {
		m.Item(a.tr("保存到档案", "Save to profile")).OnClick(func() { a.storeMapping(r, true) })
	}
	m.Item(a.tr("编辑", "Edit")).OnClick(func() {
		if a.runs[r.ID].running() {
			a.ask(a.tr("编辑前需停止映射并关闭现有转发连接。编辑后请重新启动。", "Stop this mapping and close its streams before editing? Start it again after editing."), a.tr("停止并编辑", "Stop & edit"), func() { a.stopMapping(r.ID); a.mappingEditor(r) }, nil)
		} else {
			a.mappingEditor(r)
		}
	})
	m.Item(a.tr("删除", "Delete")).OnClick(func() { a.deleteMapping(r) })
}

func (a *app) mappingDetails(r profile.Mapping) {
	a.show(&dialog{build: func() {
		ui.Text(r.Name + " · " + a.mappingKind(r.Kind)).Style(s.FontWeight(s.Semibold))
		ui.Text(r.Listen() + " → " + a.mappingTarget(r))
		run := a.runs[r.ID]
		if run != nil {
			ui.Text(route(run.target))
		}
		stats := ui.NewSignal("")
		var timer func()
		var refresh func()
		refresh = func() {
			var active, up, down int64
			if run != nil && run.live != nil {
				active = run.live.Active.Load()
				up = run.live.Up.Load()
				down = run.live.Down.Load()
			}
			stats.Set(a.mappingStatus(run) + fmt.Sprintf(a.tr("\n活跃连接 %d · 本次上行 %d B · 下行 %d B", "\nActive %d · This run ↑ %d B · ↓ %d B"), active, up, down))
			timer = a.c.After(500*time.Millisecond, refresh)
		}
		refresh()
		ui.OnCleanup(func() { timer() })
		ui.Text(stats)
		ui.Button(a.tr("关闭", "Close")).OnClick(a.finish)
	}})
}
