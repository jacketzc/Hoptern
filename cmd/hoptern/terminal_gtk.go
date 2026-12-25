package main

import (
	"unsafe"

	"github.com/egoist/mygo/ui"
)

// GTK's evdev codes before the XKB offset. Match MyGo's Linux keyCode,
// keeping the two physical keys independent across a focus transition.
func enterEvdev(code uint32) enterKey {
	switch code {
	case 28:
		return mainEnter
	case 96:
		return keypadEnter
	}
	return 0
}

// Xlib XGenericEventCookie and the prefix of XI2 XIDeviceEvent through
// flags, on the supported Linux amd64 ABI. No native pointers are retained.
// Keep the decoding here so the Windows test runner can check both paths.
type enterXHeader struct {
	kind                 int32
	serial               uintptr
	synthetic            int32
	display              uintptr
	extension, eventType int32
}

type enterXCookie struct {
	enterXHeader
	cookie uint32
	data   *enterXIDeviceEvent
}

type enterXIDeviceEvent struct {
	enterXHeader
	time                uintptr
	device, source      int32
	detail              uint32
	root, window, child uintptr
	coords              [4]float64
	flags               uint32
}

const (
	enterXGenericEvent = 35
	enterXIKeyPress    = 2
)

func (ev *enterXCookie) keyPress(opcode int32) bool {
	return ev != nil && ev.kind == enterXGenericEvent && ev.extension == opcode &&
		ev.eventType == enterXIKeyPress && ev.data != nil
}

func (k *enterKeys) x11Press(ev *enterXCookie, opcode int32, window uintptr) {
	const xiKeyRepeat = 1 << 16
	if !ev.keyPress(opcode) || window == 0 || ev.data.window != window {
		return
	}
	k.nativePress(ev.data.detail-8, ev.data.flags&xiKeyRepeat != 0)
}

func (k *enterKeys) nativePress(code uint32, repeat bool) {
	// Only mark a key that Hoptern already owns. A fresh native press
	// supersedes a focus snapshot, even when the old up was lost.
	if press := k.owned[guardedEvdev[code]]; press != nil {
		press.resumed = repeat
	}
	key := enterEvdev(code)
	k.resumed &^= key
	if repeat {
		k.resumed |= key & k.held
	}
}

var guardedEvdev = map[uint32]ui.Key{
	1: ui.KeyEscape, 15: ui.KeyTab, 17: ui.KeyW, 57: ui.KeySpace,
	105: ui.KeyLeft, 106: ui.KeyRight,
}

func (k *enterKeys) trackingPress() bool {
	return k.held != 0 || len(k.owned) != 0
}

func (k *enterKeys) clearResumed() {
	k.resumed = 0
	for _, press := range k.owned {
		press.resumed = false
	}
}

type enterWLArray struct {
	size, alloc uintptr
	data        *uint32
}

// The dispatcher supplies three pointer-sized wl_argument unions.
type enterWLFocus struct {
	serial, window uintptr
	keys           *enterWLArray
}

// wl_keyboard.enter is an authoritative snapshot, including keys still
// down on focus return. Never synthesize presses from it.
func (k *enterKeys) waylandEnter(ev *enterWLFocus, window uintptr) bool {
	if window == 0 || ev.window != window {
		return false
	}
	k.clearResumed()
	if !k.trackingPress() || ev.keys == nil || ev.keys.data == nil {
		return true
	}
	for _, code := range unsafe.Slice(ev.keys.data, ev.keys.size/4) {
		k.nativePress(code, true)
	}
	return true
}

func (k *enterKeys) waylandKey(args *[4]uintptr) {
	// wl_keyboard.key(serial, time, key, state). The UI still owns the
	// release, including any release forwarded by the input method.
	const pressed, repeated = 1, 2
	if state := uint32(args[3]); state == pressed || state == repeated {
		k.nativePress(uint32(args[2]), state == repeated)
	}
}
