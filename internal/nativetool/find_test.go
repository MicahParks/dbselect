//go:build !windows

package nativetool

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// fakeTool writes a program at dir/name that prints banner, as a tool prints its version.
func fakeTool(t *testing.T, dir, name, banner string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\nprintf '%s\\n' '" + strings.ReplaceAll(banner, "'", `'\''`) + "'\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	onPath := filepath.Join(root, "bin")
	pg16 := filepath.Join(root, "usr", "lib", "postgresql", "16", "bin")
	pg18 := filepath.Join(root, "usr", "lib", "postgresql", "18", "bin")
	fakeTool(t, onPath, "pg_dump", "pg_dump (PostgreSQL) 17.2")
	fakeTool(t, pg16, "pg_dump", "pg_dump (PostgreSQL) 16.9 (Debian 16.9-1)")
	fakeTool(t, pg18, "pg_dump", "pg_dump (PostgreSQL) 18.4 (Debian 18.4-1.pgdg13+1)")
	// A link on PATH to a copy in the usual directories is that copy once.
	if err := os.Symlink(filepath.Join(pg18, "pg_dump"), filepath.Join(root, "bin", "pg_dump18")); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(root, "linked")
	if err := os.MkdirAll(linked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(pg16, "pg_dump"), filepath.Join(linked, "pg_dump")); err != nil {
		t.Fatal(err)
	}
	notExecutable := filepath.Join(root, "plain")
	fakeTool(t, notExecutable, "pg_dump", "pg_dump (PostgreSQL) 99.0")
	if err := os.Chmod(filepath.Join(notExecutable, "pg_dump"), 0o644); err != nil {
		t.Fatal(err)
	}
	override := fakeTool(t, filepath.Join(root, "opt"), "my_pg_dump", "pg_dump (PostgreSQL) 15.1")
	dirs := []string{filepath.Join(root, "usr", "lib", "postgresql", "*", "bin")}

	tests := map[string]struct {
		locator  Locator
		name     string
		want     []string
		versions []string
		problem  string
	}{
		"PATH and the usual directories, the newest first": {
			locator:  Locator{Path: onPath + string(os.PathListSeparator) + notExecutable, Dirs: dirs},
			name:     "pg_dump",
			want:     []string{filepath.Join(pg18, "pg_dump"), filepath.Join(onPath, "pg_dump"), filepath.Join(pg16, "pg_dump")},
			versions: []string{"18.4", "17.2", "16.9"},
		},
		"a link to a copy found already is not found again": {
			locator:  Locator{Path: linked, Dirs: dirs},
			name:     "pg_dump",
			want:     []string{filepath.Join(pg18, "pg_dump"), filepath.Join(linked, "pg_dump")},
			versions: []string{"18.4", "16.9"},
		},
		"nothing where nothing is": {
			locator: Locator{Path: filepath.Join(root, "empty"), Dirs: []string{filepath.Join(root, "nowhere", "*")}},
			name:    "pg_dump",
		},
		"an override is the one copy": {
			locator:  Locator{Path: onPath, Dirs: dirs, Overrides: map[string]string{"pg_dump": override}},
			name:     "pg_dump",
			want:     []string{override},
			versions: []string{"15.1"},
		},
		"an override that is not there says so": {
			locator: Locator{Path: onPath, Overrides: map[string]string{"pg_dump": filepath.Join(root, "missing")}},
			name:    "pg_dump",
			want:    []string{filepath.Join(root, "missing")},
			problem: "pg_dump's path in Settings, under Database tools, " + filepath.Join(root, "missing") + ", was not found",
		},
		"an override that is not a full path says so": {
			locator: Locator{Overrides: map[string]string{"pg_dump": "pg_dump"}},
			name:    "pg_dump",
			want:    []string{"pg_dump"},
			problem: "pg_dump's path in Settings, under Database tools, pg_dump, is not a full path",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			found, err := tc.locator.Find(t.Context(), tc.name)
			if err != nil {
				t.Fatalf("Find failed: %v", err)
			}
			var paths, versions []string
			for _, f := range found {
				paths = append(paths, f.Path)
				if f.Version != "" {
					versions = append(versions, f.Version)
				}
				if f.Problem != tc.problem {
					t.Errorf("Problem = %q, want %q.", f.Problem, tc.problem)
				}
				if f.Overridden != (tc.locator.Overrides != nil) {
					t.Errorf("Overridden = %v for %s.", f.Overridden, f.Path)
				}
			}
			if !slices.Equal(paths, tc.want) {
				t.Errorf("Found %q, want %q.", paths, tc.want)
			}
			if !slices.Equal(versions, tc.versions) {
				t.Errorf("Versions %q, want %q.", versions, tc.versions)
			}
		})
	}
}

