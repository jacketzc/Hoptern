package main

import (
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

// MyGo loads GTK with RTLD_GLOBAL. Use only symbols already loaded by the
// running backend. All callbacks run on GTK's main thread.
func bindEnterGTK(name string, fn any) bool {
	address, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
	if err != nil || address == 0 {
		return false
	}
	purego.RegisterFunc(fn, address)
	return true
}

func (a *app) watchNativeEnter() {
	window := a.w.NativeHandle()
	var displayOf, surfaceOf func(uintptr) uintptr
	var isA func(uintptr, uintptr) int32
	if window == 0 || !bindEnterGTK("gtk_widget_get_display", &displayOf) ||
		!bindEnterGTK("gtk_native_get_surface", &surfaceOf) ||
		!bindEnterGTK("g_type_check_instance_is_a", &isA) {
		return
	}
	display := displayOf(window)
	surface := func() uintptr { return surfaceOf(window) }
	var displayType func() uintptr
	var stop func()
	switch {
	case bindEnterGTK("gdk_x11_display_get_type", &displayType) && isA(display, displayType()) != 0:
		stop = a.terminalEnter.watchX11(display, surface)
	case bindEnterGTK("gdk_wayland_display_get_type", &displayType) && isA(display, displayType()) != 0:
		stop = a.terminalEnter.watchWayland(display, surface)
	}
	if stop != nil {
		a.w.OnClosed(stop)
	}
}

// GDK emits xevent with the populated XI2 cookie before translating it
// into a GdkKeyEvent (which drops XIKeyRepeat). Never stop GTK's event.
func (k *enterKeys) watchX11(display uintptr, surface func() uintptr) func() {
	var xdisplay, xid func(uintptr) uintptr
	var query func(uintptr, string, *int32, *int32, *int32) int32
	var connect func(uintptr, string, uintptr, uintptr, uintptr, int32) uint64
	var disconnect func(uintptr, uint64)
	if !bindEnterGTK("gdk_x11_display_get_xdisplay", &xdisplay) ||
		!bindEnterGTK("gdk_x11_surface_get_xid", &xid) ||
		!bindEnterGTK("XQueryExtension", &query) ||
		!bindEnterGTK("g_signal_connect_data", &connect) ||
		!bindEnterGTK("g_signal_handler_disconnect", &disconnect) {
		return nil
	}
	var opcode, firstEvent, firstError int32
	if query(xdisplay(display), "XInputExtension", &opcode, &firstEvent, &firstError) == 0 {
		return nil
	}
	cb := purego.NewCallback(func(_ uintptr, ev *enterXCookie, _ uintptr) int32 {
		if k != nil && k.held != 0 && ev != nil && ev.kind == enterXGenericEvent {
			if s := surface(); s != 0 {
				k.x11Press(ev, opcode, xid(s))
			}
		}
		return 0
	})
	id := connect(display, "xevent", cb, 0, 0, 0)
	return func() {
		k = nil // purego retains its callbacks
		if id != 0 {
			disconnect(display, id)
		}
	}
}

// GTK cancels client-side repeat on wl_keyboard.leave. Since version 10
// the compositor can also send repeated keys. Read the focus-entry snapshot
// from a second keyboard on GTK's seat without replacing GTK's listener,
// grabbing the keyboard, or dispatching another event loop.
func (k *enterKeys) watchWayland(display uintptr, surface func() uintptr) func() {
	var defaultSeat, keyboardOf, wlSeat, wlSurface func(uintptr) uintptr
	var versionOf func(uintptr) uint32
	var marshal func(uintptr, uint32, uintptr, uint32, uint32, *uintptr) uintptr
	var listen func(uintptr, uintptr, uintptr, uintptr) int32
	if !bindEnterGTK("gdk_display_get_default_seat", &defaultSeat) ||
		!bindEnterGTK("gdk_seat_get_keyboard", &keyboardOf) ||
		!bindEnterGTK("gdk_wayland_seat_get_wl_seat", &wlSeat) ||
		!bindEnterGTK("gdk_wayland_surface_get_wl_surface", &wlSurface) ||
		!bindEnterGTK("wl_proxy_get_version", &versionOf) ||
		!bindEnterGTK("wl_proxy_marshal_array_flags", &marshal) ||
		!bindEnterGTK("wl_proxy_add_dispatcher", &listen) {
		return nil
	}
	seat := defaultSeat(display)
	if seat == 0 || keyboardOf(seat) == 0 {
		return nil
	}
	proxy := wlSeat(seat)
	if proxy == 0 || versionOf(proxy) < 10 {
		return nil
	}
	iface, err := purego.Dlsym(purego.RTLD_DEFAULT, "wl_keyboard_interface")
	if err != nil || iface == 0 {
		return nil
	}
	version := versionOf(proxy)
	const getKeyboard, keyboardRelease, destroy = 1, 0, 1
	var newID uintptr
	keyboard := marshal(proxy, getKeyboard, iface, version, 0, &newID)
	if keyboard == 0 {
		return nil
	}
	stop := func() {
		k = nil
		marshal(keyboard, keyboardRelease, 0, version, destroy, nil)
	}
	// The wire arguments are an array of pointer-sized wl_argument unions.
	focused := false
	cb := purego.NewCallback(func(_, _ uintptr, opcode uint32, _ uintptr, args unsafe.Pointer) int32 {
		const keymap, enter, leave, key = 0, 1, 2, 3
		switch opcode {
		case keymap:
			// Each keyboard owns its own keymap descriptor. Never map it.
			_ = unix.Close(int(int32((*[3]uintptr)(args)[1])))
		case enter:
			if k == nil {
				break
			}
			s := surface()
			focused = s != 0 && k.waylandEnter((*enterWLFocus)(args), wlSurface(s))
		case leave:
			focused = false
		case key:
			if focused && k != nil && k.held != 0 {
				k.waylandKey((*[4]uintptr)(args))
			}
		}
		return 0
	})
	if listen(keyboard, cb, 0, 0) != 0 {
		stop()
		return nil
	}
	return stop
}
