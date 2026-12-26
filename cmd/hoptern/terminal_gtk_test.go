package main

import (
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"github.com/egoist/mygo/ui"
)

// Exercise the actual registration and callback code with a fake symbol
// table on Windows. Only the Linux desktop probe crosses the native ABI.
func enterTestGTK(symbols map[string]any, cb *any) enterGTK {
	identity := func(p uintptr) uintptr { return p }
	symbols["gtk_widget_get_display"] = identity
	symbols["gtk_native_get_surface"] = identity
	symbols["g_type_check_instance_is_a"] = func(uintptr, uintptr) int32 { return 1 }
	return enterGTK{
		bind: func(name string, dst any) bool {
			v := symbols[name]
			if v == nil {
				return false
			}
			reflect.ValueOf(dst).Elem().Set(reflect.ValueOf(v))
			return true
		},
		callback: func(fn any) uintptr { *cb = fn; return 1 },
	}
}

func TestTerminalEnterX11Registration(t *testing.T) {
	var callback any
	var id uint64
	disconnects := 0
	symbols := map[string]any{
		"gdk_x11_display_get_type":     func() uintptr { return 1 },
		"gdk_x11_display_get_xdisplay": func(p uintptr) uintptr { return p },
		"gdk_x11_surface_get_xid":      func(p uintptr) uintptr { return p },
		"XQueryExtension": func(_ uintptr, name string, opcode, _, _ *int32) int32 {
			if name != "XInputExtension" {
				t.Fatal("unexpected X extension")
			}
			*opcode = 42
			return 1
		},
		"g_signal_connect_data": func(_ uintptr, signal string, cb, _, _ uintptr, _ int32) uint64 {
			if cb == 0 || signal != "xevent" {
				t.Fatal("invalid signal")
			}
			return id
		},
	}
	g := enterTestGTK(symbols, &callback)
	k := enterKeys{held: mainEnter}
	if stop, err := g.watch(&k, 0); stop != nil || err == nil {
		t.Fatal("invalid native window accepted")
	}
	if stop, err := g.watch(&k, 17); stop != nil || err == nil || !strings.Contains(err.Error(), "g_signal_handler_disconnect") || callback != nil {
		t.Fatal("missing cleanup symbol must prevent registration")
	}
	symbols["g_signal_handler_disconnect"] = func(_ uintptr, got uint64) {
		if got != id {
			t.Fatal("wrong handler")
		}
		disconnects++
	}
	if stop, err := g.watch(&k, 17); stop != nil || err == nil {
		t.Fatal("signal handler ID zero accepted")
	}
	id = 7
	stop, err := g.watch(&k, 17)
	if err != nil {
		t.Fatal(err)
	}
	send := callback.(func(uintptr, *enterXCookie, uintptr) int32)
	event := enterXCookie{
		enterXHeader: enterXHeader{kind: 35, extension: 42, eventType: 2},
		data:         &enterXIDeviceEvent{window: 17, detail: 36, flags: 1 << 16},
	}
	if send(17, &event, 0) != 0 || !k.takeKey(mainEnter, true, false) {
		t.Fatal("X11 event stolen or missed")
	}
	k.held = 0
	w := k.own(ui.KeyW, ui.CodeKeyW)
	event.data.detail = 17 + 8
	if send(17, &event, 0) != 0 || !w.resumed {
		t.Fatal("X11 repeat missed when only W is held")
	}
	k.held = mainEnter
	event.data.detail = 36
	send(17, &event, 0) // pending repeat at teardown
	stop()
	stop()
	send(17, &event, 0)
	if disconnects != 1 || k.resumed != 0 || w.resumed {
		t.Fatal("X11 handler still active after stop")
	}
}

