package firebird

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// Rows names each column and types the result's columns by the relation's declared ones, which say more than the
// driver's: blob sub_type text, char(4) character set octets. Firebird keeps no count of a table's rows, so every
// count is exact.
func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	columns, err := d.columns(ctx, p.Name)
	if err != nil {
		return nil, nil, err
	}
	if len(columns) == 0 {
		return nil, nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, p.Schema, p.Name)
	}
	selected := make([]string, len(columns))
	for i, c := range columns {
		selected[i] = quote(c.name)
	}
	rel := quote(p.Schema, p.Name)
	types := typedFor(columns)
	if len(p.Filters) > 0 {
		if types, err = d.typedFor(ctx, columns); err != nil {
			return nil, nil, err
		}
	}
	where, params, err := types.Predicate(p.Filters, p.Where)
	if err != nil {
		return nil, nil, err
	}
	args := sqldb.TextArgs(params)
	key, err := d.rowKey(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	count, err := p.Counted(func() (*dbselectv1.RowCount, error) {
		exact, err := d.countExact(ctx, rel, where, args)
		return dbselectv1.RowCount_builder{Value: proto.Uint64(exact), Exact: proto.Bool(true)}.Build(), err
	})
	if err != nil {
		return nil, nil, err
	}
	page := dialect.Page(p, key, count)
	query := "SELECT " + strings.Join(selected, ", ") + " FROM " + rel + where + page.OrderBy +
		fmt.Sprintf(" OFFSET %d ROWS FETCH NEXT %d ROWS ONLY", page.Offset, page.Limit)
	found := &encoded{}
	result, err := d.runner.ReadAll(context.WithValue(ctx, encodedKey{}, found), d.db, query, args...)
	if err != nil {
		return nil, nil, err
	}
	typed := make([]*dbselectv1.ResultColumn, len(columns))
	for i, c := range columns {
		typed[i] = dbselectv1.ResultColumn_builder{
			Name:     proto.String(c.name),
			DataType: proto.String(c.declared),
			Category: categoryOf(c.declared).Enum(),
		}.Build()
	}
	result.SetColumns(typed)
	found.set(result.GetRows())
	count, err = page.Count(result, count, func() (uint64, error) { return d.countExact(ctx, rel, where, args) })
	if err != nil {
		return nil, nil, err
	}
	return result, count, nil
}

func (d *DB) countExact(ctx context.Context, rel, where string, args []any) (uint64, error) {
	var n int64
	err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+rel+where, args...).Scan(&n)
	return uint64(n), err
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, rawWhere string) (uint64, error) {
	typed, err := d.runner.Filtered(ctx, schema, name, filters)
	if err != nil {
		return 0, err
	}
	where, params, err := typed.Predicate(filters, rawWhere)
	if err != nil {
		return 0, err
	}
	return d.countExact(ctx, quote(schema, name), where, sqldb.TextArgs(params))
}

// distinctLength is how much of a BLOB groups its value: a BLOB cannot be grouped, so it is cut.
const distinctLength = 4000

// DistinctValues groups by the value, a BLOB by its first distinctLength characters as text.
func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	columns, err := d.columns(ctx, name)
	if err != nil {
		return nil, false, err
	}
	value := quote(column)
	for _, c := range columns {
		if c.name == column && strings.HasPrefix(c.declared, "blob") {
			value = fmt.Sprintf("CAST(SUBSTRING(%s FROM 1 FOR %d) AS VARCHAR(%d))", value, distinctLength, distinctLength)
		}
	}
	query := fmt.Sprintf("SELECT FIRST %d v, n FROM (SELECT %s AS v, COUNT(*) AS n FROM %s GROUP BY 1) ORDER BY n DESC, v",
		limit+1, value, quote(schema, name))
	result, err := d.runner.ReadAll(ctx, d.db, query)
	if err != nil {
		return nil, false, err
	}
	values, truncated := engine.Distinct(result, limit)
	return values, truncated, nil
}

const (
	// importRows bounds an import's statement: each of its rows is a SELECT of its own, and Firebird takes a
	// statement of 255 contexts.
	importRows = 200
	// importBytes bounds the parameters a statement's message holds, under Firebird's 64 KB.
	importBytes = 48 * 1024
)

// BeginImport inserts SELECT … FROM RDB$DATABASE UNION ALL …, Firebird having no VALUES of many rows, each
// parameter cast to its column's type, which Firebird cannot infer in a UNION.
func (d *DB) BeginImport(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	declared, err := d.columns(ctx, name)
	if err != nil {
		return nil, err
	}
	types := make([]string, len(columns))
	width := 0
	for i, column := range columns {
		for _, c := range declared {
			if c.name == column {
				types[i] = c.declared
			}
		}
		if types[i] == "" {
			return nil, fmt.Errorf("column %s is not in %s.%s", column, schema, name)
		}
		width += paramBytes(types[i])
	}
	return d.runner.ImportWith(ctx, schema, name, columns, sqldb.ImportSpec{
		InsertRows: func(rows [][]string) string {
			selects := make([]string, len(rows))
			for i, row := range rows {
				cast := make([]string, len(row))
				for j, param := range row {
					cast[j] = "CAST(" + param + " AS " + types[j] + ")"
				}
				selects[i] = "SELECT " + strings.Join(cast, ", ") + " FROM RDB$DATABASE"
			}
			return strings.Join(selects, " UNION ALL ")
		},
		Batch: max(1, min(importRows, importBytes/max(width, 1))),
	})
}

// sized are a type's length in characters, which UTF8 holds in up to four bytes.
var sized = regexp.MustCompile(`\((\d+)\)`)

// paramBytes is about what a parameter of a type takes in a statement's message, its NULL flag with it. Bytes are
// bound as their text (hexText), a BLOB's id past what a VARCHAR holds.
func paramBytes(declared string) int {
	const flag = 2
	t := strings.ToLower(declared)
	hex := hexLength(t)
	switch {
	case hex > maxVarchar:
		return 8 + flag
	case hex > 0:
		return hex + 2 + flag
	case strings.HasPrefix(t, "char"), strings.HasPrefix(t, "varchar"):
		n := 1
		if m := sized.FindStringSubmatch(t); m != nil {
			n, _ = strconv.Atoi(m[1])
		}
		return n*4 + 2 + flag
	case strings.HasPrefix(t, "int128"), strings.HasPrefix(t, "decfloat(34)"), strings.HasPrefix(t, "numeric"),
		strings.HasPrefix(t, "decimal"), strings.HasPrefix(t, "timestamp with"):
		return 16 + flag
	}
	return 8 + flag
}
