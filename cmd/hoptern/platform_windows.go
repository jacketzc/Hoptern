package main

import "golang.org/x/sys/windows"

// MyGo already reports the previous key state from WM_KEYDOWN bit 30.
func (a *app) watchNativeEnter() {}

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
