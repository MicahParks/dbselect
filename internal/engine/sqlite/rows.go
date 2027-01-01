package sqlite

import (
	"context"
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

// relation is the quoted name of one that exists in the file's schema.
func relation(schema, name string) (string, error) {
	if schema != Schema {
		return "", notFound(schema, name)
	}
	return quote(schema, name), nil
}

// Rows reads a page and counts the rows exactly: SQLite keeps no estimate to offer instead. A row ends with its row
// id when that is what an edit finds it by: the result's columns leave it out.
func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	rel, err := relation(p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	columns, key, err := d.keyed(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	return d.page(ctx, p, rel, columns, key)
}

func (d *DB) page(ctx context.Context, p engine.RowsParams, rel string, columns []columnInfo, key []string) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	selected := "*"
	for _, k := range key {
		if !slices.ContainsFunc(columns, func(c columnInfo) bool { return c.name == k }) {
			selected += ", " + quote(k)
		}
	}
	where, params, err := typedFor(columns).Predicate(p.Filters, p.Where)
	if err != nil {
		return nil, nil, err
	}
	args := sqldb.TextArgs(params)
	count, err := p.Counted(func() (*dbselectv1.RowCount, error) {
		n, err := d.count(ctx, rel, where, args)
		return dbselectv1.RowCount_builder{Value: proto.Uint64(n), Exact: proto.Bool(true)}.Build(), err
	})
	if err != nil {
		return nil, nil, err
	}
	page := dialect.Page(p, key, count)
	query := "SELECT " + selected + " FROM " + rel + where + page.OrderBy + fmt.Sprintf(" LIMIT %d OFFSET %d", page.Limit, page.Offset)
	result, err := d.ReadAll(sqldb.Exactly(ctx), d.db, query, args...)
	if err != nil {
		return nil, nil, err
	}
	result.SetColumns(result.GetColumns()[:len(columns)])
	// A result says what its first row holds. A relation's columns have declared types, which say more.
	declared := make(map[string]string, len(columns))
	for _, c := range columns {
		declared[c.name] = c.declared
	}
	for i, c := range result.GetColumns() {
		if typeName, ok := declared[c.GetName()]; ok && typeName != "" {
			result.GetColumns()[i] = resultColumn(c.GetName(), typeName)
		}
	}
	count, err = page.Count(result, count, func() (uint64, error) { return d.count(ctx, rel, where, args) })
	if err != nil {
		return nil, nil, err
	}
	return result, count, nil
}

func (d *DB) count(ctx context.Context, rel, where string, args []any) (uint64, error) {
	var n uint64
	err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+rel+where, args...).Scan(&n)
	return n, err
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, rawWhere string) (uint64, error) {
	rel, err := relation(schema, name)
	if err != nil {
		return 0, err
	}
	typed, err := d.Filtered(ctx, schema, name, filters)
	if err != nil {
		return 0, err
	}
	return d.countWhere(ctx, rel, typed, filters, rawWhere)
}

func (d *DB) countWhere(ctx context.Context, rel string, typed engine.Dialect, filters []*dbselectv1.ColumnFilter, rawWhere string) (uint64, error) {
	where, params, err := typed.Predicate(filters, rawWhere)
	if err != nil {
		return 0, err
	}
	return d.count(ctx, rel, where, sqldb.TextArgs(params))
}

func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	rel, err := relation(schema, name)
	if err != nil {
		return nil, false, err
	}
	return d.distinct(ctx, rel, column, limit)
}

func (d *DB) distinct(ctx context.Context, rel, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	// A result shows a value as a filter finds it, which a cast of a BLOB to text is not.
	query := fmt.Sprintf("SELECT %s, COUNT(*) FROM %s GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT %d", quote(column), rel, limit+1)
	result, err := d.ReadAll(sqldb.Exactly(ctx), d.db, query)
	if err != nil {
		return nil, false, err
	}
	values, truncated := engine.Distinct(result, limit)
	return values, truncated, nil
}

