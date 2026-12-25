package main

import (
	"os"
	"reflect"

	"golang.org/x/sys/windows"
)

// beta.13 sets window.inMenu before HeldKeys.LiftAll for every native
// menu (including the system menu). Read it on the UI thread to exclude
// ordinary releases. Without this detail, only a subsequent WM_KEYDOWN
// with bit 30 set can reactivate a possibly lifted key.
func (a *app) watchNativeEnter() {
	a.terminalEnter.inMenu = enterMenuState(reflect.ValueOf(a.w).Elem().FieldByName("native"))
	a.w.OnClosed(func() { a.terminalEnter.inMenu = nil })
}

func enterMenuState(native reflect.Value) func() bool {
	if native.Kind() != reflect.Interface || native.IsNil() {
		return nil
	}
	win := native.Elem()
	if win.Kind() != reflect.Pointer || win.IsNil() || win.Elem().Kind() != reflect.Struct {
		return nil
	}
	if menu := win.Elem().FieldByName("inMenu"); menu.Kind() == reflect.Bool {
		return menu.Bool
	}
	return nil
}

func startupError(err error) {
	msg, _ := windows.UTF16PtrFromString(err.Error())
	title, _ := windows.UTF16PtrFromString("Hoptern")
	windows.MessageBox(0, msg, title, windows.MB_ICONERROR)
}

const (
	nativeLibrary = "ghostty-vt.dll"
	nativeDigest  = "53e8e2dd979702e8f2c48107af19be5a76efc2e88eb7cf1097218e899665da41"
	addressInUse  = windows.WSAEADDRINUSE
)

func selectionSymbols() (uintptr, uintptr) {
	path, err := windows.UTF16PtrFromString(os.Getenv("MYGO_GHOSTTY_VT"))
	if err != nil {
		return 0, 0
	}
	var h windows.Handle
	if windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, path, &h) != nil {
		return 0, 0
	}
	f, _ := windows.GetProcAddress(h, "ghostty_terminal_selection_format_alloc")
	d, _ := windows.GetProcAddress(h, "ghostty_free")
	return f, d
}
