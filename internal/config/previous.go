package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// previousPaths are where the file at path is kept as it was before this version first wrote it: the first, or the
// second where something that cannot be replaced has the first's name.
func previousPaths(path string) []string {
	path = throughLinks(path)
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext) + ".previous"
	return []string{base + ext, base + "-2" + ext}
}

// previousFor is the last copy kept of the file at path, empty where there is none that build opens.
func previousFor(path, build string) string {
	var last string
	var at time.Time
	for _, previous := range previousPaths(path) {
		info, err := os.Stat(previous)
		if err != nil || last != "" && !info.ModTime().After(at) {
			continue
		}
		data, err := os.ReadFile(previous)
		if err != nil || laterThan(data, build) != "" {
			continue
		}
		if _, err := parse(data); err == nil {
			last, at = previous, info.ModTime()
		}
	}
	return last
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
	for _, previous := range previousPaths(s.path) {
		if err = replaceFile(previous, kept, nil); err == nil {
			return nil
		}
	}
	return err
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
			if bare, held := bareURL(raw); held {
				fields[key] = bare
				if takesStore(fields, raw) {
					fields["passwordStore"] = PasswordStoreKeyring
				}
			}
		}
	}
}

// takesStore reports an entry whose URL's secret the keyring may keep: not one of a file, nor one whose command prints
// it.
func takesStore(fields map[string]any, raw string) bool {
	named := Connection{URL: raw}
	for key, value := range fields {
		if strings.EqualFold(key, "engine") {
			named.Engine, _ = value.(string)
		} else if command, _ := value.([]any); strings.EqualFold(key, "passwordCommand") && len(command) > 0 {
			return false
		}
	}
	rules, _ := traits.TraitsOf(named.EngineOf())
	return !rules.File
}

var (
	// keywordValue begins libpq's form of a URL.
	keywordValue = regexp.MustCompile(`^\s*[a-z_]+\s*=`)
	// namesSecret is a key that says it holds a secret, in a URL of any kind.
	namesSecret = regexp.MustCompile(`(?i)(^|[?&;:,\s])(pass|passwd|password|passphrase|pwd|secret|token)\s*=`)
)

// bareURL is a URL without the secrets it holds, and whether it held any. Of one that hides a secret its scheme alone
// is left, which keeps the entry's engine.
func bareURL(raw string) (string, bool) {
	if hidesSecret(raw) {
		if scheme, ok := schemeOf(raw); ok {
			return scheme + ":", true
		}
		return "postgres:", true
	}
	bare, err := engine.RedactURL(raw)
	if err != nil {
		return raw, false
	}
	// A URL without one may be written another way, as %C3%A9 for é.
	same := raw
	if _, ok := schemeOf(raw); !ok {
		if withoutSpace(bare) == withoutSpace(raw) {
			return raw, false
		}
	} else if u, err := url.Parse(raw); err == nil {
		if password, has := u.User.Password(); has && password == "" {
			u.User = url.User(u.User.Username())
		}
		same = u.String()
	}
	if bare == same {
		return raw, false
	}
	return bare, true
}

// hidesSecret reports a URL that may hold a secret which can't be told from the rest: one no engine opens.
func hidesSecret(raw string) bool {
	if !strings.Contains(raw, "@") && !namesSecret.MatchString(raw) {
		return false
	}
	if e, _ := engine.OfScheme(raw); e == dbselectv1.Engine_ENGINE_SQLITE {
		return false
	}
	bare, err := engine.RedactURL(raw)
	if err != nil || namesSecret.MatchString(bare) {
		return true
	}
	if _, ok := schemeOf(raw); !ok {
		return !keywordValue.MatchString(raw)
	}
	u, err := url.Parse(raw)
	return err != nil || misplaced(u)
}

// schemeOf is the scheme of a URL an engine opens, in lower case.
func schemeOf(raw string) (string, bool) {
	scheme, _, found := strings.Cut(strings.ToLower(raw), ":")
	_, known := engine.OfScheme(raw)
	return scheme, known || found && (scheme == "http" || scheme == "https")
}

// misplaced reports a URL whose password holds a #, a ?, or a / as it is, which ends the host there: the rest of the
// password is then in what follows.
func misplaced(u *url.URL) bool {
	after := func(part string) bool {
		before, _, found := strings.Cut(part, "@")
		return found && !strings.Contains(before, "=")
	}
	return after(u.RawQuery) || strings.Contains(u.Fragment, "@") || u.User == nil && (after(u.Opaque) || after(u.EscapedPath()))
}

func withoutSpace(s string) string {
	return strings.Join(strings.Fields(s), "")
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
