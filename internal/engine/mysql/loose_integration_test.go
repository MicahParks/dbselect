package mysql

import (
	"database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/undo"
)

// A server whose sql_mode is not strict cuts a value to fit its column with no more than a warning. What is typed
// into the grid is stored as typed or refused there, on each way a commit is written, and the sessions of the pool
// and of a query tab keep the server's mode.
func TestEditLoose(t *testing.T) {
	const loose = "NO_ENGINE_SUBSTITUTION"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			ctx := t.Context()
			// One connection, so that the pool's session is the one the commits ran on.
			opened, err := Driver{}.open(ctx, engine.Params{URL: raw, PoolSize: 1, ConnectTimeout: 10 * time.Second}, "SET SESSION sql_mode = '"+loose+"'")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(opened.Close)
			db := opened.(interface {
				engine.UndoableEditor
				engine.CascadeDeleter
			})
			const drop = "DROP TABLE IF EXISTS edit_loose_kids, edit_loose"
			enginetest.Exec(t, opened, drop,
				`CREATE TABLE edit_loose (id INT AUTO_INCREMENT PRIMARY KEY, small TINYINT, short VARCHAR(3), day DATE, whole INT NOT NULL,
					price DECIMAL(5,2), at DATETIME, kind ENUM('a','b'))`,
				"INSERT INTO edit_loose VALUES (1, 1, 'abc', '2026-12-31', 1, 1.25, '2026-12-31 10:20:30', 'a'), (2, 2, 'x', NULL, 2, NULL, NULL, NULL)",
				"CREATE TABLE edit_loose_kids (id INT PRIMARY KEY, loose_id INT, FOREIGN KEY (loose_id) REFERENCES edit_loose (id))",
				"INSERT INTO edit_loose_kids VALUES (1, 2)")
			defer enginetest.Exec(t, opened, drop)
			console, err := opened.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer console.Close()
			read := func(query string) string {
				t.Helper()
				var out []string
				for _, e := range runOn(t, console, engine.ExecParams{SQL: query, MaxRows: 100}) {
					for _, row := range e.GetRows().GetRows() {
						for _, c := range row.GetCells() {
							out = append(out, c.GetText())
						}
					}
				}
				return strings.Join(out, "|")
			}
			const all = "SELECT * FROM edit_loose ORDER BY id"
			before := read(all)
			if !strings.Contains(before, "abc") {
				t.Fatalf("the table reads %q", before)
			}

			update := func(column, value string) engine.Changes {
				return engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
					Key: key("1"), Changes: []*dbselectv1.CellChange{change(column, cell(value))},
				}.Build()}}
			}
			insert := func(values ...*dbselectv1.CellChange) engine.Changes {
				return engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: values}.Build()}}
			}
			ways := map[string]func(engine.Changes) error{
				"with its undo": func(c engine.Changes) error {
					stmts, err := db.Plan(ctx, schema, "edit_loose", c)
					if err != nil {
						return err
					}
					done, err := undo.Apply(ctx, db, schema, "edit_loose", c, stmts, nil)
					if err == nil && done.Why != "" {
						t.Errorf("the commit cannot be undone: %s", done.Why)
					}
					return err
				},
				"plain": func(c engine.Changes) error {
					stmts, err := db.Plan(ctx, schema, "edit_loose", c)
					if err != nil {
						return err
					}
					return db.Apply(ctx, stmts)
				},
				// Beside a delete, which is rolled back with what is refused.
				"in cascade": func(c engine.Changes) error {
					c.Deletes = []*dbselectv1.RowKey{key("2")}
					_, _, _, err := db.ApplyCascade(ctx, schema, "edit_loose", c)
					return err
				},
			}
			for way, apply := range ways {
				for what, c := range map[string]engine.Changes{
					"a number past its type":  update("small", "300"),
					"text too long":           update("short", "abcdef"),
					"a day it cannot read":    update("day", "31/12/2026"),
					"text for a number":       update("whole", "abc"),
					"no member":               update("kind", "c"),
					"a new row's number":      insert(change("whole", cell("1")), change("small", cell("300"))),
					"a new row without whole": insert(change("small", cell("1"))),
				} {
					err := apply(c)
					if qe := opened.Describe(err); qe == nil {
						t.Errorf("%s, %s: err = %v", way, what, err)
					}
					if got := read(all); got != before {
						t.Fatalf("%s, %s: the table holds %s", way, what, got)
					}
				}
				for what, c := range map[string]engine.Changes{
					"more decimals":           update("price", "1.239"),
					"a part of a number":      update("whole", "1.9"),
					"a day with a time":       update("day", "2026-12-31 10:20:30"),
					"a part of a second":      update("at", "2026-12-31 10:20:30.7"),
					"spaces past the length":  update("short", "abc  "),
					"a member's place":        update("kind", "2"),
					"a new row's part number": insert(change("whole", cell("1.9"))),
				} {
					err := apply(c)
					var refused *engine.ValueError
					if !errors.As(err, &refused) {
						t.Errorf("%s, %s: err = %v", way, what, err)
					}
					if got := read(all); got != before {
						t.Fatalf("%s, %s: the table holds %s", way, what, got)
					}
				}
			}

			// A key of 0 is a 0, and comes back as one.
			done, err := func() (*undo.Commit, error) {
				if err := ways["plain"](insert(change("id", cell("0")), change("whole", cell("5")))); err != nil {
					return nil, err
				}
				c := engine.Changes{Deletes: []*dbselectv1.RowKey{key("0")}}
				stmts, err := db.Plan(ctx, schema, "edit_loose", c)
				if err != nil {
					return nil, err
				}
				return undo.Apply(ctx, db, schema, "edit_loose", c, stmts, nil)
			}()
			if err != nil {
				t.Fatal(err)
			}
			if got := read(all); got != before {
				t.Fatalf("the row of key 0 was not deleted: %s", got)
			}
			if _, err := undo.Apply(ctx, db, schema, "edit_loose", engine.Changes{}, nil, []undo.Back{{Commit: done}}); err != nil {
				t.Fatal(err)
			}
			if got := read("SELECT id, whole FROM edit_loose WHERE whole = 5"); got != "0|5" {
				t.Errorf("the row of key 0 came back as %q", got)
			}
			// A delete that takes the rows that reference it, beside an edit.
			if err := ways["in cascade"](update("small", "7")); err != nil {
				t.Fatal(err)
			}
			if got := read("SELECT small, (SELECT COUNT(*) FROM edit_loose_kids) FROM edit_loose WHERE id IN (1, 2)"); got != "7|0" {
				t.Errorf("after the cascade: %q", got)
			}

			var mode string
			if err := opened.(interface{ pool() *sql.DB }).pool().QueryRowContext(ctx, "SELECT @@SESSION.sql_mode").Scan(&mode); err != nil || mode != loose {
				t.Errorf("the pool's sql_mode is %q after the commits, %v", mode, err)
			}
			if got := read("UPDATE edit_loose SET small = 300 WHERE id = 1; SELECT small, @@SESSION.sql_mode FROM edit_loose WHERE id = 1"); got != "127|"+loose {
				t.Errorf("a query tab's own statement: %q", got)
			}
		})
	}
}

