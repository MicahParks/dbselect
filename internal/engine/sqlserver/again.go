package sqlserver

import (
	"context"
	"database/sql"
	"errors"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const (
	deadlockVictim = 1205
	// mostReads is how often a read is run before its deadlock is reported.
	mostReads = 5
)

// again runs a read that is in no transaction. SQL Server picks a read of its catalog as the victim of a deadlock with
// other sessions' changes to the schema, asking that it be run again.
func again[T any](read func() (T, error)) (T, error) {
	out, err := read()
	for reads := 1; deadlocked(err) && reads < mostReads; reads++ {
		out, err = read()
	}
	return out, err
}

func deadlocked(err error) bool {
	var refused mssql.Error
	return errors.As(err, &refused) && refused.Number == deadlockVictim
}

// each reads a query of the pool's, again after a deadlock that came before its first row. What fn did with rows before
// one that came later stays: a caller that can forget it reads all of it again.
func (d *DB) each(ctx context.Context, query string, args []any, fn func(rows *sql.Rows) error) error {
	return eachAgain(fn, func(fn func(*sql.Rows) error) error { return sqldb.Each(ctx, d.db, query, args, fn) })
}

func eachAgain(fn func(*sql.Rows) error, read func(fn func(*sql.Rows) error) error) error {
	for reads := 1; ; reads++ {
		given := false
		err := read(func(rows *sql.Rows) error {
			given = true
			return fn(rows)
		})
		if given || !deadlocked(err) || reads == mostReads {
			return err
		}
	}
}

// oneRow is a query of the pool's for one row, read by Scan.
type oneRow struct {
	ctx   context.Context
	db    *sql.DB
	query string
	args  []any
}

func (d *DB) row(ctx context.Context, query string, args ...any) oneRow {
	return oneRow{ctx, d.db, query, args}
}

func (r oneRow) Scan(dest ...any) error {
	_, err := again(func() (struct{}, error) {
		return struct{}{}, r.db.QueryRowContext(r.ctx, r.query, r.args...).Scan(dest...)
	})
	return err
}
