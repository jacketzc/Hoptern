package main

import (
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

func algoClick(t *testing.T, w *ui.Tester, label string) {
	t.Helper()
	if err := w.Click(label); err != nil {
		t.Fatal(err)
	}
	w.Frame()
}

func TestAlgorithmProfileOrderAndRestore(t *testing.T) {
	a, w := fixtureWindow(t)
	names := remote.Options(false)[0]
	first, second, off := names[1], names[0], names[2]
	a.data.Settings.Algorithms[0] = first + "," + second
	p := profile.Profile{ID: "fixture", Name: "Fixture", Host: "fixture.invalid", User: "tester", Port: 22}
	a.data = a.data.With(p, false)
	open := func() {
		a.editor(p)
		w.Frame()
		algoClick(t, w, "Algorithms")
	}
	open()
	if !w.HasText("Inherit global") || !w.Checked(first) || !w.Checked(second) || w.Checked(off) || w.HasExactText("3") {
		t.Fatal("expected only the inherited pair to be ranked")
	}
	for _, label := range []string{"Move up " + first, "Move down " + second, "Move up " + off, "Move down " + off} {
		r, ok := w.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 {
			t.Fatalf("missing button %q", label)
		}
		w.ClickAt(r.Center())
		w.Frame()
		if !w.HasText("Inherit global") {
			t.Fatalf("disabled button %q edited the draft", label)
		}
	}
	algoClick(t, w, "Move up "+second)
	algoClick(t, w, "Basic")
	algoClick(t, w, "Algorithms")
	if !w.HasText("Custom") {
		t.Fatal("lost custom order when changing tabs")
	}
	algoClick(t, w, "Save")
	p, _ = a.saved(p.ID)
	if p.Algorithms[0] != second+","+first || p.Legacy {
		t.Fatal("did not save the requested order")
	}
	open()
	algoClick(t, w, first)
	algoClick(t, w, second)
	if !w.HasText("Select at least one algorithm") {
		t.Fatal("missing empty selection warning")
	}
	algoClick(t, w, "Save")
	if !a.modal.Peek() || a.data.Profiles[0] != p {
		t.Fatal("saved empty list")
	}
	algoClick(t, w, "Restore inheritance")
	algoClick(t, w, "Save")
	p, _ = a.saved(p.ID)
	if p.Algorithms[0] != "" || destination(a.data, p).Algorithms[0] != first+","+second {
		t.Fatal("restore did not clear the override")
	}
}

func algoWindow(t *testing.T, f *algorithmForm, global bool, lang string, width float32) *ui.Tester {
	t.Helper()
	a := &app{language: ui.NewSignal(lang)}
	w := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(10), s.Overflow(s.Scroll), s.FontSize(13)).Children(func() {
			a.algorithmEditor(f, global)
		})
	}, width, 402)
	t.Cleanup(w.Close)
	w.Frame()
	return w
}

func TestAlgorithmGlobalGroups(t *testing.T) {
	f := algorithms([5]string{}, false)
	w := algoWindow(t, f, true, "zh", 300)
	if w.HasText("旧算法") || !w.HasText("安全默认") {
		t.Fatal("unexpected global policy controls")
	}
	var want [5]string
	for i, group := range []string{"密钥交换 (KEX)", "加密算法 (Cipher)", "消息认证 (MAC)", "主机密钥 (Host Key)", "用户签名 (Public Key Authentication)"} {
		algoClick(t, w, "算法组")
		algoClick(t, w, group)
		list := remote.Options(false)[i]
		if !w.Checked(list[0]) || !w.HasText("安全默认") {
			t.Fatalf("incorrect defaults for %s", group)
		}
		algoClick(t, w, "降低优先级 "+list[0])
		list[0], list[1] = list[1], list[0]
		want[i] = strings.Join(list, ",")
		if !w.HasText("自定义") || f.values.Peek() != want {
			t.Fatalf("incorrect override for %s", group)
		}
	}
	algoClick(t, w, "恢复默认")
	want[4] = ""
	if f.values.Peek() != want || !w.HasText("安全默认") {
		t.Fatal("restore changed other groups")
	}
}

