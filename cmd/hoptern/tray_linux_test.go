package main

import (
	"bufio"
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

func TestTrayHostRegistration(t *testing.T) {
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("needs dbus-daemon")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--nofork", "--session", "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); cmd.Wait() }()
	scan := bufio.NewScanner(out)
	if !scan.Scan() || scan.Text() == "" {
		t.Fatal("missing private bus address")
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", scan.Text())
	if trayHost(ctx, false) {
		t.Fatal("accepted a desktop without a watcher")
	}
	conn, err := dbus.Connect(scan.Text())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	const watcher = "org.kde.StatusNotifierWatcher"
	if _, err = conn.RequestName(watcher, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	props, err := prop.Export(conn, "/StatusNotifierWatcher", prop.Map{watcher: {
		"IsStatusNotifierHostRegistered": {Value: true},
		"RegisteredStatusNotifierItems":  {Value: []string{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !trayHost(ctx, false) || trayHost(ctx, true) {
		t.Fatal("a host alone allows enabling the tray but not hiding the window")
	}
	props.SetMust(watcher, "RegisteredStatusNotifierItems", []string{conn.Names()[0] + "/StatusNotifierItem"})
	if !trayHost(ctx, true) {
		t.Fatal("registered icon unavailable")
	}
	props.SetMust(watcher, "IsStatusNotifierHostRegistered", false)
	if trayHost(ctx, true) {
		t.Fatal("accepted an item without a host")
	}
}
