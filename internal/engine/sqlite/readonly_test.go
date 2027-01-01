package sqlite

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
)

// TestReadOnlyPragmas runs pragmas as read-only queries: none changes the file, the connection the next statement runs
// on, or the process, and those that tell still do.
func TestReadOnlyPragmas(t *testing.T) {
	file := filepath.Join(t.TempDir(), "pragmas.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	opened, err := Driver{}.Open(t.Context(), engine.Params{File: file, PoolSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(opened.Close)
	db := opened.(*DB)
	for _, statement := range []string{"CREATE TABLE t (n INTEGER PRIMARY KEY)", "CREATE INDEX t_n ON t (n)", "INSERT INTO t VALUES (1)"} {
		if _, err := db.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for pragma, now := range map[string]string{
		"PRAGMA journal_mode = WAL":             "PRAGMA journal_mode",
		"PRAGMA main.journal_mode(WAL)":         "PRAGMA journal_mode",
		"PRAGMA foreign_keys = OFF":             "PRAGMA foreign_keys",
		"PRAGMA ignore_check_constraints = ON":  "PRAGMA ignore_check_constraints",
		"PRAGMA writable_schema = ON":           "PRAGMA writable_schema",
		"PRAGMA locking_mode = EXCLUSIVE":       "PRAGMA locking_mode",
		"PRAGMA query_only = OFF":               "PRAGMA query_only",
		"PRAGMA recursive_triggers = ON":        "PRAGMA recursive_triggers",
		"PRAGMA synchronous = OFF":              "PRAGMA synchronous",
		"PRAGMA soft_heap_limit = 123456789":    "PRAGMA soft_heap_limit",
		"PRAGMA user_version = 7":               "PRAGMA user_version",
		"PRAGMA wal_checkpoint":                 "PRAGMA journal_mode",
		"PRAGMA optimize":                       "PRAGMA journal_mode",
		"EXPLAIN PRAGMA journal_mode = PERSIST": "PRAGMA journal_mode",
	} {
		t.Run(pragma, func(t *testing.T) {
			was := runOn(t, console, engine.ExecParams{SQL: now, MaxRows: 5})
			if got := runOn(t, console, engine.ExecParams{SQL: pragma, MaxRows: 5, ReadOnly: true}); got.failure() == nil {
				t.Errorf("ran: %s", told(got))
			}
			if got := runOn(t, console, engine.ExecParams{SQL: now, MaxRows: 5}); told(got) != told(was) {
				t.Errorf("%s is now %s, was %s", now, told(got), told(was))
			}
		})
	}
	if after, err := os.ReadFile(file); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the file changed: %v", err)
	}
	for _, query := range []string{
		"PRAGMA table_info(t)", "PRAGMA table_xinfo('t')", "PRAGMA index_list(t)", "PRAGMA index_info(t_n)", "PRAGMA foreign_key_list(t)", "PRAGMA integrity_check",
		"PRAGMA quick_check(5)", "PRAGMA journal_mode", "PRAGMA user_version", "PRAGMA foreign_keys", "SELECT * FROM pragma_table_info('t')", "SELECT n FROM t",
	} {
		if got := runOn(t, console, engine.ExecParams{SQL: query, MaxRows: 5, ReadOnly: true}); got.failure() != nil {
			t.Errorf("%s: %s", query, told(got))
		}
	}
	// The authorizer is gone once the query has run.
	if got := runOn(t, console, engine.ExecParams{SQL: "PRAGMA user_version = 7", MaxRows: 5}); got.failure() != nil {
		t.Errorf("a pragma after a read-only query: %s", told(got))
	}
}
