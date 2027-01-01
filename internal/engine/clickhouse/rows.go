package clickhouse

import (
	"context"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// aggregateState is a column of an aggregate function's states, which the driver cannot read.
var aggregateState = regexp.MustCompile(`(^|[^a-zA-Z])AggregateFunction\(`)

// unreadable are the types a browse selects as the server's text, which the driver cannot read.
var unreadable = []string{"Nested(", "Object(", "QBit("}

// selected is a column as a browse selects it.
func selected(c column) string {
	name := quote(c.name)
	switch {
	case aggregateState.MatchString(c.dataType):
		return "CAST(" + name + " AS String) AS " + name
	case slices.ContainsFunc(unreadable, func(part string) bool { return strings.Contains(c.dataType, part) }):
		return "toString(" + name + ") AS " + name
	}
	return name
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	t, err := d.table(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	columns, err := d.columns(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	list := make([]string, len(columns))
	for i, c := range columns {
		list[i] = selected(c)
	}
	rel := from(p.Schema, p.Name, p.Merged)
	typed, err := d.Filtered(ctx, p.Schema, p.Name, p.Filters)
	if err != nil {
		return nil, nil, err
	}
	where, params, err := typed.Predicate(p.Filters, p.Where)
	if err != nil {
		return nil, nil, err
	}
	args := sqldb.TextArgs(params)
	order := dialect.OrderBy(p.Sort)
	if order == "" && t.sortingKey != "" {
		// Without an order a page is whichever rows the server's threads reach first; the sorting key reads in order.
		order = " ORDER BY " + t.sortingKey
	}
	query := "SELECT " + strings.Join(list, ", ") + " FROM " + rel + where + order + fmt.Sprintf(" LIMIT %d OFFSET %d", p.Limit, p.Offset)
	result, err := d.runner.ReadAll(ctx, d.db, query, args...)
	if err != nil {
		return nil, nil, err
	}
	for i, c := range result.GetColumns() {
		if i >= len(columns) {
			continue
		}
		read := c.GetCategory()
		c.SetDataType(columns[i].dataType)
		c.SetCategory(categoryOf(columns[i].dataType))
		if c.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY && read != c.GetCategory() {
			// An aggregate's state was read as text; its bytes are shown as every binary value is.
			for _, r := range result.GetRows() {
				if cell := r.GetCells()[i]; !cell.GetIsNull() && !strings.HasPrefix(cell.GetText(), `\x`) {
					cell.SetText(`\x` + hex.EncodeToString([]byte(cell.GetText())))
				}
			}
		}
	}
	// The server's count and its estimate are of the rows as written, which merged rows may be far fewer than:
	// those are counted.
	if !p.Merged {
		if where == "" && t.rows >= 0 {
			// A MergeTree table keeps its exact count.
			return result, dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(t.rows)), Exact: proto.Bool(true)}.Build(), nil
		}
		if estimate, ok := d.estimate(ctx, rel, where, args); ok && estimate > p.ExactCountThreshold {
			return result, dbselectv1.RowCount_builder{Value: proto.Uint64(estimate), Exact: proto.Bool(false)}.Build(), nil
		}
	}
	exact, err := d.countExact(ctx, rel, where, args)
	if err != nil {
		return nil, nil, err
	}
	return result, dbselectv1.RowCount_builder{Value: proto.Uint64(exact), Exact: proto.Bool(true)}.Build(), nil
}

// estimate is the rows a filtered browse would read, by the granules its keys and indexes leave: EXPLAIN ESTIMATE.
func (d *DB) estimate(ctx context.Context, rel, where string, args []any) (uint64, bool) {
	plan, err := d.runner.ReadAll(ctx, d.db, "EXPLAIN ESTIMATE SELECT * FROM "+rel+where, args...)
	if err != nil || len(plan.GetRows()) == 0 {
		return 0, false
	}
	var total uint64
	for _, row := range plan.GetRows() {
		for i, c := range plan.GetColumns() {
			if c.GetName() == "rows" {
				n, err := strconv.ParseUint(row.GetCells()[i].GetText(), 10, 64)
				if err != nil {
					return 0, false
				}
				total += n
			}
		}
	}
	return total, true
}

func (d *DB) countExact(ctx context.Context, rel, where string, args []any) (uint64, error) {
	var n uint64
	err := d.db.QueryRowContext(ctx, "SELECT count() FROM "+rel+where, args...).Scan(&n)
	return n, err
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, rawWhere string) (uint64, error) {
	return d.count(ctx, schema, name, false, filters, rawWhere)
}

// CountMerged counts the rows as FINAL merges them.
func (d *DB) CountMerged(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, rawWhere string) (uint64, error) {
	return d.count(ctx, schema, name, true, filters, rawWhere)
}

func (d *DB) count(ctx context.Context, schema, name string, merged bool, filters []*dbselectv1.ColumnFilter, rawWhere string) (uint64, error) {
	typed, err := d.Filtered(ctx, schema, name, filters)
	if err != nil {
		return 0, err
	}
	where, params, err := typed.Predicate(filters, rawWhere)
	if err != nil {
		return 0, err
	}
	return d.countExact(ctx, from(schema, name, merged), where, sqldb.TextArgs(params))
}

// from is a table as a SELECT reads it: with FINAL, its rows as its engine merges them, which a table whose engine
// merges none refuses.
func from(schema, name string, merged bool) string {
	if merged {
		return quote(schema, name) + " FINAL"
	}
	return quote(schema, name)
}

func (d *DB) DistinctValues(ctx context.Context, schema, name, columnName string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	query := fmt.Sprintf("SELECT %s, count() FROM %s GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT %d",
		dialect.Text(quote(columnName)), quote(schema, name), limit+1)
	result, err := d.runner.ReadAll(ctx, d.db, query)
	if err != nil {
		return nil, false, err
	}
	values, truncated := engine.Distinct(result, limit)
	return values, truncated, nil
}
