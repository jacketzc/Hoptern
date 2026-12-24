package main

import (
	"reflect"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// MyGo beta.13 registers its client but doesn't return it. OnKeyUp replaces
// that client's release handling even when it returns false. Decorate the
// client instead so all unrelated releases, IME, PRIMARY and menu commands
// still reach the original view. Replace this adapter when MyGo exposes the
// mounted client and a conditional ClearSelection.
type terminalClient interface {
	ui.TextClient
	KeyReleased(ui.KeyEvent) bool
	PrimarySelectionText() string
	Command(string, bool) bool
	RefusesComposition() bool
	PointerCursor(float32, float32) style.CursorShape
}

// Only the UI thread reads v. Use the field's actual type and address,
// never a copied terminal, hard-coded offsets or a mirrored struct.
func mountedTerminalClient(term *terminal.Terminal) terminalClient {
	v := reflect.ValueOf(term).Elem().FieldByName("v")
	return reflect.NewAt(v.Type().Elem(), v.UnsafePointer()).Interface().(terminalClient)
}

// Clipboard completion can race with output or closing the tab. Check the
// selection again and clear it under the same lock MyGo uses for its VT.
// No grid references survive the lock and clipboard I/O never holds it.
func clearCopiedSelection(term *terminal.Terminal, text string) bool {
	t := reflect.ValueOf(term).Elem()
	lock := t.FieldByName("mu")
	mu := reflect.NewAt(lock.Type(), lock.Addr().UnsafePointer()).Interface().(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	field := t.FieldByName("term")
	if field.IsNil() {
		return false
	}
	vt := reflect.NewAt(field.Type().Elem(), field.UnsafePointer())
	selection := vt.Interface().(interface{ SelectionText() (string, bool) })
	if current, ok := selection.SelectionText(); !ok || current != text {
		return false
	}
	set := vt.MethodByName("SetSelection")
	set.Call([]reflect.Value{reflect.Zero(set.Type().In(0))})
	return true
}
