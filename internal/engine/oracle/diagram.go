package oracle

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// diagramColumnsSQL lists the columns of the tables the catalog lists (relationsSQL), less those Oracle made.
const diagramColumnsSQL = `
SELECT c.table_name, c.column_name, c.data_type, CASE c.nullable WHEN 'Y' THEN 1 ELSE 0 END,
       CASE WHEN p.column_name IS NULL THEN 0 ELSE 1 END
FROM sys.all_tab_cols c
JOIN sys.all_tables t ON t.owner = c.owner AND t.table_name = c.table_name
LEFT JOIN (SELECT kc.table_name, kc.column_name
           FROM sys.all_constraints k
           JOIN sys.all_cons_columns kc ON kc.owner = k.owner AND kc.constraint_name = k.constraint_name
           WHERE k.owner = :1 AND k.constraint_type = 'P') p ON p.table_name = c.table_name AND p.column_name = c.column_name
WHERE c.owner = :2 AND (c.hidden_column = 'NO' OR c.user_generated = 'YES') AND t.nested = 'NO' AND t.secondary = 'N' AND t.dropped = 'NO'
  AND (t.iot_type IS NULL OR t.iot_type = 'IOT')
  AND NOT EXISTS (SELECT 1 FROM sys.all_mviews m WHERE m.owner = t.owner AND m.mview_name = t.table_name)
ORDER BY c.table_name, c.column_id NULLS LAST, c.internal_column_id`

const diagramKeysSQL = `
SELECT c.constraint_name, c.table_name, cc.column_name, rc.owner, rc.table_name, rc.column_name
FROM sys.all_constraints c
JOIN sys.all_cons_columns cc ON cc.owner = c.owner AND cc.constraint_name = c.constraint_name AND cc.table_name = c.table_name
JOIN sys.all_cons_columns rc ON rc.owner = c.r_owner AND rc.constraint_name = c.r_constraint_name AND rc.position = cc.position
WHERE c.owner = :1 AND c.constraint_type = 'R' AND c.table_name NOT LIKE 'BIN$%'
ORDER BY c.table_name, c.constraint_name, cc.position`

var _ engine.SchemaDiagrammer = (*DB)(nil)

// SchemaDiagram reads a user's tables and foreign keys from the ALL_ dictionary views.
func (d *DB) SchemaDiagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
	var out *dbselectv1.SchemaDiagram
	err := d.catalog(ctx, func(q querier) error {
		columns, err := sqldb.DiagramColumns(ctx, q, diagramColumnsSQL, schema, schema)
		if err != nil {
			return err
		}
		keys, err := sqldb.DiagramKeys(ctx, q, diagramKeysSQL, schema)
		out = engine.BuildDiagram(schema, columns, keys)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
