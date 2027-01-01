package sqlite

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/undo"
)

// slowEditor takes a tenth of a second to read a row for an undo.
type slowEditor struct{ engine.UndoableEditor }

type slowTx struct{ engine.EditTx }

func (e slowEditor) EditTx(ctx context.Context) (engine.EditTx, error) {
	tx, err := e.UndoableEditor.EditTx(ctx)
	return slowTx{tx}, err
}

func (tx slowTx) ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func([][]byte) error) error {
	time.Sleep(100 * time.Millisecond)
	return tx.EditTx.ReadData(ctx, st, columns, row)
}

// A commit whose rows cannot all be read in the time it has is made without an undo, not refused.
func TestUndoSlow(t *testing.T) {
	db, _ := prepared(t)
	enginetest.ExecCommitted(t, db, "CREATE TABLE undo_slow (id INTEGER PRIMARY KEY, name TEXT)")
	const rows = 12
	var c engine.Changes
	cell := func(s string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(s)}.Build() }
	for i := range rows {
		id := strconv.Itoa(i + 1)
		enginetest.ExecCommitted(t, db, "INSERT INTO undo_slow VALUES ("+id+", 'old')")
		c.Updates = append(c.Updates, dbselectv1.RowUpdate_builder{
			Key:     dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(id)}}.Build(),
			Changes: []*dbselectv1.CellChange{dbselectv1.CellChange_builder{Column: proto.String("name"), Value: cell("new")}.Build()},
		}.Build())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	stmts, err := db.Plan(ctx, Schema, "undo_slow", c)
	if err != nil {
		t.Fatal(err)
	}
	done, err := undo.Apply(ctx, slowEditor{db}, Schema, "undo_slow", c, stmts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(done.Why, "too long to read") || done.Covered() != 0 {
		t.Errorf("why = %q, %d rows to put back", done.Why, done.Covered())
	}
	conds, err := db.Plan(t.Context(), Schema, "undo_slow", c)
	if err != nil || db.Apply(t.Context(), conds) != nil {
		t.Errorf("the table is still held: %v", err)
	}
}

// fullEditor is on a server that takes no more connections, and counts the commits made on the one the app has.
type fullEditor struct {
	engine.UndoableEditor
	applied int
}

func (e *fullEditor) EditTx(context.Context) (engine.EditTx, error) {
	return nil, errors.New("too many connections")
}

func (e *fullEditor) Apply(ctx context.Context, stmts []engine.Statement) error {
	e.applied++
	return e.UndoableEditor.Apply(ctx, stmts)
}

// A commit on a server with no connection left for its undo is made once, without one.
func TestUndoFull(t *testing.T) {
	db, _ := prepared(t)
	enginetest.ExecCommitted(t, db, "CREATE TABLE undo_full (id INTEGER PRIMARY KEY, name TEXT)")
	c := engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
		dbselectv1.CellChange_builder{Column: proto.String("name"), Value: dbselectv1.Cell_builder{Text: proto.String("new")}.Build()}.Build(),
	}}.Build()}}
	stmts, err := db.Plan(t.Context(), Schema, "undo_full", c)
	if err != nil {
		t.Fatal(err)
	}
	full := &fullEditor{UndoableEditor: db}
	done, err := undo.Apply(t.Context(), full, Schema, "undo_full", c, stmts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.Why == "" || done.Covered() != 0 {
		t.Errorf("why = %q, %d rows to put back", done.Why, done.Covered())
	}
	if n, err := db.Count(t.Context(), Schema, "undo_full", nil, ""); err != nil || n != 1 || full.applied != 1 {
		t.Errorf("%d rows after %d commits: %v", n, full.applied, err)
	}
}

func TestUndo(t *testing.T) {
	db, _ := prepared(t)
	needs(t, db, 35, "has no RETURNING")
	enginetest.Undo(t, enginetest.Undos{
		DB:     db,
		Schema: Schema,
		Drop:   []string{"DROP TABLE IF EXISTS undo_kids", "DROP TABLE IF EXISTS undo_rows", "DROP TABLE IF EXISTS undo_stamped"},
		Setup: []string{
			`CREATE TABLE undo_rows (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, note TEXT, i INTEGER, r REAL, n NUMERIC, raw BLOB, untyped, ts DATETIME, b BOOLEAN, js JSON,
				word INTEGER, bytes TEXT, g TEXT GENERATED ALWAYS AS (name || '!') STORED)`,
			`INSERT INTO undo_rows (name, note, i, r, n, raw, untyped, ts, b, js, word, bytes) VALUES
				('a', replace(hex(zeroblob(5000)), '0', 'long é '), 9223372036854775807, 0.1 + 0.2, 0.1, x'00ff5c', '5', '2026-03-08 02:30:00.123456789', 1, '{"b":  1, "b": 2}', 'not a number', x'00ff'),
				('b', '', -9223372036854775808, 9e999, '1e400', x'', 5, 1700000000, 'maybe', 'null', 5.5, ''),
				('c', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL),
				('d', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL)`,
			"CREATE TABLE undo_kids (id INTEGER PRIMARY KEY, row_id INTEGER NOT NULL REFERENCES undo_rows (id) ON DELETE CASCADE)",
			"INSERT INTO undo_kids VALUES (1, 4)",
			"CREATE TABLE undo_stamped (id INTEGER PRIMARY KEY, name TEXT, stamp TEXT)",
			"INSERT INTO undo_stamped VALUES (1, 'a', 'first')",
			"CREATE TRIGGER undo_stamp AFTER UPDATE OF name, stamp ON undo_stamped BEGIN UPDATE undo_stamped SET stamp = 'stamped ' || NEW.stamp WHERE id = NEW.id; END",
		},
	})
}
