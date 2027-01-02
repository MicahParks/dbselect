package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// importBatch bounds the rows of one statement where the parameter limit would allow more.
	importBatch = 500
	// importSavepoint is set before each statement, so one the database refuses can be taken back and its rows
	// tried one at a time.
	importSavepoint = "dbselect_import"
)

type importer struct {
	dialect engine.Dialect
	save    Savepoints
	conn    *sql.Conn
	tx      *KeptTx
	rel     string
	columns []string
	batch   int
	// full is the statement of a whole batch, which most are.
	full string
	// own is a table whose statements depend on the values they insert.
	own     bool
	release func(*sql.Conn)
	// stage is nil for an import that inserts every row by parameters.
	stage Stage
	// unstaged is an import whose stage was refused once: the table takes its rows only as parameters, or one by one.
	unstaged bool
	kept     bool
	// exec is the spec's.
	exec func(ctx context.Context, conn *sql.Conn, query string, args []any) (sql.Result, error)
	// keeps are the columns', nil for one that keeps every value whole, and cut what they lost so far.
	keeps []Keep
	cut   engine.Cuts
	left  engine.RowRange
	rows  uint64
	ended bool
}

var (
	_ engine.Leaver = (*importer)(nil)
	_ engine.Cutter = (*importer)(nil)
)

// ImportSpec is how one import's statements are built where the dialect alone cannot say: Firebird's casts each
// parameter to its column's type, and bounds a statement's rows by their bytes.
type ImportSpec struct {
	// InsertRows replaces the dialect's where it is set.
	InsertRows func(rows [][]string) string
	// Batch is the most rows a statement holds: where it is 0, as many as the kit's parameter limit allows.
	Batch int
	// Kept is a MySQL table without transactions, which keeps each row as it is inserted. They go one a statement, in no
	// transaction, so that the rows in the table are known however the import ends.
	Kept bool
	// Stage makes what moves many rows faster than parameters do, before the import's transaction, on its connection and
	// with the dialect that writes its values. It is nil, or makes nil, where the engine or the table has no such way.
	Stage func(ctx context.Context, conn *sql.Conn, dialect engine.Dialect) Stage
	// Exec runs a statement of its rows on its connection, where the engine has more to do than to run it.
	Exec func(ctx context.Context, conn *sql.Conn, query string, args []any) (sql.Result, error)
}

// Stage inserts many rows in one statement through a table of its own, by the engine's bulk protocol.
type Stage interface {
	// Takes reports whether rows go by the stage, in an import that it was refused in or not.
	Takes(rows int, refused bool) bool
	// Insert inserts rows. A *engine.RowError counts from their first, and refuses the import; any other error, once the
	// savepoint before it is rolled back to, has the rows inserted by parameters.
	Insert(ctx context.Context, rows []*dbselectv1.Row) error
	// Drop leaves nothing of the stage on the connection, once the transaction has ended.
	Drop()
}

// Import opens a transaction on a connection of its own for rows of a value per column of schema.name. Waiting for
// the connection is bounded by ctx; the transaction is not, and lasts until the import ends.
func (r *Runner) Import(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	return r.ImportWith(ctx, schema, name, columns, ImportSpec{})
}

