package trino

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// selected is a column as a browse selects it: a time or a timestamp of more fraction digits than the driver
// keeps is read as Trino's own text.
func selected(c column) string {
	name := quote(c.name)
	if t := typeOf(c.dataType); categoryOf(c.dataType) == dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME && t.Base != "date" && precisionOf(t) > nanoseconds {
		return "CAST(" + name + " AS varchar) AS " + name
	}
	return name
}

// hexBytes reads a varbinary from the text a result shows it as, \x and its hex, which Trino casts to nothing and from
// nothing.
var hexBytes = engine.Bytes{
	Decode: func(param string) string { return `from_hex(replace(` + param + `, '\x', ''))` },
	Hex:    func(expr string) string { return "lower(to_hex(" + expr + "))" },
}

// typed is the dialect for a relation of these columns: a filter's value is text, which Trino compares with
// nothing but text, so each is cast to its column's type. What is shown as JSON is searched as JSON.
func typed(columns []column) engine.Dialect {
	types, bytes, shown := make(map[string]string, len(columns)), map[string]engine.Bytes{}, map[string]string{}
	for _, c := range columns {
		types[c.name] = c.dataType
		switch name := quote(c.name); typeOf(c.dataType).Base {
		case "varbinary":
			bytes[c.name] = hexBytes
		case "json":
			shown[name] = "lower(json_format(" + name + "))"
		case "array", "map", "row":
			shown[name] = "lower(json_format(CAST(" + name + " AS json)))"
		}
	}
	d := dialect.WithBytes(bytes)
	d.Text = func(expr string) string { return cmp.Or(shown[expr], dialect.Text(expr)) }
	d.Value = func(column, param string) string {
		dataType, ok := types[column]
		if !ok {
			return param
		}
		return "CAST(" + param + " AS " + dataType + ")"
	}
	return d
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	columns, err := d.columns(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	list := make([]string, len(columns))
	for i, c := range columns {
		list[i] = selected(c)
	}
	rel := d.rel(p.Schema, p.Name)
	where, params, err := typed(columns).Predicate(p.Filters, p.Where)
	if err != nil {
		return nil, nil, err
	}
	args := sqldb.TextArgs(params)
	query := "SELECT " + strings.Join(list, ", ") + " FROM " + rel + where + dialect.OrderBy(p.Sort) + fmt.Sprintf(" OFFSET %d LIMIT %d", p.Offset, p.Limit)
	result, err := d.runner.ReadAll(ctx, d.db, query, args...)
	if err != nil {
		return nil, nil, err
	}
	for i, c := range result.GetColumns() {
		if i < len(columns) {
			c.SetDataType(columns[i].dataType)
			c.SetCategory(categoryOf(columns[i].dataType))
		}
	}
	// The connector's statistics count a large table, or what a filter leaves of one; a small one is counted.
	of := rel
	if where != "" {
		of = "(SELECT * FROM " + rel + where + ")"
	}
	if estimate, ok := d.statistics(ctx, of, args); ok && estimate > float64(p.ExactCountThreshold) {
		return result, dbselectv1.RowCount_builder{Value: new(uint64(estimate)), Exact: new(false)}.Build(), nil
	}
	exact, err := d.countExact(ctx, rel, where, args)
	if err != nil {
		return nil, nil, err
	}
	return result, dbselectv1.RowCount_builder{Value: new(exact), Exact: new(true)}.Build(), nil
}

func (d *DB) countExact(ctx context.Context, rel, where string, args []any) (uint64, error) {
	var n uint64
	err := d.db.QueryRowContext(ctx, "SELECT count(*) FROM "+rel+where, args...).Scan(&n)
	return n, err
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, rawWhere string) (uint64, error) {
	columns, err := d.columns(ctx, schema, name)
	if err != nil {
		return 0, err
	}
	where, params, err := typed(columns).Predicate(filters, rawWhere)
	if err != nil {
		return 0, err
	}
	return d.countExact(ctx, d.rel(schema, name), where, sqldb.TextArgs(params))
}

func (d *DB) DistinctValues(ctx context.Context, schema, name, columnName string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	columns, err := d.columns(ctx, schema, name)
	if err != nil {
		return nil, false, err
	}
	value, order := quote(columnName), "2 DESC, 1"
	for _, c := range columns {
		if c.name != columnName {
			continue
		}
		value = selected(c)
		// A map, a row, and JSON have no order of their own.
		if categoryOf(c.dataType) == dbselectv1.TypeCategory_TYPE_CATEGORY_JSON {
			order = "2 DESC"
		}
	}
	query := fmt.Sprintf("SELECT %s, count(*) FROM %s GROUP BY 1 ORDER BY %s LIMIT %d", value, d.rel(schema, name), order, limit+1)
	result, err := d.runner.ReadAll(ctx, d.db, query)
	if err != nil {
		return nil, false, err
	}
	values, truncated := engine.Distinct(result, limit)
	return values, truncated, nil
}
