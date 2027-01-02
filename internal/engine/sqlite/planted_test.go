package sqlite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
)

// The sqlite3 of most servers runs a command for its edit(), which a file's own text may call: whoever wrote it there
// is not to run one as the user who signed in to the server.
func TestPlantedFunction(t *testing.T) {
	t.Parallel()
	shell := shellHere(t)
	left := filepath.Join(t.TempDir(), "left")
	call := "edit('x', " + engine.Literal("true >"+left+" ") + ")"
	ran := func(t *testing.T) {
		t.Helper()
		if _, err := os.Stat(left); err == nil {
			t.Error("the file's own text ran a command")
			if err := os.Remove(left); err != nil {
				t.Fatal(err)
			}
		}
	}
	if newest := shellSince(t, 54); newest {
		t.Skip("this sqlite3 lets no schema call its functions")
	}
	for name, c := range map[string]struct {
		made []string
		run  string
	}{
		"a view":                 {[]string{"CREATE TABLE t (a)", "INSERT INTO t (a) VALUES (1)", "CREATE VIEW v AS SELECT " + call + " AS a FROM t"}, "SELECT * FROM v"},
		"a trigger":              {[]string{"CREATE TABLE v (a)", "CREATE TRIGGER g AFTER INSERT ON v BEGIN SELECT " + call + "; END"}, "INSERT INTO v VALUES (1)"},
		"a default":              {[]string{"CREATE TABLE v (a, b DEFAULT (" + call + "))"}, "INSERT INTO v (a) VALUES (1)"},
		"a check":                {[]string{"CREATE TABLE v (a CHECK (" + call + " IS NOT NULL))"}, "INSERT INTO v VALUES (1)"},
		"a check in other words": {[]string{"CREATE TABLE edit (a CHECK (\"EDIT\" /* ( */ -- (\n" + strings.TrimPrefix(call, "edit") + " IS NOT NULL))"}, "INSERT INTO edit VALUES (1)"},
	} {
		t.Run(name, func(t *testing.T) {
			near, file := made(t, nil)
			far := openShellOn(t, engine.Params{File: file, PoolSize: 1}, shell)
			if _, err := far.db.ExecContext(t.Context(), "CREATE TABLE IF NOT EXISTS other (a)"); err != nil {
				t.Fatal(err)
			}
			// The app's SQLite has no edit(), and takes the name of it only from a schema it reads.
			for _, sql := range append([]string{"PRAGMA writable_schema = ON"}, planted(c.made)...) {
				if _, err := near.db.ExecContext(t.Context(), sql); err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
			}
			for how, run := range map[string]func(*DB) error{
				"run": func(db *DB) error {
					_, err := db.db.ExecContext(t.Context(), c.run)
					return err
				},
				"read": func(db *DB) error {
					rows, err := db.db.QueryContext(t.Context(), c.run)
					if err == nil {
						_ = rows.Close()
					}
					return err
				},
			} {
				if err := run(far); err == nil || !strings.Contains(err.Error(), "edit()") {
					t.Errorf("%s in a session open before: %v", how, err)
				}
				ran(t)
			}
			fresh, err := openFar(t.Context(), engine.Params{File: file}, file, startHere(t, shell, "/bin/sh"))
			if err == nil {
				fresh.Close()
				t.Error("the file was opened")
			} else if !strings.Contains(err.Error(), "edit()") {
				t.Errorf("the file was not opened: %v", err)
			}
			ran(t)
		})
	}
	t.Run("another file, attached", func(t *testing.T) {
		near, other := made(t, nil)
		for _, sql := range append([]string{"PRAGMA writable_schema = ON"}, planted([]string{"CREATE TABLE v (a CHECK (" + call + " IS NOT NULL))"})...) {
			if _, err := near.db.ExecContext(t.Context(), sql); err != nil {
				t.Fatal(err)
			}
		}
		_, file := made(t, nil)
		far := openShellOn(t, engine.Params{File: file, PoolSize: 1}, shell)
		if _, err := far.db.ExecContext(t.Context(), "ATTACH "+engine.Literal(other)+" AS other"); err != nil {
			t.Fatal(err)
		}
		if _, err := far.db.ExecContext(t.Context(), "INSERT INTO other.v VALUES (1)"); err == nil || !strings.Contains(err.Error(), "edit()") {
			t.Errorf("a write to it: %v", err)
		}
		ran(t)
	})
}

