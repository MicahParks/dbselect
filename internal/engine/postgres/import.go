package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// importBatch is how many rows are sent before their results are read.
	importBatch = 500
	// importCleanup bounds ending an import, which the request that began it does not.
	importCleanup = 10 * time.Second
)

// importer inserts each row with the unnamed prepared statement, a batch of them in one round trip. The server
// answers in order and stops at the first row it refuses, so the row is known without a savepoint: a transaction
// with many subtransactions slows every other session's snapshots. Unnamed, it is the transaction's alone, and goes
// with the next statement parsed: a statement prepared by name would stay on the server's connection, which a
// pooler in transaction mode lends to other clients after the commit.
type importer struct {
	conn    *pgxpool.Conn
	tx      pgx.Tx
	columns int
	rows    uint64
	kept    uint64
	ended   bool
}

var _ engine.Keeper = (*importer)(nil)

// BeginImport opens a transaction on a connection of its own. Preparing its statement is where an unknown table
// or column is refused.
func (d *DB) BeginImport(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	if len(columns) == 0 {
		return nil, engine.ErrNoImportColumns
	}
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire connection: %w", err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		conn.Release()
		return nil, err
	}
	i := &importer{conn: conn, tx: tx, columns: len(columns)}
	if _, err := i.pc().Prepare(ctx, "", dialect.InsertSQL(ident(schema, name), columns, 1), nil); err != nil {
		return nil, i.end(err)
	}
	return i, nil
}

func (i *importer) pc() *pgconn.PgConn {
	return i.conn.Conn().PgConn()
}

func (i *importer) Insert(ctx context.Context, rows []*dbselectv1.Row) error {
	if i.ended {
		return engine.ErrImportEnded
	}
	if err := engine.ImportWidth(rows, i.columns, i.rows+1); err != nil {
		return i.end(err)
	}
	for len(rows) > 0 {
		sent := rows[:min(len(rows), importBatch)]
		batch := &pgconn.Batch{}
		for _, row := range sent {
			batch.ExecPrepared("", cellArgs(row.GetCells()), nil, nil)
		}
		results := i.pc().ExecBatch(ctx, batch)
		taken := uint64(0)
		for results.NextResult() {
			tag, err := results.ResultReader().Close()
			if err != nil {
				break
			}
			taken++
			i.kept += uint64(tag.RowsAffected())
		}
		if err := results.Close(); err != nil {
			if ctx.Err() != nil {
				return i.end(err)
			}
			return i.end(&engine.RowError{Row: i.rows + taken + 1, Err: err})
		}
		i.rows += uint64(len(sent))
		rows = rows[len(sent):]
	}
	return nil
}

// Kept is what the server counted: a BEFORE INSERT trigger that returns NULL skips its row, or has put it in another
// table, as a rule can.
func (i *importer) Kept() uint64 {
	return i.kept
}

func (i *importer) Commit(ctx context.Context) error {
	if i.ended {
		return engine.ErrImportEnded
	}
	err := i.tx.Commit(ctx)
	i.finish()
	return err
}

func (i *importer) Rollback() {
	if !i.ended {
		_ = i.end(nil)
	}
}

// end rolls the import back and returns err.
func (i *importer) end(err error) error {
	ctx, cancel := context.WithTimeout(context.Background(), importCleanup)
	defer cancel()
	_ = i.tx.Rollback(ctx)
	i.finish()
	return err
}

// finish gives the connection back to the pool.
func (i *importer) finish() {
	i.ended = true
	i.conn.Release()
}
