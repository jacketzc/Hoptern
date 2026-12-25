package main

import (
	"reflect"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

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
	// Context menus have no Hoptern trigger signal like menuOptions.
	menu := engine.FieldByName("menuOpen")
	k.drawnMenu = func() bool { return !menu.IsNil() }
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
		if k.held|k.lifted == 0 && len(k.owned) == 0 && (k.modal == nil || !k.modal.Peek()) {
			return nil
		}
		ev := args[0].Elem()
		kind := ev.FieldByName("Kind")
		switch kind.Uint() {
		case enterDown, enterUp, enterRawDown, enterRawUp:
			logical := ev.FieldByName("Key")
			key, code := ui.Key(logical.Uint()), ui.KeyCode(ev.FieldByName("Code").Uint())
			down := kind.Uint() == enterDown || kind.Uint() == enterRawDown
			if !k.captureKey(c, key, code, down, ev.FieldByName("Repeat").Bool()) {
				// Code-only keypad events bypass MyGo's button activation.
				if down && enterFor(key, code) != 0 && k.modal != nil && k.modal.Peek() {
					logical.SetUint(uint64(ui.KeyEnter))
					kind.SetUint(enterDown)
				}
				return nil
			}
			if handled := ev.FieldByName("Handled"); !handled.IsNil() {
				handled.Elem().SetBool(true)
			}
		case enterText:
			s := ev.FieldByName("Text").String()
			if s == " " && k.owned[ui.KeySpace] != nil || s == "\x1b" && k.owned[ui.KeyEscape] != nil ||
				s == "\x17" && k.owned[ui.KeyW] != nil || s == "\t" && k.owned[ui.KeyTab] != nil {
				break
			}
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

// Check again under MyGo's VT lock before clearing after clipboard completion.
func terminalSelection(term *terminal.Terminal, clearIf *string) (string, bool) {
	t := reflect.ValueOf(term).Elem()
	lock := t.FieldByName("mu")
	mu := reflect.NewAt(lock.Type(), lock.Addr().UnsafePointer()).Interface().(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	field := t.FieldByName("term")
	if field.IsNil() {
		return "", false
	}
	vt := reflect.NewAt(field.Type().Elem(), field.UnsafePointer())
	handle := uintptr(vt.Elem().FieldByName("h").Uint())
	text, result := readSelection(handle, true)
	if result == selectionAbsent {
		return "", false
	}
	if result == 0 && text == "" {
		// A spaces-only selection still owns the entire Enter press.
		// Retry without trimming only after a successful empty read.
		text, _ = readSelection(handle, false)
	}
	if clearIf == nil {
		return text, true
	}
	if text != *clearIf {
		return "", false
	}
	set := vt.MethodByName("SetSelection")
	set.Call([]reflect.Value{reflect.Zero(set.Type().In(0))})
	return text, true
}

// Same by-value GhosttyTerminalSelectionFormatOptions ABI as the pinned
// MyGo VT binding. Reuse the loaded, verified library.
type selectionOptions struct {
	Size         uintptr
	Emit         int32
	Unwrap, Trim bool
	Selection    uintptr
}

type formatSelection func(uintptr, uintptr, selectionOptions, **byte, *uintptr) int32
type freeSelection func(uintptr, *byte, uintptr)

var selectionFunctions = sync.OnceValues(func() (formatSelection, freeSelection) {
	var format formatSelection
	var free freeSelection
	f, d := selectionSymbols()
	if f != 0 && d != 0 {
		purego.RegisterFunc(&format, f)
		purego.RegisterFunc(&free, d)
	}
	return format, free
})

// MyGo's SelectionText collapses every error to false. Only the pinned
// GhosttyResult.NoValue permits sending Enter. An unreadable selection
// must consume it and remain available for retry.
const selectionAbsent int32 = -4

func readSelection(handle uintptr, trim bool) (string, int32) {
	format, free := selectionFunctions()
	if format == nil {
		return "", -1
	}
	var p *byte
	var n uintptr
	opts := selectionOptions{Size: unsafe.Sizeof(selectionOptions{}), Unwrap: true, Trim: trim}
	result := format(handle, 0, opts, &p, &n)
	if result != 0 || p == nil {
		return "", result
	}
	defer free(0, p, n)
	return string(unsafe.Slice(p, n)), 0
}