// ImportWith is Import with statements spec builds.
func (r *Runner) ImportWith(ctx context.Context, schema, name string, columns []string, spec ImportSpec) (engine.Import, error) {
	if len(columns) == 0 {
		return nil, engine.ErrNoImportColumns
	}
	dialect, err := r.dialectFor(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	if spec.InsertRows != nil {
		dialect.InsertRows = spec.InsertRows
	}
	rel := dialect.Quote(schema, name)
	keeps, types := make([]Keep, len(columns)), make([]string, len(columns))
	if r.kit.Keeps != nil {
		all, err := r.kit.Keeps(ctx, schema, name)
		if err != nil {
			return nil, err
		}
		own := dialect.Value
		dialect.Value = func(column, param string) string {
			if read := all[column].Read; read != nil {
				return read(param)
			}
			if own != nil {
				return own(column, param)
			}
			return param
		}
		for n, c := range columns {
			keeps[n], types[n] = all[c].Keep, all[c].Type
		}
	}
	conn, err := r.ready(ctx)
	if err != nil {
		return nil, err
	}
	var stage Stage
	if spec.Stage != nil {
		stage = spec.Stage(ctx, conn, dialect)
	}
	tx, err := r.BeginKept(context.WithoutCancel(ctx), conn, nil)
	if err != nil {
		r.release(conn)
		return nil, err
	}
	if spec.Kept {
		// A MySQL that replicates by GTID, the default since 9.7, refuses the second write to such a table in a
		// transaction. Ended here, it leaves each statement its own.
		if _, err := tx.ExecContext(ctx, "COMMIT"); err != nil {
			_ = tx.Rollback()
			r.release(conn)
			return nil, err
		}
	}
	batch := spec.Batch
	if batch == 0 {
		batch = max(1, min(importBatch, r.kit.MaxParams/len(columns)))
	}
	if spec.Kept {
		batch = 1
	}
	return &importer{
		dialect: dialect, save: r.savepoint(importSavepoint), conn: conn, tx: tx, rel: rel, columns: columns, batch: batch,
		full: dialect.InsertSQL(rel, columns, batch), own: dialect.OwnValues(columns), release: r.release, kept: spec.Kept,
		keeps: keeps, cut: engine.NewCuts(columns, types), stage: stage, exec: spec.Exec,
	}, nil
}

func (i *importer) Insert(ctx context.Context, rows []*dbselectv1.Row) error {
	if i.ended {
		return engine.ErrImportEnded
	}
	if err := engine.ImportWidth(rows, len(i.columns), i.rows+1); err != nil {
		return i.end(err)
	}
	if err := i.dialect.CheckBytes(i.columns, rows, i.rows+1); err != nil {
		return i.end(err)
	}
	if err := i.dialect.SendRows(i.columns, rows, i.rows+1); err != nil {
		return i.end(err)
	}
	staged := i.stage != nil && i.stage.Takes(len(rows), i.unstaged)
	if staged {
		if err := i.check(rows); err != nil {
			return i.end(err)
		}
		done, err := i.insertStaged(ctx, rows)
		if err != nil {
			return i.end(err)
		}
		if done {
			i.rows += uint64(len(rows))
			return nil
		}
	}
	for len(rows) > 0 {
		batch := rows[:min(len(rows), i.batch)]
		if !staged {
			if err := i.check(batch); err != nil {
				return i.end(err)
			}
		}
		if err := i.insertBatch(ctx, batch); err != nil {
			return i.end(err)
		}
		i.rows += uint64(len(batch))
		rows = rows[len(batch):]
	}
	return nil
}

// insertStaged reports whether the stage inserted rows. Where the database refused them the inserts by parameters find the
// row at fault.
func (i *importer) insertStaged(ctx context.Context, rows []*dbselectv1.Row) (bool, error) {
	takenBack, err := i.try(ctx, func() error { return i.stage.Insert(ctx, rows) })
	var refused *engine.RowError
	if errors.As(err, &refused) {
		return false, &engine.RowError{Row: i.rows + refused.Row, Err: refused.Err}
	}
	if takenBack {
		i.unstaged = true
		return false, nil
	}
	return err == nil, err
}

// try runs insert behind a savepoint, and reports one that failed and was taken back, so that the import goes on.
func (i *importer) try(ctx context.Context, insert func() error) (takenBack bool, err error) {
	if _, err := i.tx.ExecContext(ctx, i.save.Set); err != nil {
		return false, err
	}
	if err = insert(); err == nil {
		if i.save.Release != "" {
			_, err = i.tx.ExecContext(ctx, i.save.Release)
		}
		return false, err
	}
	if ctx.Err() != nil {
		return false, err
	}
	// A database that ended the transaction itself, as on a deadlock, has no savepoint left. Rows inserted now
	// would be kept one by one.
	_, gone := i.tx.ExecContext(ctx, i.save.RollbackTo)
	return gone == nil, err
}

// insertBatch inserts rows in one statement. When the database refuses it, the error does not say which row was
// at fault: the statement is taken back and its rows are inserted one at a time until one is refused.
func (i *importer) insertBatch(ctx context.Context, rows []*dbselectv1.Row) error {
	if i.kept {
		return i.insertKept(ctx, rows)
	}
	takenBack, err := i.try(ctx, func() error { return i.insert(ctx, rows) })
	if !takenBack {
		return err
	}
	for n := range rows {
		if one := i.insert(ctx, rows[n:n+1]); one != nil {
			if ctx.Err() != nil {
				return one
			}
			return &engine.RowError{Row: i.rows + uint64(n) + 1, Err: one}
		}
	}
	return err
}

// insertKept inserts a row that is kept at once. An error is the row's where the connection still answers after it.
func (i *importer) insertKept(ctx context.Context, rows []*dbselectv1.Row) error {
	err := i.insert(ctx, rows)
	if err == nil || ctx.Err() != nil {
		return err
	}
	if _, gone := i.tx.ExecContext(ctx, i.save.Set); gone != nil {
		return err
	}
	return &engine.RowError{Row: i.rows + 1, Err: err}
}

// check refuses a row with a value its column would hold as another one, and counts those it keeps less of.
func (i *importer) check(rows []*dbselectv1.Row) error {
	for n, keep := range i.keeps {
		if keep == nil {
			continue
		}
		for r, row := range rows {
			c := row.GetCells()[n]
			if c.GetIsNull() {
				continue
			}
			at := i.rows + uint64(r) + 1
			loss, err := keep(c.GetText())
			if err != nil {
				return &engine.RowError{Row: at, Err: fmt.Errorf("%s: %w", i.columns[n], err)}
			}
			if loss.Cut {
				i.cut.Add(n, at)
			}
		}
	}
	return nil
}

// Cut are the columns that keep less of some values than the file has.
func (i *importer) Cut() []*dbselectv1.CutValues {
	return i.cut.Values()
}

func (i *importer) insert(ctx context.Context, rows []*dbselectv1.Row) error {
	args := make([]any, 0, len(rows)*len(i.columns))
	for _, row := range rows {
		args = append(args, Args(row.GetCells())...)
	}
	query := i.full
	switch {
	case i.own:
		query = i.dialect.InsertRowsSQL(i.rel, i.columns, rows)
	case len(rows) != i.batch:
		query = i.dialect.InsertSQL(i.rel, i.columns, len(rows))
	}
	if i.exec != nil {
		_, err := i.exec(ctx, i.conn, query, args)
		return err
	}
	_, err := i.tx.ExecContext(ctx, query, args...)
	return err
}

func (i *importer) Commit(ctx context.Context) error {
	if i.ended {
		return engine.ErrImportEnded
	}
	err := i.tx.Commit(ctx)
	if err != nil {
		// One whose time was over before it was sent leaves the transaction, which holds the connection.
		_ = i.tx.Rollback()
	}
	if err != nil && i.kept {
		i.left = engine.RowRange{First: 1, Last: i.rows}
	}
	return i.finish(err)
}

func (i *importer) Rollback() {
	if !i.ended {
		_ = i.end(nil)
	}
}

func (i *importer) Left() engine.RowRange {
	return i.left
}

// end rolls the import back and returns err.
func (i *importer) end(err error) error {
	if i.kept {
		last := i.rows
		var refused *engine.RowError
		if err != nil && !errors.As(err, &refused) {
			// The row sent last has no answer.
			last++
		}
		i.left = engine.RowRange{First: 1, Last: last}
	}
	_ = i.finish(i.tx.Rollback())
	return err
}

func (i *importer) finish(err error) error {
	i.ended = true
	if i.stage != nil {
		i.stage.Drop()
	}
	i.release(i.conn)
	return err
}
