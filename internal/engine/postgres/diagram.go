package postgres

import (
	"context"
	"slices"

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
	rows, err := d.pool.Query(ctx, diagramColumnsSQL, schema)
	if err != nil {
		return nil, err
	}
	var columns []engine.DiagramColumn
	for rows.Next() {
		var c engine.DiagramColumn
		if err := rows.Scan(&c.Table, &c.Name, &c.Type, &c.Nullable, &c.PrimaryKey); err != nil {
			rows.Close()
			return nil, err
		}
		if slices.Contains(hidden[schema+"."+c.Table], c.Name) {
			c = engine.DiagramColumn{Table: c.Table}
		}
		columns = append(columns, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = d.pool.Query(ctx, diagramKeysSQL, schema)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []engine.DiagramKey
	for rows.Next() {
		var k engine.DiagramKey
		if err := rows.Scan(&k.Name, &k.Table, &k.Columns, &k.RefSchema, &k.RefTable, &k.Referenced); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return engine.BuildDiagram(schema, columns, keys), nil
}