// An import keeps what it can of a value that its column has no room for, and tells the columns it did so in.
func TestImportCut(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			db := open(t, server.env, false).wrap()
			const drop = "DROP TABLE IF EXISTS import_cut"
			enginetest.Exec(t, db, drop, "CREATE TABLE import_cut (id INT PRIMARY KEY, whole INT, price DECIMAL(5,2), f FLOAT, day DATE, at DATETIME, short CHAR(3), kind ENUM('a','b'))")
			defer enginetest.Exec(t, db, drop)
			row := func(values ...string) *dbselectv1.Row {
				cells := make([]*dbselectv1.Cell, len(values))
				for i, v := range values {
					cells[i] = cell(v)
				}
				return dbselectv1.Row_builder{Cells: cells}.Build()
			}
			begin := func() engine.Import {
				t.Helper()
				im, err := db.(engine.Importer).BeginImport(t.Context(), schema, "import_cut", []string{"id", "whole", "price", "f", "day", "at", "short", "kind"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(im.Rollback)
				return im
			}
			im := begin()
			if err := im.Insert(t.Context(), []*dbselectv1.Row{
				row("1", "1", "1.25", "0.5", "2026-12-31", "2026-12-31 10:20:30", "abc", "a"),
				row("2", "1.9", "1.239", "16777217", "2026-12-31 10:20:30", "2026-12-31 10:20:30.7", "abc ", "b"),
				row("3", "2.5", "1", "1", "2026-12-31", "2026-12-31", "a", "b"),
			}); err != nil {
				t.Fatal(err)
			}
			var cut []string
			for _, c := range im.(engine.Cutter).Cut() {
				cut = append(cut, strings.Join([]string{c.GetColumn(), c.GetDataType(), strings.Repeat("x", int(c.GetCount())), strings.Repeat("y", int(c.GetFirstRow()))}, " "))
			}
			if want := []string{"whole int xx yy", "price decimal(5,2) x yy", "f float x yy", "day date x yy", "at datetime x yy", "short char(3) x yy"}; !slices.Equal(withoutWidth(cut), want) {
				t.Errorf("cut %q, want %q", cut, want)
			}
			if err := im.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			im = begin()
			err := im.Insert(t.Context(), []*dbselectv1.Row{row("4", "1", "1", "1", "2026-12-31", "2026-12-31", "a", "a"), row("5", "1", "1", "1", "2026-12-31", "2026-12-31", "a", "2")})
			im.Rollback()
			var refused *engine.RowError
			if !errors.As(err, &refused) || refused.Row != 2 || !strings.Contains(err.Error(), "kind") {
				t.Errorf("a member's place: err = %v", err)
			}
		})
	}
}

