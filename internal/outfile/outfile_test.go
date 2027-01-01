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

// TestCreateBeside writes beside files that have the names Create would take: none is written over or removed.
func TestCreateBeside(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	write := func(path, text string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	begin := func(path string, overwrite bool) (*os.File, func(bool) error) {
		t.Helper()
		f, finish, err := Create(path, path+".part", overwrite)
		if err != nil {
			t.Fatal(err)
		}
		return f, finish
	}
	t.Run("a link", func(t *testing.T) {
		dir := t.TempDir()
		victim, final := write(filepath.Join(dir, "victim"), "precious"), filepath.Join(dir, "rows.csv")
		if err := os.Symlink(victim, final+".part"); err != nil {
			t.Skip(err)
		}
		f, finish := begin(final, false)
		_, _ = f.WriteString("new")
		if err := finish(true); err != nil || read(victim) != "precious" || read(final) != "new" {
			t.Errorf("finish = %v, the link's file holds %q", err, read(victim))
		}
		if info, err := os.Lstat(final); err != nil || !info.Mode().IsRegular() {
			t.Errorf("the file is %v, %v", info.Mode(), err)
		}
	})
	t.Run("a file, by a writer that stops", func(t *testing.T) {
		final := filepath.Join(t.TempDir(), "rows.csv")
		write(final+".part", "a download")
		_, finish := begin(final, false)
		if err := finish(false); err != nil || read(final+".part") != "a download" {
			t.Errorf("finish = %v, and the file is %q", err, read(final+".part"))
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(final), "*")); len(left) != 1 {
			t.Errorf("%q are left", left)
		}
	})
	t.Run("two writers of one path", func(t *testing.T) {
		final := write(filepath.Join(t.TempDir(), "rows.csv"), "old")
		a, endA := begin(final, true)
		b, endB := begin(final, true)
		for range 3 {
			_, _ = a.WriteString("aaaa")
			_, _ = b.WriteString("b")
		}
		if err := endA(true); err != nil || read(final) != "aaaaaaaaaaaa" {
			t.Errorf("the first ends with %v, and %q", err, read(final))
		}
		if err := endB(true); err != nil || read(final) != "bbb" {
			t.Errorf("the second ends with %v, and %q", err, read(final))
		}
	})
	t.Run("a file another program puts at the path meanwhile", func(t *testing.T) {
		for _, ok := range []bool{true, false} {
			dir := t.TempDir()
			final := filepath.Join(dir, "rows.csv")
			_, finish := begin(final, false)
			if err := os.Rename(write(filepath.Join(dir, "other"), "theirs"), final); err != nil {
				t.Skip(err)
			}
			if err := finish(ok); errors.Is(err, ErrExists) != ok || read(final) != "theirs" {
				t.Errorf("finish(%v) = %v, and the file is %q", ok, err, read(final))
			}
		}
	})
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
