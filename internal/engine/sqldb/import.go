package sqldb

import (
	"context"
	"database/sql"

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
	full  string
	rows  uint64
	ended bool
}

// ImportSpec is how one import's statements are built where the dialect alone cannot say: Firebird's casts each
// parameter to its column's type, and bounds a statement's rows by their bytes.
type ImportSpec struct {
	// InsertRows replaces the dialect's where it is set.
	InsertRows func(rows [][]string) string
	// Batch is the most rows a statement holds.
	Batch int
}

// Import opens a transaction on a connection of its own for rows of a value per column of schema.name. Waiting for
// the connection is bounded by ctx; the transaction is not, and lasts until the import ends.
func (r *Runner) Import(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	if len(columns) == 0 {
		return nil, engine.ErrNoImportColumns
	}
	return r.ImportWith(ctx, schema, name, columns, ImportSpec{Batch: max(1, min(importBatch, r.kit.MaxParams/len(columns)))})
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
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	batch := max(1, spec.Batch)
	full := dialect.InsertSQL(rel, columns, batch)
	return &importer{dialect: dialect, save: r.savepoint(importSavepoint), conn: conn, tx: tx, rel: rel, columns: columns, batch: batch, full: full}, nil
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
	return i.finish(i.tx.Commit())
}

func (i *importer) Rollback() {
	if !i.ended {
		_ = i.end(nil)
	}
}

// end rolls the import back and returns err.
func (i *importer) end(err error) error {
	_ = i.finish(i.tx.Rollback())
	return err
}

func (i *importer) finish(err error) error {
	i.ended = true
	_ = i.conn.Close()
	return err
}
