package mysql

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// referencingSQL lists the foreign keys that point at a table, a row per column.
const referencingSQL = `
SELECT k.CONSTRAINT_NAME, k.TABLE_SCHEMA, k.TABLE_NAME, k.COLUMN_NAME, k.REFERENCED_COLUMN_NAME, r.DELETE_RULE
FROM information_schema.KEY_COLUMN_USAGE k
JOIN information_schema.REFERENTIAL_CONSTRAINTS r
  ON r.CONSTRAINT_SCHEMA = k.CONSTRAINT_SCHEMA AND r.CONSTRAINT_NAME = k.CONSTRAINT_NAME AND r.TABLE_NAME = k.TABLE_NAME
WHERE k.REFERENCED_TABLE_SCHEMA = ? AND k.REFERENCED_TABLE_NAME = ?
ORDER BY k.TABLE_SCHEMA, k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION`

// cascader keeps a walk's rows in temporary tables, which outlive a transaction and are dropped after it. InnoDB
// checks a foreign key at each row, so a table whose rows reference each other loses them deepest first; MySQL
// stops a recursive CTE at cte_max_recursion_depth and MariaDB at max_recursive_iterations, each 1,000 by default,
// which a recursive statement raises for itself: MySQL by a hint, MariaDB by SET STATEMENT.
//
// A temporary table has an index on each column: MariaDB before 11.1 runs a single-table DELETE's IN as a
// subquery a row, which without one scans the temporary table for each row of the table (28.8 s on 10.6 for
// 40,000 rows of a 200,000-row table reached through 2,000 parents, 0.17 s with). It is InnoDB whatever the
// server's default_tmp_storage_engine, since MyISAM keys at most 1,000 bytes: each column is one a foreign key
// references, which InnoDB alone has, so an InnoDB index of its parent's already holds it.
func (d *DB) cascader(q sqldb.Queryer) engine.Cascader {
	return engine.Cascader{
		Temp: func(t engine.TempTable) string {
			columns := t.Columns
			if t.Depth != "" {
				columns = append(slices.Clone(columns), t.Depth)
			}
			indexes := make([]string, len(columns))
			for i, column := range columns {
				indexes[i] = "INDEX (" + quote(column) + ")"
			}
			return "CREATE TEMPORARY TABLE " + t.Name + " (" + strings.Join(indexes, ", ") + ") ENGINE = InnoDB AS SELECT " + t.Select + " FROM " + t.Rel + " c WHERE 1 = 0"
		},
		TempName: func(name string) string { return name },
		DropTemp: func(name string) string { return "DROP TEMPORARY TABLE IF EXISTS " + name },
		Referencing: func(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
			return sqldb.ForeignKeys(ctx, q, referencingSQL, schema, name)
		},
		ChecksEachRow:  true,
		RecursiveUnion: true,
		Recursive: func(insert string, depth uint64) string {
			limit := min(depth+1, math.MaxUint32)
			if d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
				return fmt.Sprintf("SET STATEMENT max_recursive_iterations = %d FOR %s", limit, insert)
			}
			return fmt.Sprintf("INSERT /*+ SET_VAR(cte_max_recursion_depth = %d) */%s", limit, strings.TrimPrefix(insert, "INSERT"))
		},
	}
}
