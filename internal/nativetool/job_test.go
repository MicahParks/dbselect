//go:build !windows

package nativetool

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// planner plans every run on one invocation, the request's path where the tool writes the file itself.
type planner struct {
	inv    engine.Invocation
	itself bool
}

func (p planner) PlanDump(_ engine.ToolTarget, d *dbselectv1.DumpDatabaseRequest) (engine.Invocation, error) {
	inv := p.inv
	if p.itself {
		inv.Args = []string{d.GetPath()}
	}
	return inv, nil
}

func (p planner) PlanRestore(_ engine.ToolTarget, r *dbselectv1.RestoreDatabaseRequest) (engine.Invocation, error) {
	inv := p.inv
	inv.Args = []string{r.GetFormat()}
	return inv, nil
}

func (planner) ToolNames() []string { return []string{"sqlite3"} }

func jobOf(t *testing.T, body string, p planner) Job {
	t.Helper()
	p.inv.Tool = "sqlite3"
	return Job{
		Info:  engine.Info{Engine: dbselectv1.Engine_ENGINE_SQLITE},
		Tools: p,
		Traits: engine.Traits{Name: "SQLite", Dump: dbselectv1.DumpTraits_builder{
			Formats: []*dbselectv1.DumpFormat{
				dbselectv1.DumpFormat_builder{Id: proto.String("custom"), Label: proto.String("Custom"), Extension: proto.String(".dump")}.Build(),
				dbselectv1.DumpFormat_builder{Id: proto.String("plain"), Label: proto.String("Plain"), Extension: proto.String(".sql")}.Build(),
			},
			Switches: []*dbselectv1.DumpSwitch{dbselectv1.DumpSwitch_builder{Id: proto.String("clean"), Restore: proto.Bool(true)}.Build()},
		}.Build()},
		Locator: Locator{Overrides: map[string]string{"sqlite3": script(t, `if [ "$1" = --version ]; then echo 3.53.4; exit 0; fi
`+body)}},
		L: slog.New(slog.DiscardHandler),
	}
}

func TestJobDump(t *testing.T) {
	tests := map[string]struct {
		body      string
		planner   planner
		existing  string
		overwrite bool
		// open is whether the path is the open database's own file.
		open   bool
		path   func(dir string) string
		cancel bool
		// want is the file's content after, or empty for no file; err the error.
		want string
		err  func(error) bool
	}{
		"the dump is renamed into place": {
			body: `printf 'dump'`, planner: planner{inv: engine.Invocation{Stdout: true}}, want: "dump",
		},
		"a tool that writes the file itself, its extension kept": {
			body:    `case "$1" in *.part.dump) printf 'itself' > "$1" ;; *) exit 9 ;; esac`,
			planner: planner{itself: true},
			want:    "itself",
		},
		"a failed dump leaves no file": {
			body: `printf 'half'; exit 2`, planner: planner{inv: engine.Invocation{Stdout: true}},
			err: func(err error) bool { e, ok := errors.AsType[*ExitError](err); return ok && e.Code == 2 },
		},
		"a cancelled dump leaves no file": {
			body: `printf 'half'; sleep 30`, planner: planner{inv: engine.Invocation{Stdout: true}}, cancel: true,
			err: func(err error) bool { return errors.Is(err, context.Canceled) },
		},
		"a file there is never overwritten": {
			body: `printf 'new'`, planner: planner{inv: engine.Invocation{Stdout: true}}, existing: "old", want: "old",
			err: func(err error) bool { return errors.Is(err, ErrExists) },
		},
		"the save dialog's overwrite replaces it": {
			body: `printf 'new'`, planner: planner{inv: engine.Invocation{Stdout: true}}, existing: "old", overwrite: true, want: "new",
		},
		"nor the database it dumps, whatever the save dialog says": {
			body: `printf 'new'`, planner: planner{inv: engine.Invocation{Stdout: true}}, existing: "old", overwrite: true, open: true, want: "old",
			err: func(err error) bool { return errors.Is(err, ErrInvalid) },
		},
		"a relative path is refused": {
			body: `printf 'x'`, planner: planner{inv: engine.Invocation{Stdout: true}}, path: func(string) string { return "dump.dump" },
			err: func(err error) bool { return errors.Is(err, ErrInvalid) },
		},
		"a folder that is not there is refused": {
			body: `printf 'x'`, planner: planner{inv: engine.Invocation{Stdout: true}}, path: func(dir string) string { return filepath.Join(dir, "nowhere", "x.dump") },
			err: func(err error) bool { return errors.Is(err, ErrInvalid) },
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "shop.dump")
			if tc.path != nil {
				path = tc.path(dir)
			}
			if tc.existing != "" {
				if err := os.WriteFile(path, []byte(tc.existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			job := jobOf(t, tc.body, tc.planner)
			if tc.open {
				job.Info.File = path
			}
			events := func(e *dbselectv1.ToolRunEvent) {
				if tc.cancel && e.HasCommand() {
					time.AfterFunc(200*time.Millisecond, cancel)
				}
			}
			done, err := job.Dump(ctx, dbselectv1.DumpDatabaseRequest_builder{Path: &path, Overwrite: &tc.overwrite}.Build(), events)
			if tc.err != nil {
				if !tc.err(err) {
					t.Fatalf("Dump = %v, not the error the case wants.", err)
				}
			} else if err != nil || done.File != path {
				t.Fatalf("Dump = %+v, %v.", done, err)
			}
			got, readErr := os.ReadFile(path)
			if tc.want == "" && !errors.Is(readErr, os.ErrNotExist) || tc.want != "" && string(got) != tc.want {
				t.Errorf("The file holds %q (%v), want %q.", got, readErr, tc.want)
			}
			if info, err := os.Stat(path); err == nil && tc.existing == "" && info.Mode().Perm() != 0o600 {
				t.Errorf("The dump is %v, want 0600.", info.Mode().Perm())
			}
			if parts, _ := filepath.Glob(filepath.Join(dir, "*.part*")); len(parts) > 0 {
				t.Errorf("The dump left %v.", parts)
			}
		})
	}
}

func TestJobDumpRefusals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shop.dump")
	tests := map[string]struct {
		req  *dbselectv1.DumpDatabaseRequest
		want string
	}{
		"a format the engine lacks":   {req: dbselectv1.DumpDatabaseRequest_builder{Path: &path, Format: proto.String("tar")}.Build(), want: `the format "tar"`},
		"a switch of a restore":       {req: dbselectv1.DumpDatabaseRequest_builder{Path: &path, Switches: []string{"clean"}}.Build(), want: `the switch "clean"`},
		"a schema, which it does not": {req: dbselectv1.DumpDatabaseRequest_builder{Path: &path, Schemas: []string{"main"}}.Build(), want: "whole database alone"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := jobOf(t, "exit 0", planner{}).Dump(t.Context(), tc.req, func(*dbselectv1.ToolRunEvent) {})
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Dump = %v, want an invalid request naming %q.", err, tc.want)
			}
		})
	}
}

