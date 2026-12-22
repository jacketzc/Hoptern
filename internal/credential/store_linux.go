package credential

import (
	"context"
	"maps"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	service                             = "org.freedesktop.secrets"
	root                dbus.ObjectPath = "/org/freedesktop/secrets"
	itemInterface                       = "org.freedesktop.Secret.Item"
	collectionInterface                 = "org.freedesktop.Secret.Collection"
)

// Store opens a private, time-limited bus connection for each operation.
type Store struct{}

func New() *Store { return &Store{} }

// Search attributes are public. Keep profile text and the secret out of them.
func attributes(id, binding, ref string) (map[string]string, error) {
	profile, err := profileHash(id, binding, ref)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"xdg:schema": "com.github.jacketzc.Hoptern.Credential",
		"profile":    profile,
		"binding":    strings.ToLower(binding),
		"reference":  ref,
	}, nil
}

// Put creates a new item without replacing any previous version. The binding
// is a hex SHA-256 digest of the non-secret connection identity. Commit the
// new reference before deleting the old one. On error, keep any nonempty
// reference unchanged with id and binding for Delete retries only. Rollback
// has a separate one-second budget even when the original caller canceled.
func (s *Store) Put(ctx context.Context, id, binding, secret string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ref := newReference()
	attrs, err := attributes(id, binding, ref)
	if err != nil {
		return "", err
	}
	c, err := connect(ctx)
	if err != nil {
		return "", err
	}
	defer c.conn.Close()

	var collection dbus.ObjectPath
	if err := c.call(root, "org.freedesktop.Secret.Service.ReadAlias", "default").Store(&collection); err != nil {
		return "", safeError(ctx, err)
	}
	if collection == "/" {
		return "", ErrUnavailable
	}
	var locked bool
	if err := c.property(collection, collectionInterface, "Locked", &locked); err != nil {
		return "", err
	}
	if locked {
		return "", ErrLocked
	}

	session, err := c.openSession()
	if err != nil {
		return "", err
	}
	props := map[string]dbus.Variant{
		itemInterface + ".Label":      dbus.MakeVariant("Hoptern SSH"),
		itemInterface + ".Attributes": dbus.MakeVariant(attrs),
	}
	var item, prompt dbus.ObjectPath
	err = c.call(collection, collectionInterface+".CreateItem", props, session.encrypt(secret), false).Store(&item, &prompt)
	// A denial during verification cannot undo a successful CreateItem.
	rejected := false
	switch {
	case err != nil:
		err = safeError(ctx, err)
		rejected = err == ErrLocked
	case prompt != "/":
		err = ErrLocked
		rejected = item == "/"
	case item == "/":
		err = ErrUnavailable
	default:
		err = c.verify(item, attrs)
	}
	if err == nil {
		return ref, nil
	}

	// The service may have persisted the item before a lost reply. Never
	// trust an object path from a failed call or sweep by profile alone.
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer stop()
	if rollback := remove(cleanup, attrs); rollback == nil || (rollback == ErrNotFound && rejected) {
		return "", err
	}
	return pendingPrefix + ref, err
}

func (s *Store) Get(ctx context.Context, id, binding, ref string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	attrs, err := attributes(id, binding, ref)
	if err != nil {
		return "", err
	}
	c, err := connect(ctx)
	if err != nil {
		return "", err
	}
	defer c.conn.Close()

	session, err := c.openSession()
	if err != nil {
		return "", err
	}
	item, err := c.find(attrs)
	if err != nil {
		return "", err
	}
	var value wireSecret
	if err := c.call(item, itemInterface+".GetSecret", session.path).Store(&value); err != nil {
		return "", safeError(ctx, err)
	}
	return session.decrypt(value)
}

// Delete is idempotent for ordinary references. For a failed Put's cleanup
// reference, a miss returns ErrCleanupPending: creation may still be in flight
// or hidden. Keep retrying that reference until Delete confirms removal.
func (s *Store) Delete(ctx context.Context, id, binding, ref string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ref, pending := strings.CutPrefix(ref, pendingPrefix)
	attrs, err := attributes(id, binding, ref)
	if err != nil {
		return err
	}
	if err := remove(ctx, attrs); err != ErrNotFound {
		return err
	}
	if pending {
		return ErrCleanupPending
	}
	return nil
}

func remove(ctx context.Context, attrs map[string]string) error {
	c, err := connect(ctx)
	if err != nil {
		return err
	}
	defer c.conn.Close()

	item, err := c.find(attrs)
	if err != nil {
		return err
	}
	var prompt dbus.ObjectPath
	if err := c.call(item, itemInterface+".Delete").Store(&prompt); err != nil {
		return safeError(ctx, err)
	}
	if prompt != "/" {
		return ErrLocked
	}
	return nil
}

func (c *client) find(attrs map[string]string) (dbus.ObjectPath, error) {
	var unlocked, locked []dbus.ObjectPath
	if err := c.call(root, "org.freedesktop.Secret.Service.SearchItems", attrs).Store(&unlocked, &locked); err != nil {
		return "", safeError(c.ctx, err)
	}
	switch {
	case len(unlocked)+len(locked) > 1:
		return "", ErrMismatch
	case len(locked) > 0:
		return "", ErrLocked
	case len(unlocked) == 0:
		return "", ErrNotFound
	}
	return unlocked[0], c.verify(unlocked[0], attrs)
}

func (c *client) verify(path dbus.ObjectPath, want map[string]string) error {
	var got map[string]string
	if err := c.property(path, itemInterface, "Attributes", &got); err != nil {
		return err
	}
	if !maps.Equal(got, want) {
		return ErrMismatch
	}
	return nil
}
