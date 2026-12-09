package hostcmd

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDetect(t *testing.T) {
	info := "[Application]\nname=app.dbselect.dbSelect\nruntime=runtime/org.freedesktop.Platform/x86_64/26.08\n\n[Instance]\ninstance-id=1\n"
	tests := map[string]struct {
		env       map[string]string
		info      string
		sandboxed bool
		appID     string
		tempDir   string
	}{
		"this machine": {
			env:     map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"},
			tempDir: os.TempDir(),
		},
		"a Flatpak by its variable": {
			env:       map[string]string{"FLATPAK_ID": "app.dbselect.dbSelect", "XDG_RUNTIME_DIR": "/run/user/1000"},
			sandboxed: true,
			appID:     "app.dbselect.dbSelect",
			tempDir:   "/run/user/1000/app/app.dbselect.dbSelect",
		},
		"a Flatpak by its info file": {
			env:       map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"},
			info:      info,
			sandboxed: true,
			appID:     "app.dbselect.dbSelect",
			tempDir:   "/run/user/1000/app/app.dbselect.dbSelect",
		},
		"a runtime's sandbox, with no application": {
			env:       map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"},
			info:      "[Runtime]\nname=org.freedesktop.Platform\n",
			sandboxed: true,
			tempDir:   os.TempDir(),
		},
		"a Flatpak with no runtime directory": {
			env:       map[string]string{"FLATPAK_ID": "app.dbselect.dbSelect"},
			sandboxed: true,
			appID:     "app.dbselect.dbSelect",
			tempDir:   os.TempDir(),
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			h := detect(func(k string) string { return tc.env[k] }, func(string) ([]byte, error) {
				if tc.info == "" {
					return nil, fs.ErrNotExist
				}
				return []byte(tc.info), nil
			})
			if h.Sandboxed() != tc.sandboxed || h.AppID != tc.appID || h.TempDir() != tc.tempDir {
				t.Errorf("detect() = sandboxed %v, %q, temp %q; want %v, %q, %q", h.Sandboxed(), h.AppID, h.TempDir(), tc.sandboxed, tc.appID, tc.tempDir)
			}
		})
	}
}