func TestTerminalEnterWaylandRegistration(t *testing.T) {
	var callback any
	var native uintptr
	var version uint32
	var rejected int32 = -1
	created, destroyed := 0, 0
	identity := func(p uintptr) uintptr { return p }
	symbols := map[string]any{
		"gdk_wayland_display_get_type":       func() uintptr { return 1 },
		"gdk_display_get_default_seat":       identity,
		"gdk_seat_get_keyboard":              identity,
		"gdk_wayland_device_get_wl_keyboard": func(uintptr) uintptr { return native },
		"gdk_wayland_seat_get_wl_seat":       identity,
		"gdk_wayland_surface_get_wl_surface": identity,
		"wl_keyboard_interface":              uintptr(5),
		"wl_proxy_get_version":               func(uintptr) uint32 { return version },
		"wl_proxy_marshal_array_flags": func(obj uintptr, op uint32, iface uintptr, ver, flags uint32, args *uintptr) uintptr {
			if obj == 17 && op == 1 && iface == 5 && ver == version && flags == 0 && args != nil && *args == 0 {
				created++
				return 8
			}
			if obj == 8 && op == 0 && iface == 0 && ver == version && flags == 1 && args == nil {
				destroyed++
				return 0
			}
			t.Fatal("unexpected Wayland request")
			return 0
		},
		"wl_proxy_add_dispatcher": func(obj, cb, _, _ uintptr) int32 {
			if obj != 8 || cb == 0 {
				t.Fatal("invalid dispatcher")
			}
			return rejected
		},
	}
	g := enterTestGTK(symbols, &callback)
	closed := 0
	g.closeFD = func(fd int) error {
		if fd != 37 {
			t.Fatal("wrong descriptor")
		}
		closed++
		return nil
	}
	k := enterKeys{held: mainEnter}
	for _, v := range []uint32{2, 10} {
		version = v
		if v == 2 {
			native = 9
		} else {
			native = 0
		}
		if stop, err := g.watch(&k, 17); stop != nil || err == nil || created != 0 {
			t.Fatal("requested unsupported keyboard")
		}
	}
	native = 9
	if stop, err := g.watch(&k, 17); stop != nil || err == nil || created != 1 || destroyed != 1 {
		t.Fatal("dispatcher failure must release the keyboard")
	}
	rejected = 0
	version = 9 // wl_keyboard.enter predates server-generated repeats
	stop, err := g.watch(&k, 17)
	if err != nil {
		t.Fatal(err)
	}
	send := callback.(func(uintptr, uintptr, uint32, uintptr, unsafe.Pointer) int32)
	keymap := [3]uintptr{1, 1<<32 | 37, 100}
	send(0, 8, 0, 0, unsafe.Pointer(&keymap))
	key := uint32(28)
	focus := enterWLFocus{window: 17, keys: &enterWLArray{size: 4, data: &key}}
	send(0, 8, 1, 0, unsafe.Pointer(&focus))
	if closed != 1 || !k.takeKey(mainEnter, true, false) {
		t.Fatal("keymap or focus callback")
	}
	send(0, 8, 1, 0, unsafe.Pointer(&focus))
	if k.resumed != mainEnter {
		t.Fatal("missing second focus snapshot")
	}
	send(0, 8, 2, 0, nil)
	args := [4]uintptr{0, 0, 28, 2}
	send(0, 8, 3, 0, unsafe.Pointer(&args))
	if k.resumed != 0 {
		t.Fatal("unfocused callback took a key")
	}
	k.held = 0
	w := k.own(ui.KeyW, ui.CodeKeyW)
	key = 17
	send(0, 8, 1, 0, unsafe.Pointer(&focus))
	if !w.resumed {
		t.Fatal("Wayland snapshot missed when only W is held")
	}
	args = [4]uintptr{0, 0, 17, 1}
	send(0, 8, 3, 0, unsafe.Pointer(&args))
	if w.resumed {
		t.Fatal("fresh Wayland press did not supersede the snapshot")
	}
	args[3] = 2
	send(0, 8, 3, 0, unsafe.Pointer(&args))
	if !w.resumed {
		t.Fatal("compositor repeat missed when only W is held")
	}
	k.held = mainEnter
	key = 28
	send(0, 8, 1, 0, unsafe.Pointer(&focus))
	stop()
	stop()
	send(0, 8, 1, 0, unsafe.Pointer(&focus))
	if created != 2 || destroyed != 2 || k.resumed != 0 || w.resumed {
		t.Fatal("Wayland cleanup")
	}
}
