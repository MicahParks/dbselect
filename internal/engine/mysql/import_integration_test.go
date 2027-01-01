package mysql

import (
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// A server whose sql_mode is not strict cuts a value to fit its column with no more than a warning. An import
// refuses it, and leaves the session as it was.
func TestImportLoose(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			// One connection, so that the import's session is the one set here.
			opened, err := Driver{}.Open(t.Context(), engine.Params{URL: raw, PoolSize: 1, ConnectTimeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(opened.Close)
			db := open(t, server.env, false)
			pool := opened.(interface {
				engine.Importer
				pool() *sql.DB
			})
			exec := func(on *sql.DB, statements ...string) {
				t.Helper()
				for _, s := range statements {
					if _, err := on.ExecContext(t.Context(), s); err != nil {
						t.Fatalf("%s: %v", s, err)
					}
				}
			}
			const columns = "(id INT AUTO_INCREMENT PRIMARY KEY, small TINYINT, short VARCHAR(3), day DATE, whole INT NOT NULL)"
			exec(db.db, "DROP TABLE IF EXISTS import_loose, import_kept", "CREATE TABLE import_loose "+columns+" ENGINE = InnoDB", "CREATE TABLE import_kept "+columns+" ENGINE = MyISAM")
			defer exec(db.db, "DROP TABLE IF EXISTS import_loose, import_kept")
			const loose = "NO_ENGINE_SUBSTITUTION"
			exec(pool.pool(), "SET SESSION sql_mode = '"+loose+"'")
			names := []string{"id", "small", "short", "day", "whole"}
			row := func(values ...string) *dbselectv1.Row {
				cells := make([]*dbselectv1.Cell, len(values))
				for i, v := range values {
					cells[i] = cell(v)
				}
				return dbselectv1.Row_builder{Cells: cells}.Build()
			}
			good := row("1", "1", "abc", "2026-12-31", "1")
			count := func(table string) int {
				t.Helper()
				var n int
				if err := db.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			insert := func(table string, rows ...*dbselectv1.Row) (engine.Import, error) {
				t.Helper()
				im, err := pool.BeginImport(t.Context(), schema, table, names)
				if err != nil {
					t.Fatal(err)
				}
				return im, im.Insert(t.Context(), rows)
			}
			for what, bad := range map[string]*dbselectv1.Row{
				"a number past its type": row("2", "300", "abc", "2026-12-31", "1"),
				"text too long":          row("2", "1", "abcdef", "2026-12-31", "1"),
				"a day it cannot read":   row("2", "1", "abc", "31/12/2026", "1"),
				"text for a number":      row("2", "1", "abc", "2026-12-31", "abc"),
			} {
				im, err := insert("import_loose", good, bad)
				im.Rollback()
				var refused *engine.RowError
				if !errors.As(err, &refused) || refused.Row != 2 {
					t.Errorf("%s: err = %v", what, err)
				}
				if n := count("import_loose"); n != 0 {
					t.Errorf("%s: %d rows kept", what, n)
				}
			}
			im, err := insert("import_loose", row("0", "1", "abc", "2026-12-31", "1"))
			if err != nil {
				t.Fatal(err)
			}
			if err := im.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			var id int
			if err := db.db.QueryRowContext(t.Context(), "SELECT id FROM import_loose").Scan(&id); err != nil || id != 0 {
				t.Errorf("a key of 0 was stored as %d, %v", id, err)
			}
			var mode string
			if err := pool.pool().QueryRowContext(t.Context(), "SELECT @@SESSION.sql_mode").Scan(&mode); err != nil || mode != loose {
				t.Errorf("the session's sql_mode is %q after the imports, %v", mode, err)
			}

			// MyISAM keeps each row as it is inserted: none twice, and those in the table are told.
			im, err = insert("import_kept", good, row("2", "1", "abc", "2026-12-31", "1"), row("3", "300", "abc", "2026-12-31", "1"), row("4", "1", "abc", "2026-12-31", "1"))
			im.Rollback()
			var refused *engine.RowError
			if !errors.As(err, &refused) || refused.Row != 3 {
				t.Errorf("a table without transactions: err = %v", err)
			}
			if left := im.(engine.Leaver).Left(); left != (engine.RowRange{First: 1, Last: 2}) || count("import_kept") != 2 {
				t.Errorf("rows %v are said to be left, and %d are", left, count("import_kept"))
			}
		})
	}
}

func (d *DB) pool() *sql.DB { return d.db }
