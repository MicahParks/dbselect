//go:build !linux

package secret

import (
	"errors"
	"runtime"
	"time"
)

// reachable reports the keyring every macOS and Windows machine has: Keychain and Credential Manager.
func reachable() error {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return nil
	}
	return errors.New("dbSelect knows no keyring on " + runtime.GOOS)
}

// settles is none: Keychain and Credential Manager answer once a secret is kept.
func settles() time.Duration {
	return 0
}
