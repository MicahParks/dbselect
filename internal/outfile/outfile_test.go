package outfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCreate(t *testing.T) {
	tests := map[string]struct {
		existing  string
		overwrite bool
		folder    string
		ok        bool
		// want is the file's content after, or empty for no file; err the error Create gives.
		want string
		err  error
	}{
		"a writer that ends well is renamed into place": {ok: true, want: "new"},
		"a writer that stops leaves no file":            {},
		"a file there is never replaced":                {existing: "old", ok: true, want: "old", err: ErrExists},
		"the save dialog's overwrite replaces it":       {existing: "old", overwrite: true, ok: true, want: "new"},
		"an overwrite that stops keeps the file there":  {existing: "old", overwrite: true, want: "old"},
		"a folder that is not there is refused":         {folder: "nowhere", ok: true, err: ErrPath},
		"a folder that is not there, with an overwrite": {folder: "nowhere", overwrite: true, ok: true, err: ErrPath},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			final := filepath.Join(dir, tt.folder, "rows.csv")
			part := final + ".part"
			if tt.existing != "" {
				if err := os.WriteFile(final, []byte(tt.existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			file, finish, err := Create(final, part, tt.overwrite)
			if !errors.Is(err, tt.err) {
				t.Fatalf("Create = %v, want %v", err, tt.err)
			}
			if err == nil {
				if _, err := file.WriteString("new"); err != nil {
					t.Fatal(err)
				}
				if err := finish(tt.ok); err != nil {
					t.Fatalf("finish = %v", err)
				}
				if err := finish(!tt.ok); err != nil {
					t.Fatalf("a second finish = %v", err)
				}
			}
			got, readErr := os.ReadFile(final)
			if tt.want == "" && !errors.Is(readErr, os.ErrNotExist) || tt.want != "" && string(got) != tt.want {
				t.Errorf("the file holds %q (%v), want %q", got, readErr, tt.want)
			}
			if _, err := os.Stat(part); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the part file is left behind: %v", err)
			}
		})
	}
}

func TestFullPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	full := filepath.Join(home, "rows.csv")
	tests := map[string]struct {
		path string
		want string
		err  error
	}{
		"a full path":            {path: full, want: full},
		"a full path is cleaned": {path: filepath.Join(filepath.Dir(full), "x", "..", "rows.csv"), want: full},
		"a path in the home":     {path: "~/rows.csv", want: full},
		"a relative path":        {path: "rows.csv", err: ErrPath},
		"no path":                {err: ErrPath},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := FullPath(tt.path)
			if got != tt.want || !errors.Is(err, tt.err) {
				t.Errorf("FullPath(%q) = %q, %v; want %q, %v", tt.path, got, err, tt.want, tt.err)
			}
		})
	}
}
