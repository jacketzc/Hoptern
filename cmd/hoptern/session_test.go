package main

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

func TestReconnectBarrier(t *testing.T) {
	m := remote.New(t.TempDir())
	defer m.Close()
	a := &app{}
	add := func(host string) *tab {
		p := profile.Profile{ID: "same", Host: host, User: "test", Port: 22}
		r, err := m.Reserve(t.Context(), destination(a.data, p), 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		tab := &tab{p: p, generation: r.Generation, actual: destination(a.data, p), failed: ui.NewSignal(false)}
		a.tabs = append(a.tabs, tab)
		return tab
	}
	first, second, other := add("a"), add("a"), add("b")
	before := a.affected("same", first)
	if !slices.Equal(before, []*tab{first, second}) || a.sessionCount("same") != 3 {
		t.Fatal("pending scope")
	}
	second.failed.Set(true)
	add("a")
	if slices.Equal(before, a.affected("same", first)) {
		t.Fatal("same count, different members")
	}
	m.Retire(first.actual, first.generation)()
	fresh := add("a")
	if len(a.affected("same", fresh)) != 1 || len(a.affected("same", other)) != 1 {
		t.Fatal("generation leak")
	}
	first.failed.Set(true)
	if len(a.affected("same", first)) != 0 {
		t.Fatal("history can still disconnect")
	}
}