func TestEnvironment(t *testing.T) {
	base := []string{"HOME=/home/me", "PATH=/usr/bin", "PGSERVICE=elsewhere", "PGPASSWORD=inherited", "MYSQL_HOST=elsewhere", "LANG=C.UTF-8"}
	tests := map[string]struct {
		env  Env
		want []string
	}{
		"the host's own": {
			want: base,
		},
		"prefixes dropped": {
			env:  Env{Drop: []string{"PG", "MYSQL_"}},
			want: []string{"HOME=/home/me", "PATH=/usr/bin", "LANG=C.UTF-8"},
		},
		"set after the host's, in its place": {
			env:  Env{Drop: []string{"MYSQL_"}, Set: []string{"PGPASSWORD=given", "LANG=en_US.UTF-8"}},
			want: []string{"HOME=/home/me", "PATH=/usr/bin", "PGSERVICE=elsewhere", "PGPASSWORD=given", "LANG=en_US.UTF-8"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := environment(base, tc.env); !slices.Equal(got, tc.want) {
				t.Errorf("environment() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseFiles(t *testing.T) {
	tests := map[string]struct {
		out     string
		n       int
		want    [][]File
		wantErr string
	}{
		"nothing found": {
			n:    2,
			want: [][]File{nil, nil},
		},
		"a file, a directory, and two matches of a pattern": {
			out: "1\x00/usr/bin/pg_dump\x00/usr/share/postgresql-common/pg_wrapper\x0081ed 12345 1765000000\x00" +
				"2\x00/opt/oracle\x00/opt/oracle\x0041ed 4096 1765000001\x00" +
				"3\x00/usr/lib/postgresql/16/bin/pg_dump\x00/usr/lib/postgresql/16/bin/pg_dump\x0081ed 1 2\x00" +
				"3\x00/usr/lib/postgresql/18/bin/pg_dump\x00/usr/lib/postgresql/18/bin/pg_dump\x00816d 3 4\x00",
			n: 4,
			want: [][]File{
				{{Path: "/usr/bin/pg_dump", Real: "/usr/share/postgresql-common/pg_wrapper", Mode: 0o755, Size: 12345, ModTime: time.Unix(1765000000, 0)}},
				{{Path: "/opt/oracle", Real: "/opt/oracle", Mode: fs.ModeDir | 0o755, Size: 4096, ModTime: time.Unix(1765000001, 0)}},
				{
					{Path: "/usr/lib/postgresql/16/bin/pg_dump", Real: "/usr/lib/postgresql/16/bin/pg_dump", Mode: 0o755, Size: 1, ModTime: time.Unix(2, 0)},
					{Path: "/usr/lib/postgresql/18/bin/pg_dump", Real: "/usr/lib/postgresql/18/bin/pg_dump", Mode: 0o555, Size: 3, ModTime: time.Unix(4, 0)},
				},
				nil,
			},
		},
		"a path with spaces": {
			out:  "1\x00/home/me/My Tools/sqlite3\x00/home/me/My Tools/sqlite3\x0081a4 9 9\x00",
			n:    1,
			want: [][]File{{{Path: "/home/me/My Tools/sqlite3", Real: "/home/me/My Tools/sqlite3", Mode: 0o644, Size: 9, ModTime: time.Unix(9, 0)}}},
		},
		"a file cut short": {
			out:     "1\x00/usr/bin/pg_dump\x00",
			n:       1,
			wantErr: "ends in the middle of a file",
		},
		"a lookup that was not asked": {
			out:     "3\x00/a\x00/a\x0081ed 1 1\x00",
			n:       2,
			wantErr: `names lookup "3" of 2`,
		},
		"a mode that is not hex": {
			out:     "1\x00/a\x00/a\x00regular 1 1\x00",
			n:       1,
			wantErr: `gives "regular 1 1" for /a`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := parseFiles(tc.out, tc.n)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("parseFiles() = %v, want an error containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseFiles() failed: %v", err)
			}
			if !slices.EqualFunc(got, tc.want, func(a, b []File) bool { return slices.Equal(a, b) }) {
				t.Errorf("parseFiles() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLocalFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the files are made with Unix modes and links")
	}
	root := t.TempDir()
	for _, dir := range []string{"16/bin", "18/bin", "empty"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"16/bin/pg_dump", "18/bin/pg_dump"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "pg_dump")
	if err := os.Symlink(filepath.Join(root, "18/bin/pg_dump"), link); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		lookup Lookup
		paths  []string
		reals  []string
		dir    bool
	}{
		"a file by its path": {
			lookup: Lookup{Path: filepath.Join(root, "16/bin/pg_dump")},
			paths:  []string{filepath.Join(root, "16/bin/pg_dump")},
			reals:  []string{filepath.Join(root, "16/bin/pg_dump")},
		},
		"a link, followed": {
			lookup: Lookup{Path: link},
			paths:  []string{link},
			reals:  []string{filepath.Join(root, "18/bin/pg_dump")},
		},
		"a pattern's matches": {
			lookup: Lookup{Path: filepath.Join(root, "*/bin/pg_dump"), Glob: true},
			paths:  []string{filepath.Join(root, "16/bin/pg_dump"), filepath.Join(root, "18/bin/pg_dump")},
			reals:  []string{filepath.Join(root, "16/bin/pg_dump"), filepath.Join(root, "18/bin/pg_dump")},
		},
		"a path is not a pattern": {
			lookup: Lookup{Path: filepath.Join(root, "*/bin/pg_dump")},
		},
		"a directory": {
			lookup: Lookup{Path: filepath.Join(root, "empty")},
			paths:  []string{filepath.Join(root, "empty")},
			reals:  []string{filepath.Join(root, "empty")},
			dir:    true,
		},
		"nothing there": {
			lookup: Lookup{Path: filepath.Join(root, "missing")},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			found, err := Host{}.Files(t.Context(), []Lookup{tc.lookup})
			if err != nil {
				t.Fatal(err)
			}
			var paths, reals []string
			for _, f := range found[0] {
				paths, reals = append(paths, f.Path), append(reals, f.Real)
				if f.Mode.IsDir() != tc.dir {
					t.Errorf("%s's mode is %v.", f.Path, f.Mode)
				}
			}
			if !slices.Equal(paths, tc.paths) || !slices.Equal(reals, tc.reals) {
				t.Errorf("Files() = %q resolved to %q, want %q resolved to %q", paths, reals, tc.paths, tc.reals)
			}
		})
	}
}

func TestLocalCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command is a POSIX shell's")
	}
	t.Setenv("PGSERVICE", "elsewhere")
	t.Setenv("DBSELECT_KEPT", "kept")
	tests := map[string]struct {
		env     Env
		present []string
		absent  []string
	}{
		"the app's environment as it is": {
			present: []string{"PGSERVICE=elsewhere", "DBSELECT_KEPT=kept"},
		},
		"dropped and set": {
			env:     Env{Drop: []string{"PG"}, Set: []string{"PGPASSWORD=given"}},
			present: []string{"PGPASSWORD=given", "DBSELECT_KEPT=kept"},
			absent:  []string{"PGSERVICE="},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cmd, err := Host{}.Command(t.Context(), "env", nil, tc.env)
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatal(err)
			}
			env := strings.Split(string(out), "\n")
			for _, kv := range tc.present {
				if !slices.Contains(env, kv) {
					t.Errorf("The program lacks %s.", kv)
				}
			}
			for _, prefix := range tc.absent {
				if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, prefix) }) {
					t.Errorf("The program has %s.", prefix)
				}
			}
		})
	}
}