// hexBytes reads a BLOB from the text a result shows it as, \x and its hex: unhex makes text that is not hex NULL,
// so the dialect checks it first. A contains filter matches the hex in lower case.
var hexBytes = engine.Bytes{
	Decode: func(param string) string { return `unhex(replace(` + param + `, '\x', ''))` },
	Hex:    func(expr string) string { return "lower(hex(" + expr + "))" },
}

// typed is the dialect for the parameters bound for name's columns: a parameter is bound as text, which a BLOB
// keeps as it is, so a column declared a BLOB takes its text, \x and its hex.
func (d *DB) typed(ctx context.Context, schema, name string) (engine.Dialect, error) {
	if _, err := relation(schema, name); err != nil {
		return engine.Dialect{}, err
	}
	columns, err := d.columns(ctx, name)
	if err != nil {
		return engine.Dialect{}, err
	}
	return typedFor(columns), nil
}

func typedFor(columns []columnInfo) engine.Dialect {
	bytes, loose, sent := map[string]engine.Bytes{}, map[string]engine.Loose{}, map[string]engine.SentText{}
	var numbers []string
	for _, c := range columns {
		switch categoryOf(c.declared) {
		case dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY:
			bytes[c.name] = hexBytes
		case dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER:
			numbers = append(numbers, c.name)
			sent[c.name] = infinity
		case dbselectv1.TypeCategory_TYPE_CATEGORY_UNSPECIFIED:
			loose[c.name] = untyped
		}
	}
	return dialect.WithBytes(bytes).WithNumbers(numbers).WithSent(sent).WithLoose(loose)
}

// infinity is a number past the largest one where the text is how SQLite prints an infinity, which it reads as text.
func infinity(text string) (string, error) {
	switch text {
	case "Inf":
		return "9e999", nil
	case "-Inf":
		return "-9e999", nil
	}
	return text, nil
}

// withExponent is how SQLite prints a number that it gives an exponent.
var withExponent = regexp.MustCompile(`^-?\d\.\d+e[+-]\d\d+$`)

// untyped is a column declared without a type, which converts nothing: a number is written as one where SQLite would
// print it as the text given, as a parameter without a type is bound (asNumber), and is found by that text.
var untyped = engine.Loose{
	Equal: func(column, param, _ string) string { return "CAST(" + column + " AS TEXT) = " + param },
	Value: func(param string) string {
		return "(SELECT CASE v WHEN CAST(CAST(v AS INTEGER) AS TEXT) THEN CAST(v AS INTEGER) WHEN CAST(CAST(v AS REAL) AS TEXT) THEN CAST(v AS REAL) ELSE v END FROM (SELECT " + param + " AS v))"
	},
	Literal: func(text string) string {
		if _, ok := asNumber(text); ok || withExponent.MatchString(text) {
			return text
		}
		if f, err := strconv.ParseFloat(text, 64); err == nil && strings.Contains(text, ".") && strconv.FormatFloat(f, 'f', -1, 64) == text {
			return text
		}
		return engine.Literal(text)
	},
}

// Plan refuses a schema other than main before the Runner's plan, which looks a row key up only for a change
// that needs one.
func (d *DB) Plan(ctx context.Context, schema, name string, c engine.Changes) ([]engine.Statement, error) {
	if _, err := relation(schema, name); err != nil {
		return nil, err
	}
	return d.Runner.Plan(ctx, schema, name, c)
}

// rowKey is the columns an edit finds a row by, or none.
func (d *DB) rowKey(ctx context.Context, schema, name string) ([]string, error) {
	_, key, err := d.keyed(ctx, schema, name)
	return key, err
}

func (d *DB) BeginImport(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	if _, err := relation(schema, name); err != nil {
		return nil, err
	}
	return d.Import(ctx, schema, name, columns)
}
