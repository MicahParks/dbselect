package sqlite

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestMigrationClient runs a migration's files in the sqlite3 shell, whatever their text holds.
func TestMigrationClient(t *testing.T) {
	t.Parallel()
	shell := os.Getenv(shellEnv)
	if shell == "" {
		shell, _ = exec.LookPath("sqlite3")
	}
	if shell == "" {
		if err := exec.CommandContext(t.Context(), "docker", "image", "inspect", "dbselect-tools-sqlite3").Run(); err != nil {
			t.Skip("no sqlite3 is installed, " + shellEnv + " names none, and no container has it")
		}
		shell, _ = filepath.Abs("../../../dev/tools/sqlite3")
	}
	file := filepath.Join(t.TempDir(), "client.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db := open(t, file, false)
	m := enginetest.Migrating{
		DB: db, Driver: Driver{}, Schema: Schema,
		Client: func(t *testing.T, text string) (string, error) {
			t.Helper()
			cmd := exec.CommandContext(t.Context(), shell, "-bail", file)
			cmd.Stdin = strings.NewReader(text)
			said, err := cmd.CombinedOutput()
			return string(said), err
		},
		Drop: []string{"DROP VIEW IF EXISTS v", "DROP VIEW IF EXISTS half", "DROP TABLE IF EXISTS t", "DROP TABLE IF EXISTS u", "DROP TABLE IF EXISTS gone"},
	}
	m.Pairs = map[string]enginetest.Pair{
		"lines a client misreads": {
			Old: []string{"CREATE TABLE t (id integer)"},
			New: []string{
				"CREATE TABLE t (id integer, `\n.quit` text DEFAULT '" + enginetest.Commented() + "')",
				"CREATE VIEW v AS SELECT " + enginetest.Named("id", "delimiter") + enginetest.Program() + " FROM t",
				"CREATE TRIGGER g AFTER INSERT ON t BEGIN " + enginetest.Program() + " SELECT '" + enginetest.Commented() + "', id\n/\n2 AS\ngo\nFROM t; END",
			},
		},
	}
	enginetest.MigrationSuite(t, m)
	t.Run("lines that end a statement in the shell", enginetest.Asked{
		Migrating: m,
		Old:       []string{"CREATE TABLE t (id integer)", "INSERT INTO t VALUES (8)", "CREATE VIEW half AS SELECT id AS\ngo -- one\nFROM t"},
		New: []string{
			"CREATE TABLE t (id integer)", "INSERT INTO t VALUES (8)",
			"CREATE VIEW half AS SELECT id\n/\n2 AS a, id\n/ -- by two\n2 AS b, id -- a half\n  / /* by */ -- two\n  2 AS\ngo\nFROM t",
		},
		Query: "SELECT sum(go) FROM half", Up: "4", Down: "8",
	}.Ask)
	t.Run("refused half way", enginetest.Refusal{
		Migrating: m, Whole: true, Says: "UNIQUE constraint failed",
		Old: []string{
			"CREATE TABLE t (id integer, a integer)", "INSERT INTO t VALUES (1, 1), (2, 1)",
			"CREATE TABLE gone (id integer)",
		},
		New: []string{"CREATE TABLE t (id integer, a integer, b integer)", "CREATE UNIQUE INDEX one ON t (a)"},
	}.Refuse)
	t.Run("lines that end a statement", enginetest.Asked{
		Migrating: m,
		Old:       []string{"CREATE TABLE gone (id integer)"},
		New: []string{
			"CREATE TABLE t (id integer CHECK (id\n/\n2 < 9))",
			"CREATE VIEW v AS SELECT 6\n  /  -- by\n/* two */\n2 AS\ngo\nFROM (SELECT 1)",
		},
		Query: "SELECT go FROM v", Up: "3",
	}.Ask)
}
