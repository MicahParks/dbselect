package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// previousPath is where the file at path is kept as it was before this version first wrote it.
func previousPath(path string) string {
	path = throughLinks(path)
	ext := filepath.Ext(path)
	return strings.TrimSuffix(path, ext) + ".previous" + ext
}

// previousFor is the copy kept of the file at path, empty where there is none that build opens.
func previousFor(path, build string) string {
	previous := previousPath(path)
	data, err := os.ReadFile(previous)
	if err != nil || laterThan(data, build) != "" {
		return ""
	}
	if _, err := parse(data); err != nil {
		return ""
	}
	return previous
}

// keepPrevious copies the file before this build's first write over an earlier one's, which that one then no longer
// opens.
func (s *Store) keepPrevious() error {
	if s.build == "" {
		return nil
	}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the config file: %w", err)
	}
	if fileVersion(data) == s.build {
		return nil
	}
	kept, err := withoutFileSecrets(data)
	if err != nil {
		return fmt.Errorf("keep a copy of the earlier config file: %w", err)
	}
	return replaceFile(previousPath(s.path), kept)
}

// withoutFileSecrets is a config file without the secrets it holds itself, so a password changed, deleted, or moved to
// the keyring since is in no copy. Its entry says the keyring has it instead: an entry of a token alone is refused
// without one, and the version that opens the copy asks for it again. The keys are taken out of the file as it is, not
// written from a Config, which holds them as this version reads them.
func withoutFileSecrets(data []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var file map[string]any
	if err := decoder.Decode(&file); err != nil {
		return nil, err
	}
	for key, value := range file {
		switch {
		case strings.EqualFold(key, keyMCPToken):
			delete(file, key)
		case strings.EqualFold(key, keyConnections):
			entries, _ := value.([]any)
			for _, entry := range entries {
				stashEntry(entry)
			}
		}
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err := encoder.Encode(file)
	return out.Bytes(), err
}

func stashEntry(entry any) {
	fields, _ := entry.(map[string]any)
	stash(fields, "password")
	for key, value := range fields {
		inner, _ := value.(map[string]any)
		switch {
		case strings.EqualFold(key, "mcpLogin"):
			stash(inner, "password")
		case strings.EqualFold(key, "ssh"):
			for key, value := range inner {
				signIn, _ := value.(map[string]any)
				if strings.EqualFold(key, "password") {
					stash(signIn, "password")
				} else if strings.EqualFold(key, "keyFile") {
					stash(signIn, "passphrase")
				}
			}
		case strings.EqualFold(key, "url"):
			raw, _ := value.(string)
			redacted, err := engine.RedactURL(raw)
			if err != nil {
				// No engine opens it either. Its scheme keeps the entry's engine.
				scheme, _, found := strings.Cut(raw, "://")
				if !found {
					scheme = "postgres"
				}
				redacted = scheme + ":"
			}
			if redacted != raw {
				fields[key] = redacted
				fields["passwordStore"] = PasswordStoreKeyring
			}
		}
	}
}

// stash takes the secret under word, in any case as the decoder reads a key, out of fields.
func stash(fields map[string]any, word string) {
	for key, value := range fields {
		if secret, ok := value.(string); ok && secret != "" && strings.EqualFold(key, word) {
			delete(fields, key)
			fields[word+"Store"] = PasswordStoreKeyring
		}
	}
}
