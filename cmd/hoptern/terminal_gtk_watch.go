package main

import (
	"errors"
	"fmt"
	"unsafe"
)

// Only the FFI primitives depend on Linux. Keep registration, dispatch
// and cleanup together and exercise them with test symbols on Windows.
type enterGTK struct {
	bind     func(string, any) bool
	callback func(any) uintptr
	closeFD  func(int) error
}

type enterSymbol struct {
	name string
	dst  any
}

func (g enterGTK) require(symbols ...enterSymbol) error {
	for _, s := range symbols {
		if !g.bind(s.name, s.dst) {
			return fmt.Errorf("missing %s", s.name)
		}
	}
	return nil
}

func (g enterGTK) watch(k *enterKeys, window uintptr) (func(), error) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return nil, errors.New("unsupported GTK event ABI")
	}
	if window == 0 {
		return nil, errors.New("missing GTK window")
	}
	var displayOf, surfaceOf func(uintptr) uintptr
	var isA func(uintptr, uintptr) int32
	if err := g.require(
		enterSymbol{"gtk_widget_get_display", &displayOf},
		enterSymbol{"gtk_native_get_surface", &surfaceOf},
		enterSymbol{"g_type_check_instance_is_a", &isA},
	); err != nil {
		return nil, err
	}
	display := displayOf(window)
	if display == 0 {
		return nil, errors.New("missing GDK display")
	}
	// Re-read the native surface after hide/show or a tray round trip.
	surface := func() uintptr { return surfaceOf(window) }
	matches := func(name string) bool {
		var displayType func() uintptr
		return g.bind(name, &displayType) && isA(display, displayType()) != 0
	}
	switch {
	case matches("gdk_x11_display_get_type"):
		return g.watchX11(k, display, surface)
	case matches("gdk_wayland_display_get_type"):
		return g.watchWayland(k, display, surface)
	default:
		return nil, errors.New("no supported GDK display type")
	}
}

// GDK emits xevent with the populated XI2 cookie before translating it
// into a GdkKeyEvent (which drops XIKeyRepeat). Never stop GTK's event.
func (g enterGTK) watchX11(k *enterKeys, display uintptr, surface func() uintptr) (func(), error) {
	var xdisplay, xid func(uintptr) uintptr
	var query func(uintptr, string, *int32, *int32, *int32) int32
	var connect func(uintptr, string, uintptr, uintptr, uintptr, int32) uint64
	var disconnect func(uintptr, uint64)
	if err := g.require(
		enterSymbol{"gdk_x11_display_get_xdisplay", &xdisplay},
		enterSymbol{"gdk_x11_surface_get_xid", &xid},
		enterSymbol{"XQueryExtension", &query},
		enterSymbol{"g_signal_connect_data", &connect},
		enterSymbol{"g_signal_handler_disconnect", &disconnect},
	); err != nil {
		return nil, err
	}
	var opcode, firstEvent, firstError int32
	dpy := xdisplay(display)
	if dpy == 0 || query(dpy, "XInputExtension", &opcode, &firstEvent, &firstError) == 0 {
		return nil, errors.New("XInputExtension unavailable")
	}
	cb := g.callback(func(_ uintptr, ev *enterXCookie, _ uintptr) int32 {
		if k != nil && k.trackingPress() && ev.keyPress(opcode) {
			if s := surface(); s != 0 {
				k.x11Press(ev, opcode, xid(s))
			}
		}
		return 0
	})
	if cb == 0 {
		return nil, errors.New("missing X11 callback")
	}
	id := connect(display, "xevent", cb, 0, 0, 0)
	if id == 0 {
		k = nil // purego retains its callbacks, including failed registrations
		return nil, errors.New("could not connect GDK xevent")
	}
	return func() {
		if k != nil {
			k.clearResumed()
			k = nil
			disconnect(display, id)
		}
	}, nil
}

// Observe focus-entry snapshots on GTK's default seat without replacing
// GTK's listener or dispatching another event loop. GTK stops local repeat
// on leave. Compositor-generated repeats are possible since version 10.
func (g enterGTK) watchWayland(k *enterKeys, display uintptr, surface func() uintptr) (func(), error) {
	var defaultSeat, keyboardOf, wlKeyboard, wlSeat, wlSurface func(uintptr) uintptr
	var versionOf func(uintptr) uint32
	var marshal func(uintptr, uint32, uintptr, uint32, uint32, *uintptr) uintptr
	var listen func(uintptr, uintptr, uintptr, uintptr) int32
	var iface uintptr
	if err := g.require(
		enterSymbol{"gdk_display_get_default_seat", &defaultSeat},
		enterSymbol{"gdk_seat_get_keyboard", &keyboardOf},
		enterSymbol{"gdk_wayland_device_get_wl_keyboard", &wlKeyboard},
		enterSymbol{"gdk_wayland_seat_get_wl_seat", &wlSeat},
		enterSymbol{"gdk_wayland_surface_get_wl_surface", &wlSurface},
		enterSymbol{"wl_proxy_get_version", &versionOf},
		enterSymbol{"wl_proxy_marshal_array_flags", &marshal},
		enterSymbol{"wl_proxy_add_dispatcher", &listen},
		enterSymbol{"wl_keyboard_interface", &iface},
	); err != nil {
		return nil, err
	}
	seat := defaultSeat(display)
	if seat == 0 {
		return nil, errors.New("missing default GDK seat")
	}
	// GDK can have a logical keyboard without a wl_keyboard. Requesting
	// a keyboard on a seat that never had one is a protocol error.
	device, proxy := keyboardOf(seat), wlSeat(seat)
	if device == 0 || proxy == 0 || wlKeyboard(device) == 0 {
		return nil, errors.New("Wayland seat has no keyboard")
	}
	version := versionOf(proxy)
	if version < 3 { // wl_keyboard.release
		return nil, fmt.Errorf("unsupported wl_seat version %d", version)
	}
	const getKeyboard, keyboardRelease, destroy = 1, 0, 1
	var newID uintptr
	keyboard := marshal(proxy, getKeyboard, iface, version, 0, &newID)
	if keyboard == 0 {
		return nil, errors.New("wl_seat.get_keyboard failed")
	}
	stop := func() {
		if k != nil {
			k.clearResumed()
			k = nil
			marshal(keyboard, keyboardRelease, 0, version, destroy, nil)
		}
	}
	focused := false
	cb := g.callback(func(_, target uintptr, opcode uint32, _ uintptr, args unsafe.Pointer) int32 {
		if k == nil || target != keyboard {
			return 0
		}
		const keymap, enter, leave, key = 0, 1, 2, 3
		switch opcode {
		case keymap:
			// Each keyboard owns its descriptor. wl_argument.h is int32
			// in a pointer-sized union. Never map the keymap.
			_ = g.closeFD(int(int32((*[3]uintptr)(args)[1])))
		case enter:
			s := surface()
			focused = s != 0 && k.waylandEnter((*enterWLFocus)(args), wlSurface(s))
		case leave:
			if focused {
				k.clearResumed()
			}
			focused = false
		case key:
			if focused && k.trackingPress() {
				k.waylandKey((*[4]uintptr)(args))
			}
		}
		return 0
	})
	if cb == 0 || listen(keyboard, cb, 0, 0) != 0 {
		stop()
		return nil, errors.New("could not register wl_keyboard dispatcher")
	}
	return stop, nil
}
