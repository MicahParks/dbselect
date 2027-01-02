package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.Filler = (*PostgreSQL)(nil)

type fillConn struct{ *dataConn }

func (d *PostgreSQL) FillWriter(ctx context.Context) (engine.FillWriter, error) {
	c, err := d.dataConn(ctx, "BEGIN ISOLATION LEVEL READ COMMITTED", dataSession)
	if err != nil {
		return nil, err
	}
	return &fillConn{c}, nil
}

func (c *fillConn) FillTable(ctx context.Context, schema, name string, columns []engine.DataColumn) (engine.RowLoad, error) {
	return c.copyInto(ctx, schema, name, columns), nil
}

const deferrableSQL = `
SELECT c.relname, k.conname
FROM pg_catalog.pg_constraint k
JOIN pg_catalog.pg_class c ON c.oid = k.conrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND k.contype = 'f' AND k.condeferrable`

func (d *PostgreSQL) FillRules(ctx context.Context, schema string) (engine.FillRules, error) {
	keys := map[[2]string]bool{}
	err := each(ctx, d.pool, deferrableSQL, []any{schema}, func(row pgx.CollectableRow) error {
		var at [2]string
		err := row.Scan(&at[0], &at[1])
		keys[at] = true
		return err
	})
	if err != nil {
		return engine.FillRules{}, fmt.Errorf("failed to read which foreign keys wait for the commit: %w", err)
	}
	return engine.FillRules{Defer: "SET CONSTRAINTS ALL DEFERRED", Deferrable: engine.DeferrableKeys(keys)}, nil
}
