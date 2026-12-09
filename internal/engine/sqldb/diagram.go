package sqldb

import (
	"context"
	"database/sql"

	"github.com/MicahParks/dbselect/internal/engine"
)

// DiagramColumns reads a schema's columns from a query with a row per column, in each table's ordinal order: the
// table, the column, its type, and 1 where it takes NULL and where it is in the primary key, else 0.
func DiagramColumns(ctx context.Context, q Queryer, query string, args ...any) ([]engine.DiagramColumn, error) {
	var out []engine.DiagramColumn
	err := Each(ctx, q, query, args, func(rows *sql.Rows) error {
		var c engine.DiagramColumn
		var nullable, primary int64
		if err := rows.Scan(&c.Table, &c.Name, &c.Type, &nullable, &primary); err != nil {
			return err
		}
		c.Nullable, c.PrimaryKey = nullable == 1, primary == 1
		out = append(out, c)
		return nil
	})
	return out, err
}

// DiagramKeys reads a schema's foreign keys from a query with a row per column of each key, in key order: the
// key's name and table, the column, and the schema, table, and column it references.
func DiagramKeys(ctx context.Context, q Queryer, query string, args ...any) ([]engine.DiagramKey, error) {
	var out []engine.DiagramKey
	err := Each(ctx, q, query, args, func(rows *sql.Rows) error {
		var name, table, column, refSchema, refTable, referenced string
		if err := rows.Scan(&name, &table, &column, &refSchema, &refTable, &referenced); err != nil {
			return err
		}
		last := len(out) - 1
		if last < 0 || out[last].Name != name || out[last].Table != table {
			out = append(out, engine.DiagramKey{Name: name, Table: table, RefSchema: refSchema, RefTable: refTable})
			last++
		}
		out[last].Columns = append(out[last].Columns, column)
		out[last].Referenced = append(out[last].Referenced, referenced)
		return nil
	})
	return out, err
}