// withoutWidth is a type without MariaDB's display width.
func withoutWidth(cut []string) []string {
	out := make([]string, len(cut))
	for i, c := range cut {
		out[i] = strings.Replace(c, "int(11)", "int", 1)
	}
	return out
}

// A moment written with its offset goes into a TIMESTAMP as that moment, whatever the session's time zone, or is
// refused.
func TestImportMoment(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			opened, err := Driver{}.open(t.Context(), engine.Params{URL: raw, PoolSize: 2, ConnectTimeout: 10 * time.Second}, "SET SESSION time_zone = 'Europe/Berlin'")
			if err != nil {
				t.Skipf("the server has no named time zones: %v", err)
			}
			t.Cleanup(opened.Close)
			const drop = "DROP TABLE IF EXISTS import_moment"
			enginetest.Exec(t, opened, drop, "CREATE TABLE import_moment (at TIMESTAMP(6) NULL, other TIMESTAMP NULL)")
			defer enginetest.Exec(t, opened, drop)
			insert := func(values ...string) error {
				t.Helper()
				im, err := opened.(engine.Importer).BeginImport(t.Context(), schema, "import_moment", []string{"at", "other"})
				if err != nil {
					t.Fatal(err)
				}
				defer im.Rollback()
				var rows []*dbselectv1.Row
				for _, v := range values {
					rows = append(rows, dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(v), dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()}}.Build())
				}
				if err := im.Insert(t.Context(), rows); err != nil {
					return err
				}
				return im.Commit(t.Context())
			}
			read := func() []string {
				t.Helper()
				var out []string
				db := open(t, server.env, false)
				for _, e := range run(t, db, engine.ExecParams{SQL: "SET time_zone = '+00:00'; SELECT at FROM import_moment WHERE other IS NULL ORDER BY at; DELETE FROM import_moment", MaxRows: 100}) {
					for _, row := range e.GetRows().GetRows() {
						out = append(out, strings.TrimSuffix(row.GetCells()[0].GetText(), " +00:00"))
					}
				}
				return out
			}
			// Winter and summer, and one written without an offset, which the session's zone reads.
			if err := insert("2026-01-02 10:20:30.123456+00:00", "2026-07-02 10:20:30+00:00", "2026-07-02 23:00:00"); err != nil {
				t.Fatal(err)
			}
			if got, want := read(), []string{"2026-01-02 10:20:30.123456", "2026-07-02 10:20:30.000000", "2026-07-02 21:00:00.000000"}; !slices.Equal(got, want) {
				t.Errorf("stored %q, want %q", got, want)
			}
			// The clock goes back at 01:00 UTC, so both are read as 02:30 there.
			for _, at := range []string{"2026-10-25 00:30:00", "2026-10-25 01:30:00"} {
				err := insert(at + "+00:00")
				got := read()
				if err == nil && !slices.Equal(got, []string{at + ".000000"}) || err != nil && len(got) != 0 {
					t.Errorf("%s was stored as %q, %v", at, got, err)
				}
			}
		})
	}
}
