package postgres

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// diagramColumnsSQL lists a schema's tables' columns, less a partition's, which its parent stands for. A table of no
// columns is one row with an empty column name.
const diagramColumnsSQL = `
SELECT c.relname, COALESCE(a.attname, ''), COALESCE(pg_catalog.format_type(a.atttypid, a.atttypmod), ''),
       COALESCE(NOT a.attnotnull, false), COALESCE(a.attnum = ANY (p.conkey), false)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
LEFT JOIN pg_catalog.pg_constraint p ON p.conrelid = c.oid AND p.contype = 'p'
WHERE n.nspname = $1 AND c.relkind IN ('r', 'p') AND c.relispartition IS NOT TRUE
ORDER BY c.relname, a.attnum`

const diagramKeysSQL = `
SELECT con.conname, c.relname,
       ARRAY(SELECT a.attname FROM pg_catalog.unnest(con.conkey) WITH ORDINALITY k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.attnum ORDER BY k.ord),
       rn.nspname, r.relname,
       ARRAY(SELECT a.attname FROM pg_catalog.unnest(con.confkey) WITH ORDINALITY k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = k.attnum ORDER BY k.ord)
FROM pg_catalog.pg_constraint con
JOIN pg_catalog.pg_class c ON c.oid = con.conrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_class r ON r.oid = con.confrelid
JOIN pg_catalog.pg_namespace rn ON rn.oid = r.relnamespace
WHERE con.contype = 'f' AND n.nspname = $1 AND c.relispartition IS NOT TRUE
ORDER BY c.relname, con.conname`

var _ engine.SchemaDiagrammer = (*DB)(nil)

// SchemaDiagram reads a schema's tables and foreign keys from the system catalogs in two queries, CockroachDB's
// hidden columns left out as its catalog leaves them, a table of hidden columns alone kept with none.
func (d *DB) SchemaDiagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
	hidden, err := d.hiddenColumns(ctx)
	if err != nil {
		return nil, err
	}
	var columns []engine.DiagramColumn
	err = each(ctx, d.pool, diagramColumnsSQL, []any{schema}, func(row pgx.CollectableRow) error {
		var c engine.DiagramColumn
		if err := row.Scan(&c.Table, &c.Name, &c.Type, &c.Nullable, &c.PrimaryKey); err != nil {
			return err
		}
		if slices.Contains(hidden[schema+"."+c.Table], c.Name) {
			c = engine.DiagramColumn{Table: c.Table}
		}
		columns = append(columns, c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	var keys []engine.DiagramKey
	err = each(ctx, d.pool, diagramKeysSQL, []any{schema}, func(row pgx.CollectableRow) error {
		var k engine.DiagramKey
		err := row.Scan(&k.Name, &k.Table, &k.Columns, &k.RefSchema, &k.RefTable, &k.Referenced)
		keys = append(keys, k)
		return err
	})
	if err != nil {
		return nil, err
	}
	return engine.BuildDiagram(schema, columns, keys), nil
}
