package main

import (
	"reflect"
	"testing"
)

// Exercise the same private interface and pointer indirection as the
// pinned window, without showing a window or opening a desktop menu.
func TestTerminalEnterWindowsMenuState(t *testing.T) {
	win := &struct{ inMenu bool }{}
	window := &struct{ native any }{native: win}
	menu := enterMenuState(reflect.ValueOf(window).Elem().FieldByName("native"))
	if menu == nil || menu() {
		t.Fatal("expected a window outside the menu")
	}
	k := enterKeys{held: keypadEnter, inMenu: menu}
	win.inMenu = true
	if !k.takeKey(keypadEnter, false, false) || k.lifted != keypadEnter {
		t.Fatal("LiftAll missed the live menu state")
	}
	win.inMenu = false
	if !k.takeKey(keypadEnter, true, true) || !k.takeKey(keypadEnter, false, false) || k.lifted != 0 {
		t.Fatal("physical release after WM_EXITMENULOOP")
	}
	if enterMenuState(reflect.Value{}) != nil {
		t.Fatal("missing platform detail must fall back to repeat evidence")
	}
}