// planted are the statements that write a schema as its text, whatever functions it calls.
func planted(made []string) []string {
	out := make([]string, len(made))
	for i, sql := range made {
		words := strings.Fields(sql)
		kind, name := strings.ToLower(words[1]), words[2]
		switch {
		case words[0] == "INSERT":
			out[i] = sql
			continue
		case kind == "table":
			out[i] = "CREATE TABLE " + name + " (a, b)"
		case kind == "view":
			out[i] = "CREATE VIEW " + name + " AS SELECT 1"
		case kind == "trigger":
			out[i] = "CREATE TRIGGER " + name + " AFTER INSERT ON v BEGIN SELECT 1; END"
		}
	}
	for _, sql := range made {
		if words := strings.Fields(sql); words[0] == "CREATE" {
			out = append(out, "UPDATE sqlite_master SET sql = "+engine.Literal(sql)+" WHERE name = "+engine.Literal(words[2]))
		}
	}
	// Another session reads the schema again once its version has changed.
	return append(out, "PRAGMA writable_schema = OFF", "CREATE TABLE last_made (a)")
}

// A file whose own names are those of the shell's functions is an ordinary one, and a trigger that keeps a full-text
// index runs.
func TestShellNamesInSchema(t *testing.T) {
	t.Parallel()
	_, far, _ := farHere(t,
		"CREATE TABLE edit (id INTEGER PRIMARY KEY, realpath TEXT, edit TEXT)", "CREATE INDEX edit_i ON edit (edit)",
		"CREATE TABLE t (id INTEGER PRIMARY KEY, readfile TEXT, of REFERENCES edit (id), CHECK (readfile <> 'edit(1)'))",
		"CREATE VIRTUAL TABLE f USING fts5 (readfile, content = 't', content_rowid = 'id')",
		"CREATE TRIGGER g AFTER INSERT ON t BEGIN INSERT INTO f (rowid, readfile) VALUES (new.id, new.readfile); INSERT INTO edit (edit) VALUES (new.readfile); END",
	)
	if _, err := far.db.ExecContext(t.Context(), "INSERT INTO t (readfile) VALUES ('it is here'), ('nowhere')"); err != nil {
		t.Fatal(err)
	}
	if got := strings1(t, far, "SELECT readfile FROM f WHERE f MATCH 'here'"); len(got) != 1 || got[0] != "it is here" {
		t.Errorf("the index has %q", got)
	}
	if got := strings1(t, far, "SELECT edit FROM edit ORDER BY id"); len(got) != 2 {
		t.Errorf("the trigger wrote %q", got)
	}
}

func TestShellCall(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ kind, sql, want string }{
		"a call":                     {"view", "CREATE VIEW v AS SELECT edit(a) FROM t", "edit"},
		"quoted, in capitals":        {"view", "CREATE VIEW v AS SELECT \"EDIT\" (a), [edit]", "edit"},
		"behind a comment":           {"trigger", "CREATE TRIGGER g AFTER INSERT ON t BEGIN SELECT `writefile`/* ( */\n-- (\n('f', 'x'); END", "writefile"},
		"a table's check":            {"table", "CREATE TABLE edit(a CHECK (edit(a)))", "edit"},
		"an index's expression":      {"index", "CREATE INDEX i ON edit(edit(a))", "edit"},
		"after the index's table":    {"index", "CREATE INDEX i ON t(a) WHERE b ON edit(a)", "edit"},
		"a join's condition":         {"view", "CREATE VIEW v AS SELECT 1 FROM a JOIN b ON edit(1)", "edit"},
		"a module":                   {"table", "CREATE VIRTUAL TABLE z USING zipfile('a.zip')", "zipfile"},
		"a column":                   {"table", "CREATE TABLE t (edit TEXT, CHECK (edit IN ('edit(1)')))", ""},
		"a table of the name":        {"table", "CREATE TABLE edit (a REFERENCES \"edit\" (a))", ""},
		"its index":                  {"index", "CREATE UNIQUE INDEX i ON edit (a)", ""},
		"what a trigger writes to":   {"trigger", "CREATE TRIGGER g AFTER INSERT ON t BEGIN INSERT INTO edit (a) VALUES (1); END", ""},
		"a name that holds the name": {"view", "CREATE VIEW v AS SELECT credit(1), edit_(1), éedit(1)", ""},
		"in a comment":               {"view", "CREATE VIEW v AS SELECT 1 /* edit(1) */ -- edit(1)", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := shellCall(c.kind, c.sql); got != c.want {
				t.Errorf("%s calls %q, want %q", c.sql, got, c.want)
			}
		})
	}
}
