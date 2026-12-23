package main

import (
	"net"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
)

func TestTreeReferenceSelection(t *testing.T) {
	a, w := fixtureWindow(t)
	p := profile.Profile{ID: "stable", Name: "fixture", Group: "outer/inner", Favorite: true}
	other := profile.Profile{ID: "other", Name: "second"}
	a.data = a.data.With(p, false).With(other, false).RecentSuccess(p.ID)
	bump(a.treeRev)
	a.newTab(p, nil)
	w.Frame()

	rows := func() []ui.AccessInfo {
		var result []ui.AccessInfo
		for _, n := range w.AccessAll() {
			if n.Role == ui.RoleListItem && n.Name == p.Name {
				result = append(result, n)
			}
		}
		return result
	}
	check := func(index int, active treeSource) {
		t.Helper()
		w.Frame()
		if got := a.activeRow.Peek(); got != (treeRow{p.ID, active}) {
			t.Fatalf("active row = %+v, want source %d", got, active)
		}
		items := rows()
		if index >= len(items) {
			t.Fatalf("missing selection target %d of %d", index, len(items))
		}
		for i, item := range items {
			if item.Selected != (i == index) {
				t.Fatalf("row %d selected = %t, want only %d", i, item.Selected, index)
			}
		}
	}
	if len(rows()) != 2 || !w.HasText("Recent") {
		t.Fatal("Recent must start collapsed")
	}
	toggleRecent := func() {
		t.Helper()
		if err := w.Click("Recent"); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	toggleRecent()
	if len(rows()) != 3 {
		t.Fatalf("expected three references, got %d", len(rows()))
	}
	check(-1, treeProfile)
	for _, i := range []int{1, 0, 2, 1} {
		w.ClickAt(rows()[i].Bounds.Center())
		check(i, []treeSource{treeFavorite, treeRecent, treeProfile}[i])
		if a.selected.Peek() != p.ID {
			t.Fatal("selection changed the profile ID")
		}
	}
	toggleRecent()
	check(-1, treeProfile)
	if len(rows()) != 2 || a.selected.Peek() != p.ID || len(a.tabs) != 1 {
		t.Fatal("folding Recent changed the profile or tab")
	}
	toggleRecent()
	check(1, treeRecent)
	a.selected.Set(other.ID)
	check(-1, treeProfile)
	a.selected.Set(p.ID)
	check(2, treeProfile)
	a.data.Groups[0].Folded = true
	bump(a.treeRev)
	check(-1, treeFavorite)
	p.Favorite = false
	a.data = a.data.With(p, false)
	bump(a.treeRev)
	check(-1, treeRecent)
	a.query.Set(p.Name)
	w.Frame()
	if err := w.Click(p.Name + " · " + p.Group); err != nil {
		t.Fatal(err)
	}
	if a.selectedRow.Peek() != (treeRow{p.ID, treeSearch}) || a.activeRow.Peek() != a.selectedRow.Peek() {
		t.Fatal("search result did not take selection and active marker")
	}
	a.query.Set("")
	check(-1, treeRecent)
}

func TestRecentFoldAndClear(t *testing.T) {
	a, w := fixtureWindow(t)
	a.language.Set("zh")
	p := profile.Profile{ID: "one", Name: "示例", Host: "127.0.0.1", User: "test", Port: 22, Group: "组"}
	a.data = a.data.With(p, false)
	a.data.Groups[0].Folded = true
	a.data = a.data.RecentSuccess(p.ID)
	bump(a.treeRev)
	w.Frame()
	if !w.HasText("最近连接") || w.HasText(p.Name) {
		t.Fatal("new history appeared expanded")
	}
	if err := w.Focus("最近连接"); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyEnter)
	w.Frame()
	if !w.HasText(p.Name) {
		t.Fatal("missing recent entry")
	}
	a.query.Set(p.Name)
	w.Frame()
	if w.HasText("最近连接") || !w.HasText(p.Name+" · "+p.Group) {
		t.Fatal("search results affected by folding")
	}
	a.query.Set("")
	w.Frame()
	if !w.HasText(p.Name) {
		t.Fatal("lost expanded state after search")
	}
	if err := w.Click("最近连接"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if w.HasText(p.Name) || len(a.data.Recent) != 1 {
		t.Fatal("fold must hide without clearing")
	}
	if err := w.RightClick("最近连接"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if err := w.ChooseMenuItem("清空最近"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if w.HasText("最近连接") || len(a.data.Recent) != 0 || len(a.data.Profiles) != 1 {
		t.Fatal("clear must only remove history")
	}
}

type findTestStream struct{ net.Conn }

func (findTestStream) Resize(int, int) error { return nil }

func TestFindToolbarLayoutAndComposition(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("needs verified native library")
	}
	for _, tc := range []struct {
		lang, theme string
		width       float32
	}{
		{"en", "light", 1100}, {"zh", "dark", 264},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			a, w := fixtureWindow(t)
			a.sidebar.Set(false)
			a.data.Settings.Language, a.data.Settings.Theme = tc.lang, tc.theme
			a.preferences()
			w.Resize(tc.width, 520)
			tab, ctx := a.newTab(profile.Profile{ID: "fixture"}, nil)
			conn, peer := net.Pipe()
			defer peer.Close()
			a.attach(ctx, tab, findTestStream{conn})
			if tab.term == nil {
				t.Fatal("terminal unavailable")
			}
			tab.term.Feed([]byte("中\r\n中\r\n中\r\n"))
			w.Frame()
			w.Frame()
			w.Key(ui.Ctrl|ui.Shift, ui.KeyF)
			w.Frame()
			w.Frame()
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := w.Find(label)
				if !ok || r.Empty() || r.X < 44 || r.X+r.W > tc.width {
					t.Fatalf("control %q out of workspace: %+v", label, r)
				}
				return r
			}
			label := a.tr("终端查找", "Find in terminal")
			field := find(label)
			if field.W < 40 || field.X < tc.width-410 || !w.Focused(label) {
				t.Fatalf("unexpected input position or focus: %+v", field)
			}
			w.Compose("zhong", 5)
			w.Key(0, ui.KeyEnter)
			if tab.term.SearchStatus().Text != "" {
				t.Fatal("searched uncommitted composition")
			}
			w.Type("中")
			w.Frame()
			if tab.term.SearchStatus().Text != "中" {
				t.Fatal("missing IME commit")
			}
			for _, count := range []string{"1 / 2", "123456 / 123456"} {
				tab.matches.Set(count)
				w.Frame()
				if find(label) != field {
					t.Fatal("count moved input")
				}
			}
			for _, step := range []struct{ name, count string }{
				{"Aa", "1 / 3"},
				{a.tr("上一个", "Previous match"), "3 / 3"},
				{a.tr("下一个", "Next match"), "1 / 3"},
				{a.tr("关闭", "Close"), ""},
			} {
				name := step.name
				find(name)
				if err := w.Click(name); err != nil {
					t.Fatal(err)
				}
				w.Frame()
				if step.count != "" && (!tab.exactFind || tab.matches.Peek() != step.count) {
					t.Fatalf("unexpected match after %q", name)
				}
			}
			if tab.find.Peek() || !w.Focused("Terminal") {
				t.Fatal("close button did not restore terminal focus")
			}
		})
	}
}
