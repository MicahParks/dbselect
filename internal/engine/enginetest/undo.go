package enginetest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/undo"
)

// Undos is a database for the suite that undoes commits, which makes its own tables in Schema.
type Undos struct {
	DB     engine.DB
	Schema string
	// Fold names a table or a column its unquoted name makes. Nil keeps the name as written.
	Fold func(string) string
	// Drop drops undo_kids, undo_rows, and undo_stamped, where they are.
	Drop []string
	// Setup makes three tables. undo_rows is keyed by id, a number the database makes, with name, text no two rows
	// share, note, long text, and the engine's awkward types in columns that take NULL; its rows are 1 to 4, named a
	// to d, the first two with a value in every column. undo_kids, keyed by id, references undo_rows by row_id, ON
	// DELETE CASCADE, and one of its rows references d. undo_stamped is keyed by id, a number, with name and stamp,
	// both text, and a trigger that sets stamp at each update; its one row is 1, named a.
	Setup []string
	// Touched is a column of undo_rows that the database sets to the time of each change, if there is one.
	Touched string
	// Zoned is a column of undo_rows that names a moment, and Time text for it without an offset, which the session's
	// own time zone reads. Empty where the engine has none.
	Zoned, Time string
}

// Undo commits changes and undoes them: a table is as it was, whatever its types, or a row changed since is refused
// and nothing is written.
func Undo(t *testing.T, u Undos) {
	ctx := t.Context()
	db, ok := u.DB.(engine.UndoableEditor)
	if !ok {
		t.Fatal("the engine's commits cannot be undone")
	}
	defer Try(t, u.DB, u.Drop...)
	fold := func(s string) string {
		if u.Fold == nil {
			return s
		}
		return u.Fold(s)
	}
	rows, kids, stamped := fold("undo_rows"), fold("undo_kids"), fold("undo_stamped")
	cell := func(text string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(text)}.Build() }
	null := dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	key := func(text string) *dbselectv1.RowKey {
		return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build()
	}
	set := func(column string, value *dbselectv1.Cell) *dbselectv1.CellChange {
		return dbselectv1.CellChange_builder{Column: proto.String(fold(column)), Value: value}.Build()
	}
	update := func(id string, changes ...*dbselectv1.CellChange) engine.Changes {
		return engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(id), Changes: changes}.Build()}}
	}
	insert := func(changes ...*dbselectv1.CellChange) engine.Changes {
		return engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: changes}.Build()}}
	}
	// content is every row of a table as a data compare reads it, exactly.
	content := func(t *testing.T, name string) string {
		t.Helper()
		table, err := db.DataTable(ctx, u.Schema, name)
		if err != nil {
			t.Fatal(err)
		}
		var columns []engine.DataColumn
		for _, c := range table.Columns {
			if c.Exact != nil {
				c = *c.Exact
			}
			if c.Type.Kind != engine.KindNone {
				columns = append(columns, c)
			}
		}
		d := db.DataDialect()
		// Oracle's snapshot reader refuses a table made in the last seconds.
		r, err := db.EditTx(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Rollback()
		var b strings.Builder
		err = r.ReadData(ctx, engine.DataStatement{SQL: "SELECT " + d.ReadColumns(columns) + " FROM " + d.Quote(u.Schema, name) + " ORDER BY " + d.Quote(fold("id"))}, columns, func(values [][]byte) error {
			for i, v := range values {
				if v == nil {
					fmt.Fprintf(&b, "%s: NULL\n", columns[i].Name)
				} else {
					fmt.Fprintf(&b, "%s: %q\n", columns[i].Name, v)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	apply := func(name string, c engine.Changes, backs ...undo.Back) (*undo.Commit, error) {
		stmts, err := db.Plan(ctx, u.Schema, name, c)
		if err != nil {
			return nil, err
		}
		return undo.Apply(ctx, db, u.Schema, name, c, stmts, backs)
	}
	commit := func(t *testing.T, name string, c engine.Changes) *undo.Commit {
		t.Helper()
		done, err := apply(name, c)
		if err != nil {
			t.Fatal(err)
		}
		if done.Why != "" {
			t.Fatalf("nothing to undo: %s", done.Why)
		}
		return done
	}
	covered := func(t *testing.T, c *undo.Commit) *undo.Commit {
		t.Helper()
		for _, r := range c.Rows {
			if r.Why != "" {
				t.Fatalf("%s %s", r.Label, r.Why)
			}
		}
		return c
	}
	// backs are the rows of a commit that a stage finds as the commit left them.
	backs := func(t *testing.T, c *undo.Commit) []undo.Back {
		t.Helper()
		staged, left, err := undo.Stage(ctx, db, c)
		if err != nil {
			t.Fatal(err)
		}
		if len(left) > 0 {
			t.Fatalf("left as they are: %v", left)
		}
		out := make([]undo.Back, len(staged))
		for i, s := range staged {
			out[i] = undo.Back{Commit: c, Row: s.Row}
		}
		return out
	}
	equal := func(t *testing.T, what, name, want string) {
		t.Helper()
		if got := content(t, name); got != want {
			t.Errorf("%s: the table holds\n%s\nwant\n%s", what, got, want)
		}
	}
	// refused checks that an undo writes nothing and names the row.
	refused := func(t *testing.T, name, row, why string, backs ...undo.Back) {
		t.Helper()
		before := content(t, name)
		_, err := apply(name, engine.Changes{}, backs...)
		var changed *undo.ChangedError
		if !errors.As(err, &changed) || !strings.Contains(changed.Row, row) || !strings.Contains(changed.Why, why) {
			t.Errorf("the undo: %v, want %s %s", err, row, why)
		}
		equal(t, "after a refused undo", name, before)
	}
	reset := func(t *testing.T) {
		t.Helper()
		Try(t, u.DB, u.Drop...)
		ExecCommitted(t, u.DB, u.Setup...)
	}
	quoted := func(name string) string { return db.DataDialect().Quote(u.Schema, name) }
	column := func(name string) string { return db.DataDialect().Quote(fold(name)) }

	// empty clears every column of row 1 that takes NULL, and all is that beside a deletion and a new row.
	all := func(t *testing.T) engine.Changes {
		t.Helper()
		table, err := db.DataTable(ctx, u.Schema, rows)
		if err != nil {
			t.Fatal(err)
		}
		changes := []*dbselectv1.CellChange{set("name", cell("edited"))}
		for _, c := range table.Columns {
			if c.Nullable && c.Computed == "" && c.Type.Kind != engine.KindNone && c.Name != fold("id") {
				changes = append(changes, dbselectv1.CellChange_builder{Column: proto.String(c.Name), Value: null}.Build())
			}
		}
		c := update("1", changes...)
		c.Deletes = []*dbselectv1.RowKey{key("2")}
		// The new row takes the name that the deletion frees.
		c.Inserts = insert(set("name", cell("b")), set("note", cell("new"))).Inserts
		return c
	}

	t.Run("each kind undone, and done again", func(t *testing.T) {
		reset(t)
		first := content(t, rows)
		done := covered(t, commit(t, rows, all(t)))
		if len(done.Rows) != 3 || done.Triggers {
			t.Fatalf("%d rows, triggers %v", len(done.Rows), done.Triggers)
		}
		second := content(t, rows)
		if second == first {
			t.Fatal("the commit changed nothing")
		}
		lines, err := undo.Displays(ctx, db, u.Schema, rows, backs(t, done))
		if err != nil || len(lines) != 3 {
			t.Errorf("the statements: %q, %v", lines, err)
		}
		undone, err := apply(rows, engine.Changes{}, backs(t, done)...)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "undone", rows, first)
		again, err := apply(rows, engine.Changes{}, backs(t, covered(t, undone))...)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "done again", rows, second)
		if _, err := apply(rows, engine.Changes{}, backs(t, covered(t, again))...); err != nil {
			t.Fatal(err)
		}
		equal(t, "undone again", rows, first)
	})

	t.Run("a chain of commits", func(t *testing.T) {
		reset(t)
		first := content(t, rows)
		one := covered(t, commit(t, rows, update("1", set("name", cell("x")))))
		second := content(t, rows)
		two := covered(t, commit(t, rows, update("2", set("name", cell("a")))))
		three := covered(t, commit(t, rows, update("1", set("note", cell("later")))))
		refused(t, rows, "= 1", "changed after", undo.Back{Commit: one})
		for _, c := range []*undo.Commit{three, two} {
			if _, err := apply(rows, engine.Changes{}, backs(t, c)...); err != nil {
				t.Fatal(err)
			}
		}
		equal(t, "two undone", rows, second)
		if _, err := apply(rows, engine.Changes{}, backs(t, one)...); err != nil {
			t.Fatal(err)
		}
		equal(t, "all undone", rows, first)
	})

	t.Run("an undo beside another change", func(t *testing.T) {
		reset(t)
		first := content(t, rows)
		done := covered(t, commit(t, rows, update("1", set("name", cell("x")), set("note", cell("y")))))
		// One column is put back and the other set to a value of the customer's: one row, one change to undo.
		both, err := apply(rows, update("1", set("note", cell("z"))), undo.Back{Commit: done, Columns: []string{fold("name")}})
		if err != nil {
			t.Fatal(err)
		}
		if len(covered(t, both).Rows) != 1 {
			t.Errorf("%d rows, want the row once", len(both.Rows))
		}
		for _, c := range []*undo.Commit{both, done} {
			if _, err := apply(rows, engine.Changes{}, backs(t, c)...); err != nil {
				t.Fatal(err)
			}
		}
		equal(t, "undone", rows, first)
	})

	t.Run("a row changed since", func(t *testing.T) {
		tests := map[string]struct {
			since, row, why string
		}{
			"another column of the updated row": {since: "UPDATE " + quoted(rows) + " SET " + column("note") + " = 'theirs' WHERE " + column("id") + " = 1", row: "= 1", why: "changed after"},
			"the updated row deleted":           {since: "DELETE FROM " + quoted(rows) + " WHERE " + column("id") + " = 1", row: "= 1", why: "deleted after"},
			"the new row changed":               {since: "UPDATE " + quoted(rows) + " SET " + column("note") + " = NULL WHERE " + column("name") + " = 'b'", row: "", why: "changed after"},
			"the new row referenced":            {since: "INSERT INTO " + quoted(kids) + " SELECT 9, " + column("id") + " FROM " + quoted(rows) + " WHERE " + column("name") + " = 'b'", row: "", why: "referenced by rows of"},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				reset(t)
				done := covered(t, commit(t, rows, all(t)))
				held := backs(t, done)
				ExecCommitted(t, u.DB, tt.since)
				refused(t, rows, tt.row, tt.why, held...)
			})
		}
		t.Run("a stage leaves it out", func(t *testing.T) {
			reset(t)
			done := covered(t, commit(t, rows, all(t)))
			ExecCommitted(t, u.DB, tests["another column of the updated row"].since)
			staged, left, err := undo.Stage(ctx, db, done)
			if err != nil || len(staged) != 2 || len(left) != 1 || !strings.Contains(left[0].Label, "= 1") || !strings.Contains(left[0].Why, "changed after") {
				t.Errorf("%d staged, left %v, %v", len(staged), left, err)
			}
		})
	})

	t.Run("a deleted row's key taken again", func(t *testing.T) {
		reset(t)
		// The key of undo_stamped is the customer's to give, so the row can be made again by hand.
		done := covered(t, commit(t, stamped, engine.Changes{Deletes: []*dbselectv1.RowKey{key("1")}}))
		held := backs(t, done)
		ExecCommitted(t, u.DB, "INSERT INTO "+quoted(stamped)+" ("+column("id")+", "+column("name")+") VALUES (1, 'theirs')")
		refused(t, stamped, "= 1", "exists again", held...)
	})

	t.Run("a delete that takes other rows", func(t *testing.T) {
		reset(t)
		done := commit(t, rows, engine.Changes{Deletes: []*dbselectv1.RowKey{key("3"), key("4")}})
		if len(done.Rows) != 2 || done.Rows[0].Why != "" || !strings.Contains(done.Rows[1].Why, kids) {
			t.Fatalf("%+v", done.Rows)
		}
		if _, err := apply(rows, engine.Changes{}, undo.Back{Commit: done, Row: 1}); err == nil {
			t.Error("the row that took others with it was put back")
		}
	})

	t.Run("a trigger", func(t *testing.T) {
		reset(t)
		done := covered(t, commit(t, stamped, update("1", set("name", cell("b")))))
		if !done.Triggers {
			t.Error("the commit does not say that the table has a trigger")
		}
		if _, err := apply(stamped, engine.Changes{}, backs(t, done)...); err != nil {
			t.Fatal(err)
		}
		if got := content(t, stamped); !strings.Contains(got, `a"`) || strings.Contains(got, `b"`) {
			t.Errorf("the table holds\n%s", got)
		}
		// A trigger that sets the column an undo restores: the old value cannot be had, so nothing is written.
		done = commit(t, stamped, update("1", set("stamp", cell("mine"))))
		if done.Covered() == 1 {
			refused(t, stamped, "= 1", "trigger", undo.Back{Commit: done})
		}
	})

	t.Run("a refused commit", func(t *testing.T) {
		reset(t)
		before := content(t, rows)
		if _, err := apply(rows, update("1", set("name", cell("b")))); err == nil || u.DB.Describe(err) == nil {
			t.Errorf("a name two rows would share: %v", err)
		}
		if _, err := apply(rows, insert(set("name", cell("b")))); err == nil || u.DB.Describe(err) == nil {
			t.Errorf("a new row with another's name: %v", err)
		}
		if _, err := apply(rows, update("99", set("name", cell("z")))); err == nil || !strings.Contains(err.Error(), "matched 0 rows") {
			t.Errorf("a row that is not there: %v", err)
		}
		equal(t, "refused", rows, before)
	})

	if u.Zoned == "" {
		return
	}
	t.Run("the session's own settings", func(t *testing.T) {
		reset(t)
		c := update("1", set(u.Zoned, cell(u.Time)))
		stmts, err := db.Plan(ctx, u.Schema, rows, c)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Apply(ctx, stmts); err != nil {
			t.Fatal(err)
		}
		timeless := func(text string) string {
			return strings.Join(slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool {
				return u.Touched != "" && strings.HasPrefix(line, u.Touched+":")
			}), "\n")
		}
		want := timeless(content(t, rows))
		reset(t)
		first := content(t, rows)
		done := covered(t, commit(t, rows, c))
		if got := timeless(content(t, rows)); got != want {
			t.Errorf("the commit: the table holds\n%s\nwant what Editor.Apply leaves\n%s", got, want)
		}
		if _, err := apply(rows, engine.Changes{}, backs(t, done)...); err != nil {
			t.Fatal(err)
		}
		equal(t, "undone", rows, first)
	})
}
