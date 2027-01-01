package sqlserver

import (
	"context"
	"fmt"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// referencingSQL lists the foreign keys that point at a table, a row per column.
const referencingSQL = `
SELECT fk.name, SCHEMA_NAME(t.schema_id), t.name, pc.name, rc.name, fk.delete_referential_action_desc
FROM sys.foreign_keys fk
JOIN sys.objects t ON t.type = 'U' AND t.object_id = fk.parent_object_id
JOIN sys.foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
JOIN sys.columns pc ON pc.object_id = fkc.parent_object_id AND pc.column_id = fkc.parent_column_id
JOIN sys.columns rc ON rc.object_id = fkc.referenced_object_id AND rc.column_id = fkc.referenced_column_id
WHERE fk.referenced_object_id = OBJECT_ID(QUOTENAME(@p1) + '.' + QUOTENAME(@p2))
ORDER BY SCHEMA_NAME(t.schema_id), t.name, fk.name, fkc.constraint_column_id`

// loopSQL runs a closure's statement a depth in one batch, its depth @dbselect_depth, from 0 until a depth inserts
// no row.
const loopSQL = `DECLARE @dbselect_depth INT = 0;
WHILE 1 = 1
BEGIN
  %s;
  IF @@ROWCOUNT = 0 BREAK;
  SET @dbselect_depth += 1;
END`

// cascader keeps a walk's rows in #temporary tables, which last the session. SELECT INTO makes one; a join keeps
// a column's IDENTITY from coming along, which would refuse the rows inserted after.
func (d *DB) cascader(q sqldb.Queryer) engine.Cascader {
	return engine.Cascader{
		Temp: func(t engine.TempTable) string {
			return "SELECT " + t.Select + " INTO " + t.Name + " FROM " + t.Rel + " c CROSS JOIN (SELECT 1 AS one) j WHERE 1 = 0"
		},
		TempName: func(name string) string { return "#" + name },
		DropTemp: func(name string) string { return "DROP TABLE IF EXISTS " + name },
		Referencing: func(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
			return sqldb.ForeignKeys(ctx, q, referencingSQL, schema, name)
		},
		Loop: func(next func(depth string) string) string { return fmt.Sprintf(loopSQL, next("@dbselect_depth")) },
	}
}
