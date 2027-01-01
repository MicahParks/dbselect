package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.Partitioned = (*PostgreSQL)(nil)

// policySQL is whether row-level security holds for this login on a table, unless a policy lets it read every row and
// no restrictive one takes any away.
const policySQL = `
WITH mine AS (
  SELECT p.polrelid, p.polpermissive, pg_catalog.pg_get_expr(p.polqual, p.polrelid) = 'true' AS every
  FROM pg_catalog.pg_policy p
  WHERE p.polcmd IN ('r', '*')
    AND EXISTS (SELECT FROM pg_catalog.unnest(p.polroles) r (oid) WHERE r.oid = 0 OR pg_catalog.pg_has_role(r.oid, 'USAGE'))
)
SELECT pg_catalog.row_security_active(c.oid) AND (
  NOT EXISTS (SELECT FROM mine m WHERE m.polrelid = c.oid AND m.polpermissive AND m.every)
  OR EXISTS (SELECT FROM mine m WHERE m.polrelid = c.oid AND NOT m.polpermissive AND m.every IS NOT TRUE))
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2`

func (d *PostgreSQL) hidden(ctx context.Context, schema, name string) (string, error) {
	var hides bool
	if err := d.pool.QueryRow(ctx, policySQL, schema, name).Scan(&hides); err != nil {
		return "", fmt.Errorf("failed to read the table's row-level security: %w", err)
	}
	if hides {
		return "row-level security may hide some of its rows from this login", nil
	}
	return "", nil
}

// partitionTriggersSQL is the triggers a partitioned table's partitions have and it does not: one of its own is on
// each of them too, by the same name.
const partitionTriggersSQL = `
WITH RECURSIVE below AS (
  SELECT c.oid, c.relname, c.oid AS top
  FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind = 'p'
  UNION ALL
  SELECT c.oid, c.relname, b.top
  FROM below b JOIN pg_catalog.pg_inherits i ON i.inhparent = b.oid JOIN pg_catalog.pg_class c ON c.oid = i.inhrelid
)
SELECT b.relname || '.' || t.tgname
FROM below b JOIN pg_catalog.pg_trigger t ON t.tgrelid = b.oid
WHERE b.oid <> b.top AND NOT t.tgisinternal AND t.tgenabled <> 'D'
  AND NOT EXISTS (SELECT FROM pg_catalog.pg_trigger o WHERE o.tgrelid = b.top AND o.tgname = t.tgname AND NOT o.tgisinternal)
ORDER BY 1`

func (d *PostgreSQL) partitionTriggers(ctx context.Context, schema, name string) ([]string, error) {
	rows, err := d.pool.Query(ctx, partitionTriggersSQL, schema, name)
	if err != nil {
		return nil, fmt.Errorf("failed to read the triggers of the table's partitions: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("failed to read the triggers of the table's partitions: %w", err)
	}
	return out, nil
}

const partitionsSQL = `
WITH RECURSIVE up AS (
  SELECT c.relname, i.inhparent
  FROM pg_catalog.pg_class c
  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_catalog.pg_inherits i ON i.inhrelid = c.oid
  WHERE n.nspname = $1 AND c.relispartition AND c.relkind IN ('r', 'p', 'f')
  UNION ALL
  SELECT u.relname, i.inhparent
  FROM up u JOIN pg_catalog.pg_class c ON c.oid = u.inhparent AND c.relispartition JOIN pg_catalog.pg_inherits i ON i.inhrelid = c.oid
)
SELECT u.relname, n.nspname, c.relname, pg_catalog.pg_get_partkeydef(c.oid)
FROM up u
JOIN pg_catalog.pg_class c ON c.oid = u.inhparent AND NOT c.relispartition
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace`

func (d *PostgreSQL) Partitions(ctx context.Context, schema string) (map[string]engine.PartitionOf, error) {
	out := map[string]engine.PartitionOf{}
	err := d.each(ctx, partitionsSQL, schema, func(row pgx.CollectableRow) error {
		var name string
		var of engine.PartitionOf
		err := row.Scan(&name, &of.Schema, &of.Table, &of.Key)
		out[name] = of
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read which tables are partitions: %w", err)
	}
	return out, nil
}
