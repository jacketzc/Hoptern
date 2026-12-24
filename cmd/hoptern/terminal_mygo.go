package main

import (
	"reflect"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// MyGo beta.13 registers its client but doesn't return it.
type terminalClient interface {
	PrimarySelectionText() string
}

// MyGo beta.13 internal/platform.SurfaceEventKind. ObserveInput can see
// input but cannot take it. A parent OnKey runs after the focused control.
// Use the window's pre-dispatch watchers until MyGo exposes a capture hook.
const (
	enterDown    = 9
	enterUp      = 10
	enterRawDown = 12
	enterRawUp   = 13
	enterText    = 14
	enterCompose = 15
	enterTaken   = 255 // private event routed only to our handler below
)

func (k *enterKeys) watchWindow(c *ui.Context) {
	// Let MyGo update KeysDown before we consume a matching release.
	ui.Untrack(c.KeysDown)
	engine := reflect.ValueOf(c).Elem().FieldByName("e").Elem()
	field := func(name string) reflect.Value {
		v := engine.FieldByName(name)
		return reflect.NewAt(v.Type(), v.Addr().UnsafePointer()).Elem()
	}
	watchers, handlers := field("watchers"), field("events")
	if handlers.IsNil() {
		handlers.Set(reflect.MakeMap(handlers.Type()))
	}
	taken := reflect.New(handlers.Type().Key()).Elem()
	taken.SetUint(enterTaken)
	if handlers.MapIndex(taken).IsValid() {
		return // the window already has its handler
	}
	// Keep all existing watchers and handlers. Reporting true also keeps
	// a consumed key away from the platform's menu shortcuts.
	handlers.SetMapIndex(taken, reflect.MakeFunc(handlers.Type().Elem(), func([]reflect.Value) []reflect.Value {
		return []reflect.Value{reflect.ValueOf(true)}
	}))
	watch := reflect.MakeFunc(watchers.Type().Elem(), func(args []reflect.Value) []reflect.Value {
		if k.held|k.lifted == 0 {
			return nil
		}
		ev := args[0].Elem()
		kind := ev.FieldByName("Kind")
		switch kind.Uint() {
		case enterDown, enterUp, enterRawDown, enterRawUp:
			key := enterFor(ui.Key(ev.FieldByName("Key").Uint()), ui.KeyCode(ev.FieldByName("Code").Uint()))
			down := kind.Uint() == enterDown || kind.Uint() == enterRawDown
			if !k.takeKey(key, down, ev.FieldByName("Repeat").Bool()) {
				return nil
			}
			if handled := ev.FieldByName("Handled"); !handled.IsNil() {
				handled.Elem().SetBool(true)
			}
		case enterText:
			s := ev.FieldByName("Text").String()
			if k.text == 0 || s != "\r" && s != "\n" && s != "\r\n" {
				k.text = 0
				return nil
			}
		case enterCompose:
			k.text = 0
			return nil
		default:
			return nil
		}
		kind.SetUint(enterTaken)
		return nil
	})
	watchers.Set(reflect.Append(watchers, watch))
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