func TestPick(t *testing.T) {
	root := t.TempDir()
	pg16 := filepath.Join(root, "pg16")
	fakeTool(t, pg16, "pg_dump", "pg_dump (PostgreSQL) 16.9")
	pg18 := filepath.Join(root, "pg18")
	fakeTool(t, pg18, "pg_dump", "pg_dump (PostgreSQL) 18.4")
	mysql := filepath.Join(root, "mysql")
	fakeTool(t, mysql, "mysqldump", "mysqldump  Ver 8.4.13 for Linux on x86_64 (MySQL Community Server - GPL)")
	mysql57 := filepath.Join(root, "mysql57")
	fakeTool(t, mysql57, "mysqldump", "mysqldump  Ver 10.13 Distrib 5.7.44, for Linux (x86_64)")
	maria := filepath.Join(root, "maria")
	fakeTool(t, maria, "mariadb-dump", "mariadb-dump from 11.8.9-MariaDB, client 10.20 for debian-linux-gnu (x86_64)")
	maria106 := filepath.Join(root, "maria106")
	fakeTool(t, maria106, "mysqldump", "mysqldump  Ver 10.19 Distrib 10.6.28-MariaDB, for debian-linux-gnu (x86_64)")
	gbak := filepath.Join(root, "gbak")
	fakeTool(t, gbak, "gbak", "gbak:gbak version LI-V5.0.4.1812 Firebird 5.0")
	restore16, restore18, psql17 := filepath.Join(root, "restore16"), filepath.Join(root, "restore18"), filepath.Join(root, "psql17")
	fakeTool(t, restore16, "pg_restore", "pg_restore (PostgreSQL) 16.9")
	fakeTool(t, restore18, "pg_restore", "pg_restore (PostgreSQL) 18.4")
	fakeTool(t, psql17, "psql", "psql (PostgreSQL) 17.10")
	path := func(dirs ...string) Locator { return Locator{Path: strings.Join(dirs, string(os.PathListSeparator))} }

	tests := map[string]struct {
		locator Locator
		tool    string
		engine  dbselectv1.Engine
		server  string
		want    string
		version string
		warning string
		problem string
	}{
		"a restore takes the copy of its server's own major": {
			locator: path(restore18, restore16),
			tool:    "pg_restore",
			engine:  dbselectv1.Engine_ENGINE_POSTGRESQL,
			server:  "16.16 (Debian 16.16-1.pgdg13+1)",
			want:    filepath.Join(restore16, "pg_restore"),
			version: "16.9",
		},
		"a restore takes the newest where none is its server's": {
			locator: path(restore16, restore18),
			tool:    "pg_restore",
			engine:  dbselectv1.Engine_ENGINE_POSTGRESQL,
			server:  "15.20",
			want:    filepath.Join(restore18, "pg_restore"),
			version: "18.4",
			warning: "pg_restore 18.4 sets transaction_timeout, which a PostgreSQL 15 server refuses: with All or nothing on, the restore fails there",
		},
		"psql 17 into a server before 17 says so": {
			locator: path(psql17),
			tool:    "psql",
			engine:  dbselectv1.Engine_ENGINE_POSTGRESQL,
			server:  "14.25",
			want:    filepath.Join(psql17, "psql"),
			version: "17.10",
			warning: "psql 17.10 sets transaction_timeout, which a PostgreSQL 14 server refuses",
		},
		"a restore into a server of 17 or later takes the newest, with nothing to say": {
			locator: path(restore16, restore18),
			tool:    "pg_restore",
			engine:  dbselectv1.Engine_ENGINE_POSTGRESQL,
			server:  "17.6",
			want:    filepath.Join(restore18, "pg_restore"),
			version: "18.4",
		},
		"a dump takes the newest, not its server's own": {
			locator: path(pg16, pg18),
			tool:    "pg_dump",
			engine:  dbselectv1.Engine_ENGINE_POSTGRESQL,
			server:  "16.16",
			want:    filepath.Join(pg18, "pg_dump"),
			version: "18.4",
		},
		"the newest that fits": {
			locator: path(pg16, pg18),
			tool:    "pg_dump",
			engine:  dbselectv1.Engine_ENGINE_POSTGRESQL,
			server:  "17.6 (Debian 17.6-1)",
			want:    filepath.Join(pg18, "pg_dump"),
			version: "18.4",
		},
		"an older pg_dump than its server does not fit": {
			locator: path(pg16),
			tool:    "pg_dump",
			engine:  dbselectv1.Engine_ENGINE_POSTGRESQL,
			server:  "18.4 (Debian 18.4-1.pgdg13+1)",
			problem: "pg_dump 16.9 can't dump a PostgreSQL 18.4 server: install version 18 or later of PostgreSQL's client tools",
		},
		"not installed": {
			locator: path(filepath.Join(root, "empty")),
			tool:    "pg_dump",
			engine:  dbselectv1.Engine_ENGINE_POSTGRESQL,
			server:  "18.4",
			problem: "pg_dump isn't installed: install PostgreSQL's client tools",
		},
		"MySQL's mysqldump for MySQL": {
			locator: path(maria106, mysql),
			tool:    "mysqldump",
			engine:  dbselectv1.Engine_ENGINE_MYSQL,
			server:  "8.0.40",
			want:    filepath.Join(mysql, "mysqldump"),
			version: "8.4.13",
		},
		"MySQL 5.7's mysqldump for MySQL 8": {
			locator: path(mysql57),
			tool:    "mysqldump",
			engine:  dbselectv1.Engine_ENGINE_MYSQL,
			server:  "8.4.7",
			problem: "mysqldump 5.7.44 can't dump a MySQL 8.4.7 server",
		},
		"MariaDB's mysqldump is no MySQL's": {
			locator: path(maria106),
			tool:    "mysqldump",
			engine:  dbselectv1.Engine_ENGINE_MYSQL,
			server:  "8.4.7",
			problem: "mysqldump at " + filepath.Join(maria106, "mysqldump") + " is MariaDB's, which MySQL's server does not take",
		},
		"mariadb-dump for MariaDB": {
			locator: path(mysql, maria),
			tool:    "mariadb-dump",
			engine:  dbselectv1.Engine_ENGINE_MARIADB,
			server:  "11.8.9",
			want:    filepath.Join(maria, "mariadb-dump"),
			version: "11.8.9",
		},
		"MariaDB's mysqldump in mariadb-dump's place": {
			locator: path(mysql, maria106),
			tool:    "mariadb-dump",
			engine:  dbselectv1.Engine_ENGINE_MARIADB,
			server:  "10.6.28",
			want:    filepath.Join(maria106, "mysqldump"),
			version: "10.6.28",
		},
		"MySQL's mysqldump is no MariaDB's": {
			locator: path(mysql),
			tool:    "mariadb-dump",
			engine:  dbselectv1.Engine_ENGINE_MARIADB,
			server:  "11.8.9",
			problem: "mysqldump at " + filepath.Join(mysql, "mysqldump") + " is MySQL's, which MariaDB's server does not take",
		},
		"gbak older than its server": {
			locator: path(gbak),
			tool:    "gbak",
			engine:  dbselectv1.Engine_ENGINE_FIREBIRD,
			server:  "6.0.0",
			problem: "gbak 5.0.4.1812 can't back up a Firebird 6.0.0 server",
		},
		"a tool dbSelect does not run": {
			locator: path(pg18),
			tool:    "rm",
			problem: "rm is not a tool dbSelect runs",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			found, err := tc.locator.Pick(t.Context(), tc.tool, tc.engine, tc.server)
			if tc.problem != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tc.problem) {
					t.Fatalf("Pick = %v, want a problem starting %q.", err, tc.problem)
				}
				if missing, ok := errors.AsType[*Missing](err); tc.tool != "rm" && (!ok || missing.Tool != tc.tool) {
					t.Errorf("Pick's error is not a *Missing for %s: %#v", tc.tool, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Failed to pick %s: %v", tc.tool, err)
			}
			if found.Path != tc.want || found.Version != tc.version {
				t.Errorf("Picked %s %s, want %s %s.", found.Path, found.Version, tc.want, tc.version)
			}
			if !strings.HasPrefix(found.Warning, tc.warning) || tc.warning == "" && found.Warning != "" {
				t.Errorf("Warning = %q, want one starting %q.", found.Warning, tc.warning)
			}
		})
	}
}

