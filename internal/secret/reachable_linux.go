package secret

import (
	"errors"
	"slices"

	"github.com/godbus/dbus/v5"
)

const (
	secretService     = "org.freedesktop.secrets"
	secretServicePath = "/org/freedesktop/secrets"
	loginCollection   = "/org/freedesktop/secrets/collection/login"
)

// reachable asks the session bus for a Secret Service with a collection the library writes to: the login
// collection, else the one the default alias names. It unlocks nothing, so it raises no prompt.
func reachable() error {
	conn, err := dbus.SessionBus()
	if err != nil {
		return err
	}
	obj := conn.Object(secretService, secretServicePath)
	collections, err := obj.GetProperty("org.freedesktop.Secret.Service.Collections")
	if err != nil {
		return err
	}
	if paths, ok := collections.Value().([]dbus.ObjectPath); ok && slices.Contains(paths, loginCollection) {
		return nil
	}
	var byDefault dbus.ObjectPath
	if err := obj.Call("org.freedesktop.Secret.Service.ReadAlias", 0, "default").Store(&byDefault); err != nil {
		return err
	}
	if byDefault == "/" {
		return errors.New("the keyring has no collection to keep a password in")
	}
	return nil
}