func TestAlgorithmLegacyOptIn(t *testing.T) {
	f := algorithms([5]string{}, false)
	w := algoWindow(t, f, false, "en", 624)
	const label = "Allow legacy algorithms for this connection"
	secure := remote.Options(false)[0]
	legacy := remote.Options(true)[0][len(secure)]
	if f.legacy.Peek() || w.HasText(legacy) {
		t.Fatal("legacy choices shown by default")
	}
	algoClick(t, w, label)
	if !f.legacy.Peek() || w.Checked(legacy) || f.values.Peek()[0] != "" {
		t.Fatal("opt-in must only reveal the extra choices")
	}
	r, _ := w.Find(secure[0])
	w.Scroll(r.Center(), 0, 31)
	if err := w.Focus(legacy); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeySpace)
	w.Frame()
	want := strings.Join(secure, ",") + "," + legacy
	if f.values.Peek()[0] != want || !w.Checked(legacy) {
		t.Fatal("legacy choice not appended")
	}
	// Moving the eighth row below the viewport should keep it reachable.
	w.Scroll(r.Center(), 0, -31)
	last := secure[7]
	algoClick(t, w, "Move down "+last)
	algoClick(t, w, "Move up "+last)
	algoClick(t, w, label)
	target := remote.Target{Host: "fixture.invalid", Port: 22, User: "tester", Algorithms: f.values.Peek(), Legacy: f.legacy.Peek()}
	if target.Algorithms[0] != want || target.Legacy || remote.Validate(target) == nil {
		t.Fatal("disabling legacy must preserve the draft and reject the disabled choice")
	}
	algoClick(t, w, legacy)
	if f.values.Peek()[0] != strings.Join(secure, ",") {
		t.Fatal("cannot remove disabled legacy choice")
	}
}

func TestAlgorithmNarrowName(t *testing.T) {
	w := algoWindow(t, algorithms([5]string{}, false), false, "en", 280)
	name := remote.Options(false)[0][0]
	if err := w.Hover(name); err != nil {
		t.Fatal(err)
	}
	w.Advance(time.Second)
	shown := 0
	for _, text := range w.Texts() {
		if text == name {
			shown++
		}
	}
	if shown != 2 {
		t.Fatal("expected the truncated name and a full name tooltip")
	}
}

func TestAlgorithmStoredDuplicates(t *testing.T) {
	names := remote.Options(false)[0]
	first, second := names[1], names[2]
	padded := " " + first + "\t"
	for _, tc := range []struct {
		name, stored, remove, want string
	}{
		{"exact", first + "," + first + "," + second, "1", first + "," + second},
		{"padded", padded + "," + second + "," + first, "3", padded + "," + second},
		{"blank", first + ",  ," + second, "2", first + "," + second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := algorithms([5]string{tc.stored}, false)
			w := algoWindow(t, f, false, "en", 624)
			target := remote.Target{Host: "fixture.invalid", Port: 22, User: "tester", Algorithms: f.values.Peek()}
			if target.Algorithms[0] != tc.stored || remote.Validate(target) == nil {
				t.Fatal("opening the editor must preserve the invalid list for validation")
			}
			for _, rank := range []string{"1", "2", "3"} {
				if !w.HasExactText(rank) {
					t.Fatalf("missing rank %s", rank)
				}
			}
			// Select the checkbox by rank, even when multiple rows have the same name.
			box, ok := w.Find(first)
			if !ok || !w.Checked(first) {
				t.Fatal("missing checked algorithm")
			}
			rank, _ := w.Find(tc.remove)
			w.ClickAt(ui.Point{X: box.Center().X, Y: rank.Center().Y})
			w.Frame()
			target.Algorithms = f.values.Peek()
			if got := target.Algorithms[0]; got != tc.want || remote.Validate(target) != nil {
				t.Fatalf("removed wrong entry: got %q, want %q", got, tc.want)
			}
			if !w.Checked(first) || !w.Checked(second) || w.HasExactText("3") {
				t.Fatal("remaining choices must stay checked and ranked")
			}
		})
	}
}

func TestAlgorithmEmptyTokenCannotInherit(t *testing.T) {
	name := remote.Options(false)[0][0]
	f := algorithms([5]string{name + ","}, false)
	w := algoWindow(t, f, true, "en", 624)
	if !w.Checked("Empty algorithm name") || f.values.Peek()[0] != name+"," {
		t.Fatal("empty entry hidden or rewritten")
	}
	algoClick(t, w, name)
	if f.values.Peek()[0] != "-" || !w.HasText("Select at least one algorithm") {
		t.Fatal("a lone empty entry must not become secure defaults")
	}
}