func TestParseVersion(t *testing.T) {
	tests := map[string]struct {
		out  string
		want string
	}{
		"pg_dump":           {out: "pg_dump (PostgreSQL) 18.4 (Debian 18.4-1.pgdg13+1)\n", want: "18.4"},
		"mysqldump":         {out: "mysqldump  Ver 8.4.13 for Linux on x86_64 (MySQL Community Server - GPL)\n", want: "8.4.13"},
		"mariadb-dump":      {out: "mariadb-dump from 11.8.9-MariaDB, client 10.20 for debian-linux-gnu (x86_64)\n", want: "11.8.9"},
		"MariaDB mysqldump": {out: "mysqldump  Ver 10.19 Distrib 10.6.28-MariaDB, for debian-linux-gnu (x86_64)\n", want: "10.6.28"},
		"mongodump":         {out: "mongodump version: 100.20.1\ngit version: 99fd6bc7\n", want: "100.20.1"},
		"sqlite3":           {out: "3.53.4 2026-07-24 19:02:57 bf7c7f30 (64-bit)\n", want: "3.53.4"},
		"sqlpackage":        {out: "170.4.83.3\n", want: "170.4.83.3"},
		"expdp":             {out: "\nExport: Release 23.26.4.0.0 - Production on Sun Nov 29 18:48:57 2026\nVersion 23.26.4.0.0\n", want: "23.26.4.0.0"},
		"gbak":              {out: "gbak:gbak version LI-V5.0.4.1812 Firebird 5.0\ngbak: ERROR:requires both input and output filenames\n", want: "5.0.4.1812"},
		"nothing":           {out: "usage: tool\n", want: ""},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := parseVersion(tc.out).version; got != tc.want {
				t.Errorf("parseVersion = %q, want %q.", got, tc.want)
			}
		})
	}
}

