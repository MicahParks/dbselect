package enginetest

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/undo"
)

// Race is a database for the suite that writes to a table while a commit to it is undone. The suite makes its own
// tables, race_rows and race_kids, in Schema.
type Race struct {
	DB     engine.DB
	Schema string
	// Fold names a table or a column its unquoted name makes. Nil keeps the name as written.
	Fold func(string) string
	// ID is a query of one number, a session's own id. Waits is a table and a condition that find the session of an
	// id, which follows them, while it waits for a lock; Watch reads it, as a login that may, and is DB where nil.
	ID, Waits string
	Watch     engine.DB
	// Writer begins the other session's transaction where no session can be seen to wait: one whose wait for a lock
	// is refused at once. ID is then empty.
	Writer func(ctx context.Context) (engine.EditTx, error)
}

// stepped is an editor whose transaction stops before it begins, before each statement, and before its commit.
type stepped struct {
	engine.UndoableEditor
	begun func(tx engine.EditTx) error
	stop  func(what string)
}

type steppedTx struct {
	engine.EditTx
	stop func(what string)
}

func (s stepped) EditTx(ctx context.Context) (engine.EditTx, error) {
	s.stop("BEGIN")
	tx, err := s.UndoableEditor.EditTx(ctx)
	if err == nil {
		err = s.begun(tx)
	}
	return steppedTx{tx, s.stop}, err
}

func (s steppedTx) ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func([][]byte) error) error {
	s.stop(st.SQL)
	return s.EditTx.ReadData(ctx, st, columns, row)
}

func (s steppedTx) ExecData(ctx context.Context, stmts []engine.DataStatement) ([]int64, error) {
	s.stop(stmts[0].SQL)
	return s.EditTx.ExecData(ctx, stmts)
}

func (s steppedTx) Commit(ctx context.Context) error {
	s.stop("COMMIT")
	return s.EditTx.Commit(ctx)
}

// pause is how long a look at the sessions waits for the next: InnoDB answers one within a tenth of a second of the last
// with what it said then.
const pause = 110 * time.Millisecond

