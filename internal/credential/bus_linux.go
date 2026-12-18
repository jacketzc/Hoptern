package credential

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/godbus/dbus/v5"
)

type client struct {
	ctx   context.Context
	conn  *dbus.Conn
	owner string
}

// Use only the explicit local session bus. No autolaunch, shared connection,
// fallback to a system bus, or cookie authentication.
func busSocket(address string) (string, error) {
	if strings.Contains(address, ";") {
		return "", ErrUnavailable
	}
	transport, options, _ := strings.Cut(address, ":")
	if transport != "unix" {
		return "", ErrUnavailable
	}
	for _, option := range strings.Split(options, ",") {
		key, value, _ := strings.Cut(option, "=")
		name, err := dbus.UnescapeBusAddressValue(value)
		if err != nil || name == "" || strings.ContainsRune(name, 0) {
			return "", ErrUnavailable
		}
		switch key {
		case "path":
			if strings.HasPrefix(name, "/") {
				return name, nil
			}
		case "abstract":
			return "@" + name, nil
		}
	}
	return "", ErrUnavailable
}

func connect(ctx context.Context) (*client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	socket, err := busSocket(os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
	if err != nil {
		return nil, err
	}
	raw, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, safeError(ctx, err)
	}
	// Bound even authentication and a blocked socket write.
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	conn, err := dbus.NewConn(raw, dbus.WithContext(ctx))
	if err != nil {
		stop()
		raw.Close()
		return nil, safeError(ctx, err)
	}
	c := &client{ctx: ctx, conn: conn}
	err = conn.Auth([]dbus.Auth{dbus.AuthExternal(strconv.Itoa(os.Geteuid()))})
	if err == nil {
		err = conn.Hello()
	}
	if err == nil {
		// Pin object paths to one service instance across search and delete.
		bus := conn.BusObject()
		owner := func() error {
			return bus.CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, service).Store(&c.owner)
		}
		err = owner()
		if e, ok := err.(dbus.Error); ok && e.Name == "org.freedesktop.DBus.Error.NameHasNoOwner" {
			if err = bus.CallWithContext(ctx, "org.freedesktop.DBus.StartServiceByName", 0, service, uint32(0)).Err; err == nil {
				err = owner()
			}
		}
	}
	if err != nil {
		conn.Close()
		return nil, safeError(ctx, err)
	}
	return c, nil
}

func (c *client) call(path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	return c.conn.Object(c.owner, path).CallWithContext(c.ctx, method, 0, args...)
}

func (c *client) property(path dbus.ObjectPath, iface, name string, dest any) error {
	var value dbus.Variant
	if err := c.call(path, "org.freedesktop.DBus.Properties.Get", iface, name).Store(&value); err != nil {
		return safeError(c.ctx, err)
	}
	if err := value.Store(dest); err != nil {
		return ErrUnavailable
	}
	return nil
}

// Never surface D-Bus message bodies, addresses, or caller cancellation causes.
func safeError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e, ok := err.(dbus.Error); ok {
		switch e.Name {
		case "org.freedesktop.Secret.Error.IsLocked", "org.freedesktop.DBus.Error.AccessDenied":
			return ErrLocked
		case "org.freedesktop.DBus.Error.Cancelled", "org.freedesktop.Secret.Error.Cancelled":
			return context.Canceled
		}
	}
	return ErrUnavailable
}
