package secret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
)

// fileStore is a Store in one JSON file: a name to its secret.
type fileStore struct {
	path string
	mu   sync.Mutex
}

// File keeps secrets in the JSON file at path, in plain text, for the tests and for a dev build's e2e specs:
// nothing of the keyring of the machine they run on is read or written.
func File(path string) Store {
	return &fileStore{path: path}
}

func (f *fileStore) Available(context.Context) error {
	return nil
}

func (f *fileStore) Get(_ context.Context, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	secrets, err := f.read()
	if err != nil {
		return "", err
	}
	value, ok := secrets[name]
	if !ok {
		return "", ErrNotFound
	}
	return value, nil
}

func (f *fileStore) Set(_ context.Context, name, value string) error {
	return f.change(func(secrets map[string]string) { secrets[name] = value })
}

func (f *fileStore) Delete(_ context.Context, name string) error {
	return f.change(func(secrets map[string]string) { delete(secrets, name) })
}

func (f *fileStore) Settle(context.Context) {}

func (f *fileStore) change(apply func(map[string]string)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	secrets, err := f.read()
	if err != nil {
		return err
	}
	apply(secrets)
	data, err := json.MarshalIndent(secrets, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(f.path, data, 0o600); err != nil {
		return fmt.Errorf("write the keyring file: %w", err)
	}
	return nil
}

func (f *fileStore) read() (map[string]string, error) {
	secrets := map[string]string{}
	data, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return secrets, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the keyring file: %w", err)
	}
	if err := json.Unmarshal(data, &secrets); err != nil {
		return nil, fmt.Errorf("read the keyring file: %w", err)
	}
	return secrets, nil
}