func TestUsualDirs(t *testing.T) {
	env := map[string]string{"HOME": "/home/me", "ProgramFiles": `C:\Program Files`, "USERPROFILE": `C:\Users\me`}
	tests := map[string]struct {
		goos string
		want []string
	}{
		"macOS": {goos: "darwin", want: []string{
			"/opt/homebrew/opt/libpq/bin",
			"/opt/homebrew/opt/postgresql@*/bin",
			"/usr/local/opt/libpq/bin",
			"/Applications/Postgres.app/Contents/Versions/*/bin",
			"/usr/local/mysql/bin",
			"/home/me/.dotnet/tools",
		}},
		"Linux": {goos: "linux", want: []string{"/usr/lib/postgresql/*/bin", "/usr/pgsql-*/bin", "/opt/firebird/bin"}},
		"Windows": {goos: "windows", want: []string{
			filepath.Join(`C:\Program Files`, "PostgreSQL", "*", "bin"),
			filepath.Join(`C:\Program Files`, "MySQL", "MySQL Server *", "bin"),
			filepath.Join(`C:\Program Files`, "MongoDB", "Tools", "*", "bin"),
			filepath.Join(`C:\Users\me`, ".dotnet", "tools"),
		}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			dirs := usualDirs(tc.goos, func(k string) string { return env[k] })
			for _, want := range tc.want {
				if !slices.Contains(dirs, want) {
					t.Errorf("usualDirs(%s) lacks %s.", tc.goos, want)
				}
			}
		})
	}
}

func TestCatalog(t *testing.T) {
	for _, name := range Names() {
		if !Known(name) {
			t.Errorf("%s is listed and not known.", name)
		}
	}
	for name, alt := range alternates {
		if !Known(name) || !Known(alt) {
			t.Errorf("The alternate %s for %s is not a known tool.", alt, name)
		}
	}
}
