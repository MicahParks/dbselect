package sqlserver

import (
	"context"
	"database/sql"
	"fmt"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const estimateSQL = `SELECT SUM(rows) FROM sys.partitions WHERE object_id = OBJECT_ID(@p1) AND index_id IN (0, 1)`

// columnTypesSQL names a relation's columns and their system types: SQL Server 2025's json, which the server sends
// go-mssqldb as nvarchar, since the driver does not say it reads the type, and bytes, which the dialect reads from
// their hex. A vector, whose system type is varbinary, is text. The code page is that of a char, varchar, or text
// column, and the length is in bytes, -1 for a type of max.
const columnTypesSQL = `
SELECT name, CASE WHEN user_type_id = TYPE_ID('sys.vector') THEN 'vector' ELSE COALESCE(TYPE_NAME(system_type_id), TYPE_NAME(user_type_id)) END,
       CASE WHEN system_type_id IN (35, 167, 175) THEN COALESCE(CONVERT(INT, COLLATIONPROPERTY(collation_name, 'CodePage')), 0) ELSE 0 END,
       max_length, COALESCE(collation_name, '')
FROM sys.columns WHERE object_id = OBJECT_ID(@p1)`

// columnType is a column's system type, and the code page its characters are kept in, 0 where they are Unicode.
type columnType struct {
	name      string
	codePage  int
	length    int
	collation string
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	rel := quote(p.Schema, p.Name)
	types, err := d.columnTypes(ctx, rel)
	if err != nil {
		return nil, nil, err
	}
	where, params, err := typedFor(types).Predicate(p.Filters, p.Where)
	if err != nil {
		return nil, nil, err
	}
	args := sqldb.TextArgs(params)
	key, err := d.rowKey(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	count, err := p.Counted(func() (*dbselectv1.RowCount, error) {
		return d.count(ctx, rel, where, args, p.ExactCountThreshold)
	})
	if err != nil {
		return nil, nil, err
	}
	page := dialect.Page(p, key, count)
	// OFFSET needs an order, and a table without a row key has none of its own.
	order := page.OrderBy
	if order == "" {
		order = " ORDER BY (SELECT NULL)"
	}
	rest := " FROM " + rel + where + order + fmt.Sprintf(" OFFSET %d ROWS FETCH NEXT %d ROWS ONLY", page.Offset, page.Limit)
	read := func(beside string) (*dbselectv1.ResultSet, error) {
		return again(func() (*dbselectv1.ResultSet, error) { return d.readRows(ctx, types, beside, rest, args) })
	}
	result, err := read("")
	if err != nil {
		return nil, nil, err
	}
	if result, err = sqldb.Beside(result, sqldb.Halves(result, mayHalf, half, heldReplaced), read); err != nil {
		return nil, nil, err
	}
	typeJSON(types, result)
	count, err = page.Count(result, count, func() (uint64, error) { return d.countExact(ctx, rel, where, args) })
	if err != nil {
		return nil, nil, err
	}
	return result, count, nil
}

// count is the partitions' count of a table browsed whole where that is over threshold; a smaller table and a
// filtered browse are counted.
func (d *DB) count(ctx context.Context, rel, where string, args []any, threshold uint64) (*dbselectv1.RowCount, error) {
	if where == "" {
		var estimate *int64
		if err := d.row(ctx, estimateSQL, rel).Scan(&estimate); err == nil && estimate != nil && *estimate > int64(threshold) {
			return dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(*estimate)), Exact: proto.Bool(false)}.Build(), nil
		}
	}
	exact, err := d.countExact(ctx, rel, where, args)
	if err != nil {
		return nil, err
	}
	return dbselectv1.RowCount_builder{Value: proto.Uint64(exact), Exact: proto.Bool(true)}.Build(), nil
}

// columnTypes are the types of rel's columns, by name.
func (d *DB) columnTypes(ctx context.Context, rel string) (map[string]columnType, error) {
	return again(func() (map[string]columnType, error) { return readColumnTypes(ctx, d.db, rel) })
}

func readColumnTypes(ctx context.Context, q sqldb.Queryer, rel string) (map[string]columnType, error) {
	types := map[string]columnType{}
	err := sqldb.Each(ctx, q, columnTypesSQL, []any{rel}, func(rows *sql.Rows) error {
		var name string
		var t columnType
		if err := rows.Scan(&name, &t.name, &t.codePage, &t.length, &t.collation); err != nil {
			return err
		}
		types[name] = t
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's column types: %w", err)
	}
	return types, nil
}

// typeJSON marks result's columns of the json type as JSON, so the JSON editor opens on their values.
func typeJSON(types map[string]columnType, result *dbselectv1.ResultSet) {
	for _, c := range result.GetColumns() {
		if types[c.GetName()].name == "json" {
			c.SetDataType("json")
			c.SetCategory(dbselectv1.TypeCategory_TYPE_CATEGORY_JSON)
		}
	}
}

func (d *DB) countExact(ctx context.Context, rel, where string, args []any) (uint64, error) {
	var n int64
	err := d.row(ctx, "SELECT COUNT_BIG(*) FROM "+rel+where, args...).Scan(&n)
	return uint64(n), err
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, rawWhere string) (uint64, error) {
	typed, err := d.Filtered(ctx, schema, name, filters)
	if err != nil {
		return 0, err
	}
	where, params, err := typed.Predicate(filters, rawWhere)
	if err != nil {
		return 0, err
	}
	return d.countExact(ctx, quote(schema, name), where, sqldb.TextArgs(params))
}

// DistinctValues groups by the value as text: a long text type cannot be grouped, so it is cut to 4,000 characters. A
// number and a time are grouped as they are, since SQL Server writes a time as text in the login's language.
func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	types, err := d.columnTypes(ctx, quote(schema, name))
	if err != nil {
		return nil, false, err
	}
	value := "CAST(" + quote(column) + " AS NVARCHAR(4000))"
	switch categoryOf(types[column].name) {
	case dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME:
		value = quote(column)
	case dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY:
		value = `CONVERT(NVARCHAR(4000), '\x' + ` + hexBytes.Hex(quote(column)) + ")"
	}
	query := fmt.Sprintf("SELECT TOP (%d) v, n FROM (SELECT %s AS v, COUNT_BIG(*) AS n FROM %s GROUP BY %s) d ORDER BY n DESC, v",
		limit+1, value, quote(schema, name), value)
	result, err := again(func() (*dbselectv1.ResultSet, error) { return d.ReadAll(ctx, d.db, query) })
	if err != nil {
		return nil, false, err
	}
	values, truncated := engine.Distinct(result, limit)
	return values, truncated, nil
}

func (d *DB) BeginImport(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	rel := quote(schema, name)
	types, err := d.columnTypes(ctx, rel)
	if err != nil {
		return nil, err
	}
	return d.ImportWith(ctx, schema, name, columns, sqldb.ImportSpec{Stage: func(ctx context.Context, conn *sql.Conn, dialect engine.Dialect) sqldb.Stage {
		s := newStage(conn, dialect, rel, columns, types, func(int) bool { return false }, false)
		if s == nil || s.create(ctx) != nil {
			return nil
		}
		return importStage{s}
	}})
}
