package main

import (
	"fmt"
	"os"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

// MyGo beta.13 opens GTK with RTLD_GLOBAL. Resolve GTK and its loaded
// dependencies only after creating the native window, on the GTK thread.
func bindEnterGTK(name string, dst any) bool {
	address, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
	if err != nil || address == 0 {
		return false
	}
	if data, ok := dst.(*uintptr); ok {
		*data = address // wl_keyboard_interface is data, not a function
	} else {
		purego.RegisterFunc(dst, address)
	}
	return true
}

func nativeEnterGTK() enterGTK {
	return enterGTK{bind: bindEnterGTK, callback: purego.NewCallback, closeFD: unix.Close}
}

func (a *app) watchNativeEnter() {
	// GTK lifts a key only on its real release through the IM context.
	a.terminalEnter.inMenu = func() bool { return false }
	stop, err := nativeEnterGTK().watch(&a.terminalEnter, a.w.NativeHandle())
	if err != nil {
		fmt.Fprintln(os.Stderr, "Hoptern: Enter copy focus recovery unavailable:", err)
		if a.data.Settings.EnterCopy && a.notice != nil {
			a.notice.Set(failure(a.tr("焦点切换时长按 Enter 复制可能会发送回车", "Holding Enter to copy across focus changes may send a return")))
		}
		return
	}
	a.w.OnClosed(stop)
}

func selectionSymbols() (uintptr, uintptr) {
	const noLoad = 4 // RTLD_NOLOAD on Linux amd64
	h, err := purego.Dlopen(os.Getenv("MYGO_GHOSTTY_VT"), purego.RTLD_NOW|noLoad)
	if err != nil {
		return 0, 0
	}
	defer purego.Dlclose(h)
	f, _ := purego.Dlsym(h, "ghostty_terminal_selection_format_alloc")
	d, _ := purego.Dlsym(h, "ghostty_free")
	return f, d
}