// UndoRace writes to a commit's rows from another session, at the steps of the commit's undo where one could be lost.
// What the other session wrote and committed must still be there when both are done, whichever came first.
func UndoRace(t *testing.T, r Race) {
	ctx := t.Context()
	db, ok := r.DB.(engine.UndoableEditor)
	if !ok {
		t.Fatal("the engine's commits cannot be undone")
	}
	fold := r.Fold
	if fold == nil {
		fold = func(s string) string { return s }
	}
	d := db.DataDialect()
	name := fold("race_rows")
	rows, kids := d.Quote(r.Schema, name), d.Quote(r.Schema, fold("race_kids"))
	drop := []string{"DROP TABLE " + kids, "DROP TABLE " + rows}
	Try(t, r.DB, drop...)
	ExecCommitted(t, r.DB,
		"CREATE TABLE "+rows+" (id INTEGER NOT NULL PRIMARY KEY, name VARCHAR(20), note VARCHAR(20))",
		"CREATE TABLE "+kids+" (id INTEGER NOT NULL PRIMARY KEY, row_id INTEGER NOT NULL, FOREIGN KEY (row_id) REFERENCES "+d.Quote(name)+" (id) ON DELETE CASCADE)")
	t.Cleanup(func() { Try(t, r.DB, drop...) })

	watch := r.Watch
	if watch == nil {
		watch = r.DB
	}
	watcher, err := watch.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	var watching sync.Mutex
	waits := func(id string) bool {
		watching.Lock()
		defer watching.Unlock()
		return Value(t, watcher, "SELECT COUNT(*) FROM "+r.Waits+" = "+id) != "0"
	}
	idOf := func(tx engine.EditTx) (id string, err error) {
		if r.ID == "" {
			return "", nil
		}
		err = tx.ReadData(ctx, engine.DataStatement{SQL: r.ID}, []engine.DataColumn{{Type: engine.DataType{Kind: engine.KindNumber}}}, func(values [][]byte) error {
			id = string(values[0])
			return nil
		})
		return id, err
	}

	cell := func(text string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(text)}.Build() }
	key := func(text string) *dbselectv1.RowKey {
		return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build()
	}
	set := func(column, text string) *dbselectv1.CellChange {
		return dbselectv1.CellChange_builder{Column: proto.String(fold(column)), Value: cell(text)}.Build()
	}
	added := func(id string) *dbselectv1.NewRow {
		return dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{set("id", id), set("name", "new")}}.Build()
	}
	// The undo removes 5 and then 4, puts 1 back, and adds 2 again.
	changes := engine.Changes{
		Deletes: []*dbselectv1.RowKey{key("2")},
		Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("1"), Changes: []*dbselectv1.CellChange{set("name", "edited")}}.Build()},
		Inserts: []*dbselectv1.NewRow{added("4"), added("5")},
	}
	commit := func(t *testing.T) []undo.Back {
		t.Helper()
		ExecCommitted(t, r.DB, "DELETE FROM "+kids, "DELETE FROM "+rows, "INSERT INTO "+rows+" (id, name) VALUES (1, 'a')", "INSERT INTO "+rows+" (id, name) VALUES (2, 'b')")
		stmts, err := db.Plan(ctx, r.Schema, name, changes)
		if err != nil {
			t.Fatal(err)
		}
		done, err := undo.Apply(ctx, db, r.Schema, name, changes, stmts, nil)
		if err != nil {
			t.Fatal(err)
		}
		if done.Covered() != 4 {
			t.Fatalf("%d of 4 rows can be put back: %+v", done.Covered(), done)
		}
		backs := make([]undo.Back, len(done.Rows))
		for i := range backs {
			backs[i] = undo.Back{Commit: done, Row: i}
		}
		return backs
	}
	var steps []string
	backs := commit(t)
	alone := stepped{db, func(engine.EditTx) error { return nil }, func(what string) { steps = append(steps, what) }}
	if _, err := undo.Apply(ctx, alone, r.Schema, name, engine.Changes{}, nil, backs); err != nil {
		t.Fatal(err)
	}

	// Each row is read and held, written, and read again.
	var writes []int
	for i, what := range steps {
		if verb, _, _ := strings.Cut(what, " "); verb == "DELETE" || verb == "UPDATE" || verb == "INSERT" {
			writes = append(writes, i)
		}
	}
	if len(writes) != 4 {
		t.Fatalf("the undo writes at %v of %q", writes, steps)
	}

	row := " WHERE id = " + d.Param(1)
	writers := map[string]struct {
		sql, id string
		// write is the undo's own write of the same row, of its four.
		write int
		// kept finds the row that shows the write.
		kept string
	}{
		"changes the edited row":         {sql: "UPDATE " + rows + " SET name = 'theirs'" + row, id: "1", write: 2, kept: rows + " WHERE id = 1 AND name = 'theirs'"},
		"changes a new row":              {sql: "UPDATE " + rows + " SET note = 'theirs'" + row, id: "4", write: 1, kept: rows + " WHERE id = 4 AND note = 'theirs'"},
		"references a new row":           {sql: "INSERT INTO " + kids + " (id, row_id) VALUES (9, " + d.Param(1) + ")", id: "4", write: 1, kept: kids + " WHERE id = 9"},
		"takes the key of a deleted row": {sql: "INSERT INTO " + rows + " (id, name) VALUES (" + d.Param(1) + ", 'theirs')", id: "2", write: 3, kept: rows + " WHERE id = 2 AND name = 'theirs'"},
	}
	for what, w := range writers {
		type moment struct {
			at int
			// open keeps the other session's transaction open until the undo waits for it, or has ended.
			open bool
		}
		moments := map[string]moment{
			"as the row is read, and has it still": {at: writes[w.write-1] + 2, open: r.ID != ""},
			"between the row's read and its write": {at: writes[w.write]},
		}
		if strings.HasPrefix(w.kept, kids) {
			// What the undo counts must not be what it saw as it began.
			moments["before an earlier row is written"] = moment{at: writes[w.write-1]}
		}
		for when, c := range moments {
			t.Run("another session "+what+", "+when, func(t *testing.T) {
				backs := commit(t)
				var other engine.EditTx
				var undoing atomic.Value
				undone, ended := make(chan struct{}), make(chan struct{})
				// until returns once what is done, or once the session of id waits for a lock.
				until := func(done <-chan struct{}, id func() any) {
					for ; ; time.Sleep(pause) {
						select {
						case <-done:
							return
						default:
						}
						if id, ok := id().(string); ok && id != "" && waits(id) {
							return
						}
					}
				}
				var changed int64
				var refused error
				write := func(wrote func()) {
					defer other.Rollback()
					var counts []int64
					counts, refused = other.ExecData(ctx, []engine.DataStatement{{SQL: w.sql, Args: []any{w.id}}})
					wrote()
					if refused == nil {
						changed, refused = counts[0], other.Commit(ctx)
					}
				}
				start := func() (id string, err error) {
					begin := db.EditTx
					if r.Writer != nil {
						begin = r.Writer
					}
					if other, err = begin(ctx); err != nil {
						return "", err
					}
					if id, err = idOf(other); err == nil {
						err = other.ForEdit(ctx)
					}
					if err != nil {
						other.Rollback()
					}
					return id, err
				}
				step, late := 0, false
				stop := func(string) {
					if step++; step != c.at+1 {
						return
					}
					id, err := start()
					if err != nil {
						if late = r.Writer != nil; !late {
							t.Error(err)
						}
						close(ended)
						return
					}
					through, wrote := ended, make(chan struct{})
					if c.open {
						through = wrote
					}
					go func() {
						defer close(ended)
						write(func() {
							close(wrote)
							if c.open && refused == nil {
								until(undone, undoing.Load)
							}
						})
					}()
					until(through, func() any { return id })
				}
				begun := func(tx engine.EditTx) error {
					id, err := idOf(tx)
					undoing.Store(id)
					return err
				}
				_, undoErr := undo.Apply(ctx, stepped{db, begun, stop}, r.Schema, name, engine.Changes{}, nil, backs)
				close(undone)
				<-ended
				if late {
					if _, err := start(); err != nil {
						t.Fatal(err)
					}
					write(func() {})
				}
				if refused == nil && changed == 1 && Value(t, watcher, "SELECT COUNT(*) FROM "+w.kept) != "1" {
					t.Errorf("before %q the other session's write was kept, and the undo lost it: %v", steps[c.at], undoErr)
				}
			})
		}
	}
}
