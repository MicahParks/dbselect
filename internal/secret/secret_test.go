package secret

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func TestFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keyring.json")
	store := File(path)
	ctx := t.Context()
	if err := store.Available(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, "prod"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before a Set: err = %v", err)
	}
	if err := store.Delete(ctx, "prod"); err != nil {
		t.Fatalf("deleting what is not there: %v", err)
	}
	if err := store.Set(ctx, "prod", "hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, "stage", "hunter3"); err != nil {
		t.Fatal(err)
	}
	if got, err := File(path).Get(ctx, "prod"); err != nil || got != "hunter2" {
		t.Fatalf("another store on the file: %q, %v", got, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the file's mode = %v, %v", info.Mode(), err)
	}
	if err := store.Delete(ctx, "prod"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, "prod"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after a Delete: err = %v", err)
	}
	if got, err := store.Get(ctx, "stage"); err != nil || got != "hunter3" {
		t.Fatalf("the other secret: %q, %v", got, err)
	}
}

// fake is a keyring in memory whose calls wait on locked while it is set, as a keyring does on its prompt.
type fake struct {
	secrets     map[string]string
	unavailable error
	failure     error
	locked      chan struct{}
	calls       chan string
}

func newFake() *fake {
	return &fake{secrets: map[string]string{}, calls: make(chan string, 16)}
}

func (f *fake) wait(call string) error {
	f.calls <- call
	if f.locked != nil {
		<-f.locked
	}
	return f.failure
}

func (f *fake) settles() time.Duration {
	return 0
}

func (f *fake) available() error {
	return f.unavailable
}

func (f *fake) get(name string) (string, error) {
	if err := f.wait("get"); err != nil {
		return "", err
	}
	value, ok := f.secrets[name]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return value, nil
}

func (f *fake) set(name, value string) error {
	if err := f.wait("set"); err != nil {
		return err
	}
	f.secrets[name] = value
	return nil
}

func (f *fake) delete(name string) error {
	if err := f.wait("delete"); err != nil {
		return err
	}
	if _, ok := f.secrets[name]; !ok {
		return keyring.ErrNotFound
	}
	delete(f.secrets, name)
	return nil
}

func TestKeyring(t *testing.T) {
	ctx := t.Context()
	t.Run("a secret goes in, comes out, and goes", func(t *testing.T) {
		store := newKeyring(newFake())
		if _, err := store.Get(ctx, "prod"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("before a Set: err = %v", err)
		}
		if err := store.Set(ctx, "prod", "hunter2"); err != nil {
			t.Fatal(err)
		}
		if got, err := store.Get(ctx, "prod"); err != nil || got != "hunter2" {
			t.Fatalf("Get = %q, %v", got, err)
		}
		if err := store.Delete(ctx, "prod"); err != nil {
			t.Fatal(err)
		}
		if err := store.Delete(ctx, "prod"); err != nil {
			t.Fatalf("deleting what is not there: %v", err)
		}
	})
	t.Run("the library's errors are this package's", func(t *testing.T) {
		tests := map[string]struct {
			failure     error
			unavailable error
			want        error
		}{
			"too long":           {failure: keyring.ErrSetDataTooBig, want: ErrTooLong},
			"a prompt dismissed": {failure: errors.New(unlockRefused + " '/org/freedesktop/secrets/collection/login'"), want: ErrLocked},
			"locked meanwhile":   {failure: errors.New("Collection /org/freedesktop/secrets/collection/kdewallet is locked"), want: ErrLocked},
			"nothing to unlock":  {failure: errors.New(unlockRefused + " '/'"), unavailable: ErrUnavailable, want: ErrUnavailable},
			"no keyring":         {failure: errors.New("no such bus"), unavailable: ErrUnavailable, want: ErrUnavailable},
			"another, as it is":  {failure: os.ErrPermission, want: os.ErrPermission},
			"a missing platform": {failure: keyring.ErrUnsupportedPlatform, unavailable: ErrUnavailable, want: ErrUnavailable},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				backend := newFake()
				backend.failure, backend.unavailable = tt.failure, tt.unavailable
				if err := newKeyring(backend).Set(ctx, "prod", "hunter2"); !errors.Is(err, tt.want) {
					t.Fatalf("err = %v, want %v", err, tt.want)
				}
			})
		}
	})
	t.Run("a keyring that waits on its owner", func(t *testing.T) {
		backend := newFake()
		backend.secrets["prod"] = "hunter2"
		backend.locked = make(chan struct{})
		store := newKeyring(backend)
		short := func() context.Context {
			ctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
			t.Cleanup(cancel)
			return ctx
		}
		if _, err := store.Get(short(), "prod"); !errors.Is(err, ErrNoAnswer) {
			t.Fatalf("the call that raised the prompt: err = %v", err)
		}
		// The first call still holds the keyring's turn, so the next raises no second prompt.
		if err := store.Set(short(), "prod", "other"); !errors.Is(err, ErrNoAnswer) {
			t.Fatalf("a call behind it: err = %v", err)
		}
		if got := len(backend.calls); got != 1 {
			t.Fatalf("the keyring was called %d times, want 1", got)
		}
		if err := store.Available(short()); err != nil {
			t.Fatalf("asking whether there is a keyring, while one call waits: %v", err)
		}
		close(backend.locked)
		if got, err := store.Get(ctx, "prod"); err != nil || got != "hunter2" {
			t.Fatalf("once it is unlocked: %q, %v", got, err)
		}
	})
	t.Run("a secret lost before it was written", func(t *testing.T) {
		backend := newFake()
		backend.secrets["prod"] = ""
		if got, err := newKeyring(backend).Get(ctx, "prod"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get = %q, %v", got, err)
		}
	})
	t.Run("no keyring", func(t *testing.T) {
		backend := newFake()
		backend.unavailable = ErrUnavailable
		if err := newKeyring(backend).Available(ctx); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("err = %v", err)
		}
	})
}

