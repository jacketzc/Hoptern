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
	if code < uint32(len(gtkPositions)) {
		pos := gtkPositions[code]
		if _, press := k.pressFor(pos.key, pos.code); press != nil {
			press.resumed = repeat
		}
	}
	key := enterEvdev(code)
	k.resumed &^= key
	if repeat {
		k.resumed |= key & k.held
	}
}

// GDK reports evdev positions, while MyGo's KeyEvent.Code uses USB HID.
// The second column is only a fallback for events without a Code. Never
// infer the physical position from a shortcut's configured letter.
var gtkPositions = [...]struct {
	code ui.KeyCode
	key  ui.Key
}{
	1: {ui.CodeEscape, ui.KeyEscape},
	2: {ui.CodeDigit1, ui.Key1}, {ui.CodeDigit2, ui.Key2}, {ui.CodeDigit3, ui.Key3},
	{ui.CodeDigit4, ui.Key4}, {ui.CodeDigit5, ui.Key5}, {ui.CodeDigit6, ui.Key6},
	{ui.CodeDigit7, ui.Key7}, {ui.CodeDigit8, ui.Key8}, {ui.CodeDigit9, ui.Key9}, {ui.CodeDigit0, ui.Key0},
	12: {ui.CodeMinus, ui.KeyMinus}, {ui.CodeEqual, ui.KeyEqual}, {ui.CodeBackspace, ui.KeyBackspace}, {ui.CodeTab, ui.KeyTab},
	16: {ui.CodeKeyQ, ui.KeyQ}, {ui.CodeKeyW, ui.KeyW}, {ui.CodeKeyE, ui.KeyE}, {ui.CodeKeyR, ui.KeyR}, {ui.CodeKeyT, ui.KeyT},
	{ui.CodeKeyY, ui.KeyY}, {ui.CodeKeyU, ui.KeyU}, {ui.CodeKeyI, ui.KeyI}, {ui.CodeKeyO, ui.KeyO}, {ui.CodeKeyP, ui.KeyP},
	26: {ui.CodeBracketLeft, ui.KeyBracketLeft}, {ui.CodeBracketRight, ui.KeyBracketRight},
	28: {code: ui.CodeEnter}, {code: ui.CodeControlLeft},
	30: {ui.CodeKeyA, ui.KeyA}, {ui.CodeKeyS, ui.KeyS}, {ui.CodeKeyD, ui.KeyD}, {ui.CodeKeyF, ui.KeyF}, {ui.CodeKeyG, ui.KeyG},
	{ui.CodeKeyH, ui.KeyH}, {ui.CodeKeyJ, ui.KeyJ}, {ui.CodeKeyK, ui.KeyK}, {ui.CodeKeyL, ui.KeyL},
	39: {ui.CodeSemicolon, ui.KeySemicolon}, {ui.CodeQuote, ui.KeyQuote}, {ui.CodeBackquote, ui.KeyBackquote},
	42: {code: ui.CodeShiftLeft}, {ui.CodeBackslash, ui.KeyBackslash},
	44: {ui.CodeKeyZ, ui.KeyZ}, {ui.CodeKeyX, ui.KeyX}, {ui.CodeKeyC, ui.KeyC}, {ui.CodeKeyV, ui.KeyV},
	{ui.CodeKeyB, ui.KeyB}, {ui.CodeKeyN, ui.KeyN}, {ui.CodeKeyM, ui.KeyM},
	51: {ui.CodeComma, ui.KeyComma}, {ui.CodePeriod, ui.KeyPeriod}, {ui.CodeSlash, ui.KeySlash},
	54: {code: ui.CodeShiftRight}, {code: ui.CodeNumpadMultiply}, {code: ui.CodeAltLeft},
	57: {ui.CodeSpace, ui.KeySpace}, {code: ui.CodeCapsLock},
	59: {ui.CodeF1, ui.KeyF1}, {ui.CodeF2, ui.KeyF2}, {ui.CodeF3, ui.KeyF3}, {ui.CodeF4, ui.KeyF4}, {ui.CodeF5, ui.KeyF5},
	{ui.CodeF6, ui.KeyF6}, {ui.CodeF7, ui.KeyF7}, {ui.CodeF8, ui.KeyF8}, {ui.CodeF9, ui.KeyF9}, {ui.CodeF10, ui.KeyF10},
	69: {code: ui.CodeNumLock}, {code: ui.CodeScrollLock},
	71: {code: ui.CodeNumpad7}, {code: ui.CodeNumpad8}, {code: ui.CodeNumpad9}, {code: ui.CodeNumpadSubtract},
	75: {code: ui.CodeNumpad4}, {code: ui.CodeNumpad5}, {code: ui.CodeNumpad6}, {code: ui.CodeNumpadAdd},
	79: {code: ui.CodeNumpad1}, {code: ui.CodeNumpad2}, {code: ui.CodeNumpad3}, {code: ui.CodeNumpad0}, {code: ui.CodeNumpadDecimal},
	86: {code: ui.CodeIntlBackslash}, {ui.CodeF11, ui.KeyF11}, {ui.CodeF12, ui.KeyF12},
	89: {code: ui.CodeIntlRo}, {code: ui.CodeLang3}, {code: ui.CodeLang4}, {code: ui.CodeConvert},
	93: {code: ui.CodeKanaMode}, {code: ui.CodeNonConvert}, {code: ui.CodeNumpadComma},
	96: {code: ui.CodeNumpadEnter}, {code: ui.CodeControlRight}, {code: ui.CodeNumpadDivide}, {code: ui.CodePrintScreen}, {code: ui.CodeAltRight},
	102: {ui.CodeHome, ui.KeyHome}, {ui.CodeArrowUp, ui.KeyUp}, {ui.CodePageUp, ui.KeyPageUp},
	105: {ui.CodeArrowLeft, ui.KeyLeft}, {ui.CodeArrowRight, ui.KeyRight}, {ui.CodeEnd, ui.KeyEnd},
	108: {ui.CodeArrowDown, ui.KeyDown}, {ui.CodePageDown, ui.KeyPageDown}, {ui.CodeInsert, ui.KeyInsert}, {ui.CodeDelete, ui.KeyDelete},
	113: {code: ui.CodeAudioVolumeMute}, {code: ui.CodeAudioVolumeDown}, {code: ui.CodeAudioVolumeUp}, {code: ui.CodePower}, {code: ui.CodeNumpadEqual},
	119: {code: ui.CodePause}, 121: {code: ui.CodeNumpadComma}, {code: ui.CodeLang1}, {code: ui.CodeLang2}, {code: ui.CodeIntlYen},
	125: {code: ui.CodeSuperLeft}, {code: ui.CodeSuperRight}, {ui.CodeContextMenu, ui.KeyContextMenu},
	183: {code: ui.CodeF13}, {code: ui.CodeF14}, {code: ui.CodeF15}, {code: ui.CodeF16}, {code: ui.CodeF17}, {code: ui.CodeF18},
	189: {code: ui.CodeF19}, {code: ui.CodeF20}, {code: ui.CodeF21}, {code: ui.CodeF22}, {code: ui.CodeF23}, {code: ui.CodeF24},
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
