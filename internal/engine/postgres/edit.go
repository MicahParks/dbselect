package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/MicahParks/dbselect/internal/engine"
)

// rowKeySQL is the primary key, else the unique index of fewest columns that holds every row: valid, not partial,
// no expression, and no key column that takes NULL. An index's INCLUDE columns are not its key.
const rowKeySQL = `
SELECT a.attname
FROM (
  SELECT i.indrelid, i.indkey, i.indnkeyatts
  FROM pg_catalog.pg_index i
  JOIN pg_catalog.pg_class c ON c.oid = i.indrelid
  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_catalog.pg_class ic ON ic.oid = i.indexrelid
  WHERE n.nspname = $1 AND c.relname = $2
    AND (i.indisprimary OR (
      i.indisunique AND i.indisvalid AND i.indpred IS NULL AND i.indexprs IS NULL
      AND NOT EXISTS (
        SELECT FROM unnest(i.indkey::int2[]) WITH ORDINALITY u(attnum, ord)
        JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = u.attnum
        WHERE u.ord <= i.indnkeyatts AND NOT a.attnotnull)))
  ORDER BY i.indisprimary DESC, i.indnkeyatts, ic.relname
  LIMIT 1
) k
JOIN unnest(k.indkey::int2[]) WITH ORDINALITY u(attnum, ord) ON u.ord <= k.indnkeyatts
JOIN pg_catalog.pg_attribute a ON a.attrelid = k.indrelid AND a.attnum = u.attnum
ORDER BY u.ord`

// rowKey is the columns an edit finds a row by, or none.
func (d *DB) rowKey(ctx context.Context, schema, name string) ([]string, error) {
	rows, err := d.pool.Query(ctx, rowKeySQL, schema, name)
	if err != nil {
		return nil, fmt.Errorf("failed to look up the row key: %w", err)
	}
	columns, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("failed to look up the row key: %w", err)
	}
	return columns, nil
}

// needRowKey is rowKey, refusing a relation that has none.
func (d *DB) needRowKey(ctx context.Context, schema, name string) ([]string, error) {
	key, err := d.rowKey(ctx, schema, name)
	if err == nil && len(key) == 0 {
		err = fmt.Errorf("%w: %s.%s", engine.ErrNoRowKey, schema, name)
	}
	return key, err
}

// numbersSQL is a relation's columns of numbers, a domain's by its base type.
const numbersSQL = `
SELECT a.attname
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
WHERE n.nspname = $1 AND c.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped AND t.typcategory = 'N'`

func (d *DB) Plan(ctx context.Context, schema, name string, c engine.Changes) ([]engine.Statement, error) {
	var key []string
	if c.NeedsKey() {
		var err error
		if key, err = d.needRowKey(ctx, schema, name); err != nil {
			return nil, err
		}
	}
	rows, err := d.pool.Query(ctx, numbersSQL, schema, name)
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	numbers, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	return dialect.WithNumbers(numbers).Changes(ident(schema, name), key, c)
}

func (d *DB) Apply(ctx context.Context, stmts []engine.Statement) error {
	if len(stmts) == 0 {
		return errors.New("nothing to change")
	}
	return d.inTx(ctx, func(pc *pgconn.PgConn) error {
		return d.run(ctx, pc, stmts)
	})
}

// inTx runs fn on one connection inside a transaction, committed when fn returns nil.
func (d *DB) inTx(ctx context.Context, fn func(pc *pgconn.PgConn) error) error {
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("failed to acquire connection: %w", err)
	}
	defer conn.Release()
	tx, err := d.begin(ctx, conn)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(conn.Conn().PgConn()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// run requires each statement to change exactly one row.
func (d *DB) run(ctx context.Context, pc *pgconn.PgConn, stmts []engine.Statement) error {
	for _, st := range stmts {
		_, tag, err := d.readAll(ctx, pc, st.SQL, cellArgs(st.Args))
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("%s matched %d rows instead of one, so nothing was changed", st.Display, tag.RowsAffected())
		}
	}
	return nil
}
