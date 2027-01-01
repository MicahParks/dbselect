package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"time"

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
	tx      *sql.Tx
	rel     string
	columns []string
	batch   int
	// full is the statement of a whole batch, which most are.
	full string
	// restore puts the connection's session back.
	restore []string
	kept    bool
	left    engine.RowRange
	rows    uint64
	ended   bool
}

var _ engine.Leaver = (*importer)(nil)

// importRestore bounds putting a session back after an import.
const importRestore = 5 * time.Second

// ImportSpec is how one import's statements are built where the dialect alone cannot say: Firebird's casts each
// parameter to its column's type, and bounds a statement's rows by their bytes.
type ImportSpec struct {
	// InsertRows replaces the dialect's where it is set.
	InsertRows func(rows [][]string) string
	// Batch is the most rows a statement holds: where it is 0, as many as the kit's parameter limit allows.
	Batch int
	// Session are statements run on the connection before its transaction, and Restore those that put it back.
	Session, Restore []string
	// Kept is a table without transactions, which keeps each row as it is inserted. They go one a statement, so that
	// the rows in the table are known however the import ends.
	Kept bool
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
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	for _, statement := range spec.Session {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			restoreSession(conn, spec.Restore)
			_ = conn.Close()
			return nil, err
		}
	}
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		restoreSession(conn, spec.Restore)
		_ = conn.Close()
		return nil, err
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
		full: dialect.InsertSQL(rel, columns, batch), restore: spec.Restore, kept: spec.Kept,
	}, nil
}

// restoreSession puts a pooled connection's session back, and gives up one that cannot be.
func restoreSession(conn *sql.Conn, statements []string) {
	ctx, cancel := context.WithTimeout(context.Background(), importRestore)
	defer cancel()
	for _, statement := range statements {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			return
		}
	}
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
	for len(rows) > 0 {
		batch := rows[:min(len(rows), i.batch)]
		if err := i.insertBatch(ctx, batch); err != nil {
			return i.end(err)
		}
		i.rows += uint64(len(batch))
		rows = rows[len(batch):]
	}
	return nil
}

// insertBatch inserts rows in one statement. When the database refuses it, the error does not say which row was
// at fault: the statement is taken back and its rows are inserted one at a time until one is refused.
func (i *importer) insertBatch(ctx context.Context, rows []*dbselectv1.Row) error {
	if _, err := i.tx.ExecContext(ctx, i.save.Set); err != nil {
		return err
	}
	err := i.insert(ctx, rows)
	if err == nil {
		if i.save.Release != "" {
			_, err = i.tx.ExecContext(ctx, i.save.Release)
		}
		return err
	}
	if ctx.Err() != nil {
		return err
	}
	// A database that ended the transaction itself, as on a deadlock, has no savepoint left. Rows inserted now
	// would be kept one by one.
	if _, gone := i.tx.ExecContext(ctx, i.save.RollbackTo); gone != nil {
		return err
	}
	if i.kept {
		return &engine.RowError{Row: i.rows + 1, Err: err}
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

func (i *importer) insert(ctx context.Context, rows []*dbselectv1.Row) error {
	args := make([]any, 0, len(rows)*len(i.columns))
	for _, row := range rows {
		args = append(args, Args(row.GetCells())...)
	}
	query := i.full
	if len(rows) != i.batch {
		query = i.dialect.InsertSQL(i.rel, i.columns, len(rows))
	}
	_, err := i.tx.ExecContext(ctx, query, args...)
	return err
}

func (i *importer) Commit(context.Context) error {
	if i.ended {
		return engine.ErrImportEnded
	}
	err := i.tx.Commit()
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
	restoreSession(i.conn, i.restore)
	_ = i.conn.Close()
	return err
}
