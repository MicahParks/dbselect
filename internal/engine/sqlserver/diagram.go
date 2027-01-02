package sqlserver

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const diagramColumnsSQL = `
SELECT t.name, c.name, TYPE_NAME(c.user_type_id), CAST(c.is_nullable AS INT),
       CASE WHEN EXISTS (SELECT 1 FROM sys.indexes i
                         JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
                         WHERE i.object_id = t.object_id AND i.is_primary_key = 1 AND ic.column_id = c.column_id)
            THEN 1 ELSE 0 END
FROM sys.objects t
JOIN sys.columns c ON c.object_id = t.object_id
WHERE t.type = 'U' AND t.schema_id = SCHEMA_ID(@p1)
ORDER BY t.name, c.column_id`

const diagramKeysSQL = `
SELECT fk.name, OBJECT_NAME(fk.parent_object_id), COL_NAME(fkc.parent_object_id, fkc.parent_column_id),
       OBJECT_SCHEMA_NAME(fkc.referenced_object_id), OBJECT_NAME(fkc.referenced_object_id),
       COL_NAME(fkc.referenced_object_id, fkc.referenced_column_id)
FROM sys.foreign_keys fk
JOIN sys.foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
WHERE fk.schema_id = SCHEMA_ID(@p1)
ORDER BY OBJECT_NAME(fk.parent_object_id), fk.name, fkc.constraint_column_id`

var _ engine.SchemaDiagrammer = (*DB)(nil)

// SchemaDiagram reads a schema's tables and foreign keys from the catalog views.
func (d *DB) SchemaDiagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
	return again(func() (*dbselectv1.SchemaDiagram, error) { return d.diagram(ctx, schema) })
}

func (d *DB) diagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
	columns, err := sqldb.DiagramColumns(ctx, d.db, diagramColumnsSQL, schema)
	if err != nil {
		return nil, err
	}
	keys, err := sqldb.DiagramKeys(ctx, d.db, diagramKeysSQL, schema)
	if err != nil {
		return nil, err
	}
	return engine.BuildDiagram(schema, columns, keys), nil
}
