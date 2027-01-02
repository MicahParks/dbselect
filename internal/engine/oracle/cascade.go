package oracle

import (
	"context"
	"fmt"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// referencingSQL lists the foreign keys that point at a table, a row per column.
const referencingSQL = `
SELECT c.constraint_name, c.owner, c.table_name, cc.column_name, rc.column_name, c.delete_rule
FROM sys.all_constraints c
JOIN sys.all_constraints r ON r.owner = c.r_owner AND r.constraint_name = c.r_constraint_name
JOIN sys.all_cons_columns cc ON cc.owner = c.owner AND cc.constraint_name = c.constraint_name AND cc.table_name = c.table_name
JOIN sys.all_cons_columns rc ON rc.owner = r.owner AND rc.constraint_name = r.constraint_name AND rc.position = cc.position
WHERE c.constraint_type = 'R' AND r.owner = :1 AND r.table_name = :2
ORDER BY c.owner, c.table_name, c.constraint_name, cc.position`

// columnTypesSQL is each column's type as a shape names it: every attribute CREATE … AS SELECT carries over.
const columnTypesSQL = `
SELECT column_name, data_type,
       data_type || '(' || data_length || ',' || data_precision || ',' || data_scale || ',' || char_used || ') ' || collation,
       NVL(collation, ' ')
FROM sys.all_tab_cols WHERE owner = :1 AND table_name = :2`

// loopSQL runs a closure's statement a depth in one block, from 0 until a depth inserts no row: its text, the depth
// its parameter, through EXECUTE IMMEDIATE, since static PL/SQL sees no private temporary table.
const loopSQL = `DECLARE
  dbselect_depth NUMBER := 0;
BEGIN
  LOOP
    EXECUTE IMMEDIATE %s USING dbselect_depth;
    EXIT WHEN SQL%%ROWCOUNT = 0;
    dbselect_depth := dbselect_depth + 1;
  END LOOP;
END;`

// cascader keeps a walk's rows in private temporary tables, which Oracle makes without ending the transaction and
// drops at its end. A global temporary table would be DDL, which commits. Oracle allows 16 a session (ORA-32460),
// so the tables of one shape share one.
func (d *DB) cascader(q sqldb.Queryer) engine.Cascader {
	return engine.Cascader{
		Temp: func(t engine.TempTable) string {
			return "CREATE PRIVATE TEMPORARY TABLE " + t.Name + " ON COMMIT DROP DEFINITION AS SELECT " + t.Select + " FROM " + t.Rel + " c WHERE 1 = 0"
		},
		// ORA$PTT_ is the prefix private_temp_table_prefix has by default.
		TempName: func(name string) string { return "ORA$PTT_" + name },
		DropTemp: func(name string) string { return "DROP TABLE " + name },
		Referencing: func(ctx context.Context, schema, name string) (keys []engine.ForeignKey, err error) {
			err = d.byBytes(ctx, q, func() (err error) {
				keys, err = sqldb.ForeignKeys(ctx, q, referencingSQL, schema, name)
				return err
			})
			return keys, err
		},
		Shared: func(ctx context.Context, t engine.TempTable) (shape string, columns []engine.SharedColumn, err error) {
			err = d.byBytes(ctx, q, func() (err error) {
				shape, columns, err = d.shape(ctx, q, t)
				return err
			})
			return shape, columns, err
		},
		Loop: func(next func(depth string) string) string {
			return fmt.Sprintf(loopSQL, engine.Literal(next(dialect.Param(1))))
		},
	}
}

// shape is the types of t's columns, by which the walk keeps tables in one temporary table (engine.Cascader.Shared):
// a number of any precision a NUMBER, so the tables keyed by numbers share one, and any other type as declared.
func (d *DB) shape(ctx context.Context, q sqldb.Queryer, t engine.TempTable) (string, []engine.SharedColumn, error) {
	rows, err := q.QueryContext(ctx, columnTypesSQL, t.Schema, t.Table)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = rows.Close() }()
	kinds := make(map[string][3]string)
	for rows.Next() {
		var name, kind, full, collation string
		if err := rows.Scan(&name, &kind, &full, &collation); err != nil {
			return "", nil, err
		}
		kinds[name] = [3]string{kind, full, collation}
	}
	if err := rows.Err(); err != nil {
		return "", nil, err
	}
	shape := make([]string, len(t.Columns))
	columns := make([]engine.SharedColumn, len(t.Columns))
	for i, col := range t.Columns {
		kind, ok := kinds[col]
		if !ok {
			return "", nil, fmt.Errorf("%s has no column %s", t.Rel, col)
		}
		shape[i], columns[i].Expr = kind[1], "c."+quote(col)
		switch {
		case kind[0] == "NUMBER" || kind[0] == "FLOAT":
			shape[i], columns[i].Expr = "NUMBER", "CAST(c."+quote(col)+" AS NUMBER)"
		case d.text.compares() && byLanguage(kind[0], kind[2]):
			columns[i].Read = binary
		}
	}
	return strings.Join(shape, ", "), columns, nil
}