// TestSystemKeyring round-trips a secret, and an AI login's under the same name, through the keyring of the
// machine it runs on, which it is told to touch: DBSELECT_TEST_KEYRING=1. It leaves nothing behind.
func TestSystemKeyring(t *testing.T) {
	if os.Getenv("DBSELECT_TEST_KEYRING") == "" {
		t.Skip("DBSELECT_TEST_KEYRING is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := Keyring()
	const name = "dbselect-test-keyring"
	want := map[string]string{
		name:                "p@ss w\"ord'\n\\ü🔑 " + time.Now().Format(time.RFC3339Nano),
		AILogin(name):       "the AI login's " + time.Now().Format(time.RFC3339Nano),
		SSHPassphrase(name): "the SSH key's " + time.Now().Format(time.RFC3339Nano),
		SSHPassword(name):   "the SSH password " + time.Now().Format(time.RFC3339Nano),
	}
	if err := store.Available(ctx); err != nil {
		t.Fatal(err)
	}
	for key, value := range want {
		if err := store.Set(ctx, key, value); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := store.Delete(context.WithoutCancel(ctx), key); err != nil {
				t.Errorf("the test's secret was left in the keyring: %v", err)
			}
		})
	}
	for key, value := range want {
		if got, err := store.Get(ctx, key); err != nil || got != value {
			t.Fatalf("Get(%q) = %q, %v, want %q", key, got, err, value)
		}
	}
	for key := range want {
		if err := store.Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Get(ctx, key); !errors.Is(err, ErrNotFound) {
			t.Fatalf("after a Delete of %q: err = %v", key, err)
		}
	}
}

func TestItem(t *testing.T) {
	tests := map[string]struct {
		name    string
		service string
		account string
		owner   string
	}{
		"a connection's":   {name: "prod", service: "dbSelect", account: "prod", owner: "prod"},
		"its AI login's":   {name: AILogin("prod"), service: "dbSelect AI login", account: "prod", owner: "prod"},
		"its SSH key's":    {name: SSHPassphrase("prod"), service: "dbSelect SSH passphrase", account: "prod", owner: "prod"},
		"its SSH password": {name: SSHPassword("prod"), service: "dbSelect SSH password", account: "prod", owner: "prod"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			service, account := item(tc.name)
			if service != tc.service || account != tc.account || Owner(tc.name) != tc.owner {
				t.Errorf("item = %q, %q and Owner = %q, want %q, %q, %q.", service, account, Owner(tc.name), tc.service, tc.account, tc.owner)
			}
		})
	}
}
