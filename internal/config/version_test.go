package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestVersion(t *testing.T) {
	tests := map[string]struct {
		file  string
		build string
		// wantErr is a part of Open's refusal; empty opens the file.
		wantErr string
		// want is the version the config holds once opened, and the file names once stamped.
		want string
		// stamped is whether Stamp rewrites the file.
		stamped bool
	}{
		"a later version's file": {
			file:    `{"version": "1.2.0", "aKeyThisBuildLacks": true}`,
			build:   "1.0.0",
			wantErr: "was last used by dbSelect 1.2.0, and this is 1.0.0: run 1.2.0 or later, or move the file away",
		},
		"a release's file, opened by its candidate": {
			file:    `{"version": "1.0.0"}`,
			build:   "1.0.0-rc.1",
			wantErr: "last used by dbSelect 1.0.0",
		},
		"an earlier version's file": {
			file:    `{"version": "0.9.2", "poolSize": 3}`,
			build:   "1.0.0",
			want:    "1.0.0",
			stamped: true,
		},
		"a file without a version": {
			file:    `{"poolSize": 3}`,
			build:   "1.0.0",
			want:    "1.0.0",
			stamped: true,
		},
		"this version's file": {
			file:  `{"version":"1.0.0","poolSize":3}`,
			build: "1.0.0",
			want:  "1.0.0",
		},
		"a build without a version, on a later file": {
			file:  `{"version":"9.0.0","poolSize":3}`,
			build: "",
			want:  "9.0.0",
		},
		"a build without a version, on a file without one": {
			file: `{"poolSize":3}`,
		},
		"not a version": {
			file:    `{"version": "one"}`,
			build:   "1.0.0",
			wantErr: `version "one" is not a dbSelect version`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, tc.file)
			store, err := Open(path, tc.build)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), path) {
					t.Fatalf("error = %v, want one naming the file and %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := store.Config().Version; got != tc.want {
				t.Errorf("the config holds version %q, want %q", got, tc.want)
			}
			if err := store.Stamp(); err != nil {
				t.Fatal(err)
			}
			got := readFile(t, path)
			if !tc.stamped {
				if got != tc.file {
					t.Fatalf("Stamp rewrote the file:\n%s", got)
				}
				return
			}
			if want := "{\n  \"version\": \"" + tc.want + "\",\n  \"poolSize\": 3\n}\n"; got != want {
				t.Fatalf("file:\n%s\nwant:\n%s", got, want)
			}
		})
	}

	t.Run("a file not yet written takes the version at its first save", func(t *testing.T) {
		dir := t.TempDir()
		for _, home := range []string{"XDG_CONFIG_HOME", "HOME", "AppData"} {
			t.Setenv(home, dir)
		}
		t.Setenv(EnvPath, "")
		store, err := Open("", "1.0.0")
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Stamp(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(store.Path()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Stamp wrote a file nothing was saved to: %v", err)
		}
		if _, err := store.Update(func(c *Config) error { c.PoolSize = 3; return nil }); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, store.Path()); !strings.HasPrefix(got, "{\n  \"version\": \"1.0.0\",\n") {
			t.Fatalf("file:\n%s", got)
		}
	})

	t.Run("a save after a later version used the file is refused", func(t *testing.T) {
		path := writeConfig(t, `{"version": "1.0.0"}`)
		store, err := Open(path, "1.0.0")
		if err != nil {
			t.Fatal(err)
		}
		const later = `{"version": "1.1.0", "aKeyThisBuildLacks": true}`
		if err := os.WriteFile(path, []byte(later), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err = store.Update(func(c *Config) error { c.PoolSize = 3; return nil })
		if err == nil || !strings.Contains(err.Error(), "used by dbSelect 1.1.0 since this one started, and this is 1.0.0") || errors.Is(err, ErrInvalid) {
			t.Fatalf("error = %v", err)
		}
		if got := readFile(t, path); got != later {
			t.Fatalf("the later version's file was overwritten:\n%s", got)
		}
	})

	t.Run("an export carries the version and an earlier build refuses it", func(t *testing.T) {
		cfg := Default()
		cfg.Version = "1.2.0"
		data, err := cfg.Export(t.Context(), Export{}, keyring(t))
		if err != nil {
			t.Fatal(err)
		}
		if want := "{\n  \"version\": \"1.2.0\"\n}\n"; string(data) != want {
			t.Fatalf("export:\n%s", data)
		}
		imported, err := ParseImport(data, "1.2.0")
		if err != nil {
			t.Fatal(err)
		}
		if imported.HasSettings() {
			t.Error("the version counts as a setting")
		}
		target := Default()
		if err := imported.ApplySettings(&target); err != nil {
			t.Fatal(err)
		}
		if target.Version != "" {
			t.Errorf("the import set the version: %q", target.Version)
		}
		_, err = ParseImport(data, "1.0.0")
		if err == nil || errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "exported by dbSelect 1.2.0, and this is 1.0.0: import it in 1.2.0 or later") {
			t.Fatalf("error = %v", err)
		}
		if _, err := ParseImport([]byte(`{"version": "one"}`), "1.0.0"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("an export whose version is not one was taken: %v", err)
		}
	})
}
