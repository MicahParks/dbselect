// Package secret keeps secrets outside the config file, in the keyring of the machine the app runs on: Secret
// Service over D-Bus on Linux, Keychain on macOS, Credential Manager on Windows. It is the only importer of the
// keyring library.
package secret

import (
	"context"
	"errors"
)

// Store keeps a secret under a name. Every call ends with its context: a keyring may wait on its owner.
type Store interface {
	// Available is nil when the store can be used, and otherwise ErrUnavailable with why.
	Available(ctx context.Context) error
	// Get is the secret under name, or ErrNotFound.
	Get(ctx context.Context, name string) (string, error)
	Set(ctx context.Context, name, value string) error
	// Delete removes the secret under name. One that is not there is not an error.
	Delete(ctx context.Context, name string) error
	// Settle waits until what was Set is where it outlasts the keyring's own program. Until then a secret must stay
	// wherever else it is kept.
	Settle(ctx context.Context)
}

// The texts of these errors end a sentence the customer reads: "… the system keyring: <text>".
var (
	ErrNotFound = errors.New("the keyring holds no such secret")
	// ErrUnavailable is a machine with no keyring to reach. What wraps it carries why.
	ErrUnavailable = errors.New("this machine has no keyring dbSelect can reach")
	// ErrNoAnswer is a keyring that did not answer before the call's context ended, as one waiting to be
	// unlocked does.
	ErrNoAnswer = errors.New("the keyring did not answer in time. It may be waiting to be unlocked: unlock it, then try again")
	// ErrLocked is a keyring its owner left locked: the system's prompt to unlock it was dismissed.
	ErrLocked = errors.New("the keyring stayed locked. Unlock it when your system asks, then try again")
	// ErrTooLong is a secret longer than the machine's keyring holds.
	ErrTooLong = errors.New("it is longer than this system's keyring holds")
)