func TestFileMode(t *testing.T) {
	tests := map[string]struct {
		raw  uint64
		want fs.FileMode
	}{
		"a program":               {raw: 0o100755, want: 0o755},
		"a file":                  {raw: 0o100644, want: 0o644},
		"a directory":             {raw: 0o040755, want: fs.ModeDir | 0o755},
		"a character device":      {raw: 0o020666, want: fs.ModeIrregular | 0o666},
		"setuid is no permission": {raw: 0o104755, want: 0o755},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := fileMode(tc.raw); got != tc.want {
				t.Errorf("fileMode(%o) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestSpawn(t *testing.T) {
	hostEnviron.mu.Lock()
	saved := hostEnviron.env
	hostEnviron.env = []string{"HOME=/home/me", "PATH=/usr/bin", "PGSERVICE=elsewhere"}
	hostEnviron.mu.Unlock()
	t.Cleanup(func() {
		hostEnviron.mu.Lock()
		hostEnviron.env = saved
		hostEnviron.mu.Unlock()
	})
	h := Host{AppID: "app.dbselect.dbSelect", sandboxed: true, runtimeDir: "/run/user/1000", home: "/home/me"}
	tests := map[string]struct {
		env  Env
		args []string
		want []byte
	}{
		"the host session's environment": {
			args: []string{"flatpak-spawn", "--host", "--watch-bus", "--directory=/home/me", "--", "/bin/sh", "-c", supervise, "sh", "/usr/bin/pg_dump", "--format=custom"},
		},
		"an environment of its own, by a pipe": {
			env:  Env{Drop: []string{"PG"}, Set: []string{"PGPASSWORD=hunter2"}},
			args: []string{"flatpak-spawn", "--host", "--watch-bus", "--directory=/home/me", "--clear-env", "--env-fd=3", "--", "/bin/sh", "-c", supervise, "sh", "/usr/bin/pg_dump", "--format=custom"},
			want: []byte("HOME=/home/me\x00PATH=/usr/bin\x00PGPASSWORD=hunter2\x00"),
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cmd, err := h.spawn(t.Context(), "/usr/bin/pg_dump", []string{"--format=custom"}, tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(cmd.Args, tc.args) || !bytes.Equal(cmd.env, tc.want) {
				t.Errorf("spawn() = %q with %q, want %q with %q", cmd.Args, cmd.env, tc.args, tc.want)
			}
		})
	}
}
