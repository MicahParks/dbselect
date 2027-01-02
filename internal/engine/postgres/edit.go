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
        SELECT FROM pg_catalog.unnest(i.indkey::int2[]) WITH ORDINALITY u(attnum, ord)
        JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = u.attnum
        WHERE u.ord <= i.indnkeyatts AND NOT a.attnotnull)))
  ORDER BY i.indisprimary DESC, i.indnkeyatts, ic.relname
  LIMIT 1
) k
JOIN pg_catalog.unnest(k.indkey::int2[]) WITH ORDINALITY u(attnum, ord) ON u.ord <= k.indnkeyatts
JOIN pg_catalog.pg_attribute a ON a.attrelid = k.indrelid AND a.attnum = u.attnum
ORDER BY u.ord`

// rowKey is the columns an edit finds a row by, or none.
func (d *DB) rowKey(ctx context.Context, schema, name string) ([]string, error) {
	rows, _ := d.pool.Query(ctx, rowKeySQL, schema, name)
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

func (d *DB) Plan(ctx context.Context, schema, name string, c engine.Changes) ([]engine.Statement, error) {
	var key []string
	if c.NeedsKey() {
		var err error
		if key, err = d.needRowKey(ctx, schema, name); err != nil {
			return nil, err
		}
	}
	columns, err := d.heldColumns(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	if err := d.keepsWhole(ctx, columns, c); err != nil {
		return nil, err
	}
	var numbers []string
	for _, column := range columns {
		if column.number {
			numbers = append(numbers, column.name)
		}
	}
	return d.dialect().WithNumbers(numbers).WithLoose(looseOf(columns)).Changes(ident(schema, name), key, c)
}

func (d *DB) Apply(ctx context.Context, stmts []engine.Statement) error {
	if len(stmts) == 0 {
		return errors.New("nothing to change")
	}
	return d.inTx(ctx, func(tx pgx.Tx) error {
		return d.run(ctx, tx.Conn().PgConn(), stmts)
	})
}

// within runs fn in a transaction on one connection, rolled back unless fn commits it.
func (d *DB) within(ctx context.Context, fn func(tx pgx.Tx) error) error {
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
	return fn(tx)
}

// inTx is within, committed when fn returns nil.
func (d *DB) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return d.within(ctx, func(tx pgx.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		return commitTx(ctx, tx)
	})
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