func TestJobRestore(t *testing.T) {
	dir := t.TempDir()
	custom, plain := filepath.Join(dir, "a.dump"), filepath.Join(dir, "a.sql")
	if err := os.WriteFile(custom, []byte("PGDMP\x01\x0e"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plain, []byte("CREATE TABLE t (x int);\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		path     string
		readOnly bool
		target   string
		// newDatabase is an engine whose restore makes a new database, at the target.
		newDatabase bool
		format      string
		err         func(error) bool
	}{
		"a new database at its target": {path: plain, newDatabase: true, target: "/data/copy.fdb", format: "plain"},
		"a new database needs its target": {
			path: plain, newDatabase: true, target: " ",
			err: func(err error) bool {
				return errors.Is(err, ErrInvalid) && strings.Contains(err.Error(), "new database")
			},
		},
		"the open database takes no target": {
			path: plain, target: "/data/copy.fdb",
			err: func(err error) bool {
				return errors.Is(err, ErrInvalid) && strings.Contains(err.Error(), "takes no other")
			},
		},
		"a custom archive is told by its first bytes": {path: custom, format: "custom"},
		"plain SQL is the format without them":        {path: plain, format: "plain"},
		"a read-only session is refused": {
			path: plain, readOnly: true,
			err: func(err error) bool {
				var r *Refused
				return errors.As(err, &r) && strings.Contains(r.Reason, "read-only")
			},
		},
		"a file that is not there": {
			path: filepath.Join(dir, "gone.sql"),
			err:  func(err error) bool { return errors.Is(err, ErrInvalid) },
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			job := jobOf(t, `printf '%s\n' "$1" >&2; cat > /dev/null`, planner{inv: engine.Invocation{Stdin: true}})
			job.Info.ReadOnly = tc.readOnly
			job.Traits.Dump.SetRestoreNewDatabase(tc.newDatabase)
			var lines []string
			_, err := job.Restore(t.Context(), dbselectv1.RestoreDatabaseRequest_builder{Path: &tc.path, TargetDatabase: &tc.target}.Build(), func(e *dbselectv1.ToolRunEvent) {
				if e.HasOutput() {
					lines = append(lines, e.GetOutput())
				}
			})
			if tc.err != nil {
				if !tc.err(err) {
					t.Fatalf("Restore = %v, not the error the case wants.", err)
				}
				return
			}
			if err != nil || len(lines) != 1 || lines[0] != tc.format {
				t.Errorf("Restore = %v, planned as %q, want %s.", err, lines, tc.format)
			}
		})
	}
}

func TestBaseName(t *testing.T) {
	tests := map[string]struct {
		name string
		ok   bool
	}{
		"a name":          {name: "shop-2026-11-29", ok: true},
		"a name with dot": {name: "shop.sql", ok: true},
		"empty":           {name: " "},
		"a folder":        {name: "dumps/shop"},
		"a Windows path":  {name: `C:\shop`},
		"up":              {name: ".."},
		"up and over":     {name: "..shop"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if err := BaseName(tc.name); (err == nil) != tc.ok {
				t.Errorf("BaseName(%q) = %v.", tc.name, err)
			}
		})
	}
}
