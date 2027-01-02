package secret

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	secretService     = "org.freedesktop.secrets"
	secretServicePath = "/org/freedesktop/secrets"
	loginCollection   = "/org/freedesktop/secrets/collection/login"
	// kwalletWrites is how long KWallet holds a change in memory, 5 seconds from the last one, and a margin.
	kwalletWrites = 6 * time.Second
)

// kwallets are KWallet's own names on the bus, from Plasma 6 back.
var kwallets = []string{"org.kde.ksecretd", "org.kde.kwalletd6", "org.kde.kwalletd5"}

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

// settles is KWallet's wait, and none for another Secret Service: GNOME Keyring answers once its file is written.
func settles() time.Duration {
	conn, err := dbus.SessionBus()
	if err != nil {
		return 0
	}
	owner := func(name string) string {
		var unique string
		_ = conn.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, name).Store(&unique)
		return unique
	}
	service := owner(secretService)
	if service != "" && slices.ContainsFunc(kwallets, func(name string) bool { return owner(name) == service }) {
		return kwalletWrites
	}
	// A sandbox's bus hides those names, and then the wallet's own tells.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var byDefault dbus.ObjectPath
	_ = conn.Object(secretService, secretServicePath).CallWithContext(ctx, "org.freedesktop.Secret.Service.ReadAlias", 0, "default").Store(&byDefault)
	if strings.HasSuffix(string(byDefault), "/kdewallet") {
		return kwalletWrites
	}
	return 0
}
