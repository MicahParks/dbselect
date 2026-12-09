package oracle

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// diagramColumnsSQL lists the columns of the tables the catalog lists (relationsSQL), less hidden ones.
const diagramColumnsSQL = `
SELECT c.table_name, c.column_name, c.data_type, CASE c.nullable WHEN 'Y' THEN 1 ELSE 0 END,
       CASE WHEN p.column_name IS NULL THEN 0 ELSE 1 END
FROM all_tab_columns c
JOIN all_tables t ON t.owner = c.owner AND t.table_name = c.table_name
LEFT JOIN (SELECT kc.table_name, kc.column_name
           FROM all_constraints k
           JOIN all_cons_columns kc ON kc.owner = k.owner AND kc.constraint_name = k.constraint_name
           WHERE k.owner = :1 AND k.constraint_type = 'P') p ON p.table_name = c.table_name AND p.column_name = c.column_name
WHERE c.owner = :2 AND t.nested = 'NO' AND t.secondary = 'N' AND t.dropped = 'NO'
  AND (t.iot_type IS NULL OR t.iot_type = 'IOT')
  AND NOT EXISTS (SELECT 1 FROM all_mviews m WHERE m.owner = t.owner AND m.mview_name = t.table_name)
ORDER BY c.table_name, c.column_id`

const diagramKeysSQL = `
SELECT c.constraint_name, c.table_name, cc.column_name, r.owner, r.table_name, rc.column_name
FROM all_constraints c
JOIN all_cons_columns cc ON cc.owner = c.owner AND cc.constraint_name = c.constraint_name AND cc.table_name = c.table_name
JOIN all_constraints r ON r.owner = c.r_owner AND r.constraint_name = c.r_constraint_name
JOIN all_cons_columns rc ON rc.owner = r.owner AND rc.constraint_name = r.constraint_name AND rc.position = cc.position
WHERE c.owner = :1 AND c.constraint_type = 'R' AND c.table_name NOT LIKE 'BIN$%'
ORDER BY c.table_name, c.constraint_name, cc.position`

var _ engine.SchemaDiagrammer = (*DB)(nil)

// SchemaDiagram reads a user's tables and foreign keys from the ALL_ dictionary views.
func (d *DB) SchemaDiagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
	columns, err := sqldb.DiagramColumns(ctx, d.db, diagramColumnsSQL, schema, schema)
	if err != nil {
		return nil, err
	}
	keys, err := sqldb.DiagramKeys(ctx, d.db, diagramKeysSQL, schema)
	if err != nil {
		return nil, err
	}
	return engine.BuildDiagram(schema, columns, keys), nil
}
