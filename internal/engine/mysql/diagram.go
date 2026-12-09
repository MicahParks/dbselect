package mysql

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const diagramColumnsSQL = `
SELECT c.TABLE_NAME, c.COLUMN_NAME, c.COLUMN_TYPE,
       CASE WHEN c.IS_NULLABLE = 'YES' THEN 1 ELSE 0 END, CASE WHEN c.COLUMN_KEY = 'PRI' THEN 1 ELSE 0 END
FROM information_schema.COLUMNS c
JOIN information_schema.TABLES t ON t.TABLE_SCHEMA = c.TABLE_SCHEMA AND t.TABLE_NAME = c.TABLE_NAME
WHERE c.TABLE_SCHEMA = ? AND t.TABLE_TYPE = 'BASE TABLE'
ORDER BY c.TABLE_NAME, c.ORDINAL_POSITION`

const diagramKeysSQL = `
SELECT k.CONSTRAINT_NAME, k.TABLE_NAME, k.COLUMN_NAME, k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME, k.REFERENCED_COLUMN_NAME
FROM information_schema.KEY_COLUMN_USAGE k
WHERE k.TABLE_SCHEMA = ? AND k.REFERENCED_TABLE_NAME IS NOT NULL
ORDER BY k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION`

var _ engine.SchemaDiagrammer = (*DB)(nil)

// SchemaDiagram reads a database's tables and foreign keys from information_schema, MySQL's and MariaDB's alike:
// a database is a schema.
func (d *DB) SchemaDiagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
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
