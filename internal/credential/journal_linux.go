package credential

import (
	"context"

	"github.com/godbus/dbus/v5"
)

// PutJournaled reserves the cleanup-only reference immediately before
// CreateItem. The writer owns rollback, including ambiguous replies.
func (s *Store) PutJournaled(ctx context.Context, id, binding, secret string, prepare func(string) error) (string, error) {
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
	if err = c.call(root, "org.freedesktop.Secret.Service.ReadAlias", "default").Store(&collection); err != nil {
		return "", safeError(ctx, err)
	}
	if collection == "/" {
		return "", ErrUnavailable
	}
	var locked bool
	if err = c.property(collection, collectionInterface, "Locked", &locked); err != nil {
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
	if err = prepare(pendingPrefix + ref); err != nil {
		return "", err
	}
	var item, prompt dbus.ObjectPath
	err = c.call(collection, collectionInterface+".CreateItem", props, session.encrypt(secret), false).Store(&item, &prompt)
	switch {
	case err != nil:
		err = safeError(ctx, err)
		if err == ErrLocked {
			// A definite rejection still gets a scoped, idempotent
			// rollback check, just as in Put.
			return ref, err
		}
	case prompt != "/":
		err = ErrLocked
		if item == "/" {
			return ref, err
		}
	case item == "/":
		err = ErrUnavailable
	default:
		err = c.verify(item, attrs)
	}
	if err != nil {
		return pendingPrefix + ref, err
	}
	return ref, nil
}
