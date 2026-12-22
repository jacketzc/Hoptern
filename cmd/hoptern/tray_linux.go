package main

import (
	"context"
	"os"
	"strings"

	"github.com/godbus/dbus/v5"
)

// MyGo exports a StatusNotifierItem even on desktops without an indicator
// extension. Require a real host and, for hiding, our own registered item.
func trayHost(ctx context.Context, requireItem bool) bool {
	conn, err := dbus.SessionBusPrivateNoAutoStartup(dbus.WithContext(ctx))
	if err != nil {
		return false
	}
	defer conn.Close()
	if conn.Auth(nil) != nil || conn.Hello() != nil {
		return false
	}
	const watcher = "org.kde.StatusNotifierWatcher"
	obj := conn.Object(watcher, "/StatusNotifierWatcher")
	get := func(name string, dst any) error {
		return obj.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", dbus.FlagNoAutoStart, watcher, name).Store(dst)
	}
	var ready bool
	if get("IsStatusNotifierHostRegistered", &ready) != nil || !ready {
		return false
	}
	if !requireItem {
		return true
	}
	var items []string
	if get("RegisteredStatusNotifierItems", &items) != nil {
		return false
	}
	for _, item := range items {
		name, path, _ := strings.Cut(item, "/")
		if path != "" && path != "StatusNotifierItem" {
			continue
		}
		// Some watchers return a unique bus name, others a service name.
		var pid uint32
		err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetConnectionUnixProcessID", 0, name).Store(&pid)
		if err == nil && pid == uint32(os.Getpid()) {
			return true
		}
	}
	return false
}
