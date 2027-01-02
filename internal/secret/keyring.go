package secret

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/MicahParks/dbselect/internal/crash"
)

// service is what the keyring files a saved connection's secret under, aiService its AI login's, sshService its
// SSH key's passphrase, and sshPasswordService its SSH password: the names its owner sees in the system's own
// screen.
const (
	service            = "dbSelect"
	aiService          = "dbSelect AI login"
	sshService         = "dbSelect SSH passphrase"
	sshPasswordService = "dbSelect SSH password"
)

// aiPrefix marks an AI login's name, sshPrefix an SSH key's passphrase's, and sshPasswordPrefix an SSH password's.
// A saved connection's name holds no control character, so none begins so.
const (
	aiPrefix          = "\x00ai\x00"
	sshPrefix         = "\x00ssh\x00"
	sshPasswordPrefix = "\x00ssh-password\x00"
)

// AILogin is the name the AI login of the saved connection called name is kept under.
func AILogin(name string) string {
	return aiPrefix + name
}

// SSHPassphrase is the name the SSH key's passphrase of the saved connection called name is kept under.
func SSHPassphrase(name string) string {
	return sshPrefix + name
}

// SSHPassword is the name the SSH password of the saved connection called name is kept under.
func SSHPassword(name string) string {
	return sshPasswordPrefix + name
}

// Owner is the saved connection a name's secret belongs to: the name itself, or the one whose AI login, SSH key's
// passphrase, or SSH password it is.
func Owner(name string) string {
	_, owner := item(name)
	return owner
}

// item is the keyring's service and account for a name.
func item(name string) (string, string) {
	if owner, ok := strings.CutPrefix(name, aiPrefix); ok {
		return aiService, owner
	}
	if owner, ok := strings.CutPrefix(name, sshPrefix); ok {
		return sshService, owner
	}
	if owner, ok := strings.CutPrefix(name, sshPasswordPrefix); ok {
		return sshPasswordService, owner
	}
	return service, name
}

// backend is the machine's keyring, whose calls take no context and may wait on a prompt.
type backend interface {
	available() error
	get(name string) (string, error)
	set(name, value string) error
	delete(name string) error
	// settles is how long after a set the keyring may still hold it in memory alone.
	settles() time.Duration
}

type keyringStore struct {
	backend backend
	// turn holds the keyring to one call at a time, so a locked one raises one prompt and not one a caller.
	turn chan struct{}
}

// Keyring is the keyring of the machine the app runs on.
func Keyring() Store {
	return newKeyring(system{})
}

func newKeyring(b backend) Store {
	return &keyringStore{backend: b, turn: make(chan struct{}, 1)}
}

// call takes the keyring's turn and runs f against it. A call that gives up waiting leaves f running: the
// library has no way to end one, and one waiting on a prompt holds the turn until the prompt is answered.
func call[T any](ctx context.Context, k *keyringStore, f func() (T, error)) (T, error) {
	select {
	case k.turn <- struct{}{}:
	case <-ctx.Done():
		var zero T
		return zero, ErrNoAnswer
	}
	value, err := await(ctx, func() (T, error) {
		defer func() { <-k.turn }()
		return f()
	})
	if errors.Is(err, ErrNoAnswer) {
		return value, err
	}
	return value, k.explain(err)
}

// await is f's answer, or ErrNoAnswer once ctx ends.
func await[T any](ctx context.Context, f func() (T, error)) (T, error) {
	type outcome struct {
		value T
		err   error
	}
	done := make(chan outcome, 1)
	crash.Go(func() {
		var o outcome
		defer func() { done <- o }()
		defer crash.Reported(&o.err)
		o.value, o.err = f()
	})
	select {
	case o := <-done:
		return o.value, o.err
	case <-ctx.Done():
		var zero T
		return zero, ErrNoAnswer
	}
}

// unlockRefused begins the library's error for an unlock that left the keyring locked, as a dismissed prompt does
// on GNOME Keyring and KWallet: it has no error value for it, and its text names a D-Bus path.
const unlockRefused = "failed to unlock correct collection"

// lockedMeanwhile is KWallet's error for a wallet locked between two calls.
var lockedMeanwhile = regexp.MustCompile(`^Collection /\S+ is locked$`)

// explain sorts the library's error into this package's: a missing secret, one too long, a keyring left locked,
// and a keyring that is not there, which is asked for only once a call has failed.
func (k *keyringStore) explain(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, keyring.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, keyring.ErrSetDataTooBig):
		return ErrTooLong
	}
	// A keyring with no collection cannot be unlocked either, and raises no prompt.
	if unavailable := k.backend.available(); unavailable != nil {
		return unavailable
	}
	if strings.HasPrefix(err.Error(), unlockRefused) || lockedMeanwhile.MatchString(err.Error()) {
		return ErrLocked
	}
	return err
}

// Available takes no turn: it raises no prompt, and must answer while a call waits on one.
func (k *keyringStore) Available(ctx context.Context) error {
	_, err := await(ctx, func() (struct{}, error) { return struct{}{}, k.backend.available() })
	return err
}

// Get takes an empty secret for none, since none is saved empty: KWallet answers so for one it lost before it wrote it.
func (k *keyringStore) Get(ctx context.Context, name string) (string, error) {
	value, err := call(ctx, k, func() (string, error) { return k.backend.get(name) })
	if err == nil && value == "" {
		return "", ErrNotFound
	}
	return value, err
}

func (k *keyringStore) Set(ctx context.Context, name, value string) error {
	_, err := call(ctx, k, func() (struct{}, error) { return struct{}{}, k.backend.set(name, value) })
	return err
}

func (k *keyringStore) Delete(ctx context.Context, name string) error {
	_, err := call(ctx, k, func() (struct{}, error) { return struct{}{}, k.backend.delete(name) })
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (k *keyringStore) Settle(ctx context.Context) {
	select {
	case <-time.After(k.backend.settles()):
	case <-ctx.Done():
	}
}

// system is the library over the machine's keyring.
type system struct{}

func (system) available() error {
	if err := reachable(); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return nil
}

func (system) settles() time.Duration {
	return settles()
}

func (system) get(name string) (string, error) {
	return keyring.Get(item(name))
}

func (system) set(name, value string) error {
	service, account := item(name)
	return keyring.Set(service, account, value)
}

func (system) delete(name string) error {
	return keyring.Delete(item(name))
}
