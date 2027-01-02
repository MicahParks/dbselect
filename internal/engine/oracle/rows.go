package oracle

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// Rows names each column. A table keyed by ROWID has it selected after its columns, out of the result's columns and
// at the end of each row.
func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	k, err := d.keyed(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	rel := quote(p.Schema, p.Name)
	selected := make([]string, 0, len(k.columns)+1)
	for _, c := range k.columns {
		selected = append(selected, "c."+quote(c.name))
	}
	typed := d.typedFor(k.columns)
	byRowID := slices.Equal(k.key, []string{rowID})
	if byRowID {
		selected = append(selected, "c."+rowID)
	}
	where, params, err := typed.Predicate(p.Filters, p.Where)
	if err != nil {
		return nil, nil, err
	}
	args := sqldb.TextArgs(params)
	count, err := p.Counted(func() (*dbselectv1.RowCount, error) {
		return d.count(ctx, k, rel, where, args, p.ExactCountThreshold)
	})
	if err != nil {
		return nil, nil, err
	}
	// ROWID orders no page: no index holds it, so each page would sort the table.
	key := k.key
	if byRowID {
		key = nil
	}
	page := typed.Page(p, key, count)
	read := func(beside string) (*dbselectv1.ResultSet, error) {
		return d.ReadAll(ctx, d.db, "SELECT "+strings.Join(selected, ", ")+beside+" FROM "+rel+" c"+where+page.OrderBy+
			fmt.Sprintf(" OFFSET %d ROWS FETCH NEXT %d ROWS ONLY", page.Offset, page.Limit), args...)
	}
	result, err := read("")
	if err != nil {
		return nil, nil, err
	}
	if result, err = sqldb.Beside(result, append(sqldb.Halves(result, mayHalf, half, heldReplaced), lacking(result)...), read); err != nil {
		return nil, nil, err
	}
	ownFormats(k.columns, result.GetRows())
	// A relation's columns have declared types, which say more than go-ora's.
	columns := make([]*dbselectv1.ResultColumn, len(k.columns))
	for i, c := range k.columns {
		columns[i] = resultColumn(c.name, c.declared)
	}
	result.SetColumns(columns)
	count, err = page.Count(result, count, func() (uint64, error) { return d.countExact(ctx, rel, where, args) })
	if err != nil {
		return nil, nil, err
	}
	return result, count, nil
}

// count is the statistics' count of a table browsed whole, as of its last analysis, where that is over threshold; a
// smaller table and a filtered browse are counted.
func (d *DB) count(ctx context.Context, k keyedRelation, rel, where string, args []any, threshold uint64) (*dbselectv1.RowCount, error) {
	if where == "" && k.estimate > int64(threshold) {
		return dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(k.estimate)), Exact: proto.Bool(false)}.Build(), nil
	}
	exact, err := d.countExact(ctx, rel, where, args)
	if err != nil {
		return nil, err
	}
	return dbselectv1.RowCount_builder{Value: proto.Uint64(exact), Exact: proto.Bool(true)}.Build(), nil
}

func (d *DB) countExact(ctx context.Context, rel, where string, args []any) (uint64, error) {
	var n uint64
	err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+rel+" c"+where, args...).Scan(&n)
	return n, err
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

// groupable is a column as GROUP BY takes it: a LOB, JSON, XML, and a VECTOR by their first 4,000 bytes of text.
func groupable(c columnInfo) string {
	column := quote(c.name)
	name, _, _ := strings.Cut(c.declared, "(")
	switch name {
	case "CLOB", "NCLOB":
		return "SYS.DBMS_LOB.SUBSTR(" + column + ", 4000, 1)"
	case "BLOB":
		return "SYS.DBMS_LOB.SUBSTR(" + column + ", 2000, 1)"
	case "JSON":
		return "JSON_SERIALIZE(" + column + " RETURNING VARCHAR2(4000) TRUNCATE)"
	case "XMLTYPE":
		return "SUBSTR(XMLSERIALIZE(CONTENT " + column + " AS CLOB), 1, 4000)"
	case "VECTOR":
		return "FROM_VECTOR(" + column + " RETURNING VARCHAR2(4000))"
	}
	return column
}

func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	columns, err := d.columns(ctx, schema, name)
	if err != nil {
		return nil, false, err
	}
	i := slices.IndexFunc(columns, func(c columnInfo) bool { return c.name == column })
	if i < 0 {
		return nil, false, fmt.Errorf("column %s is not in %s.%s", column, schema, name)
	}
	value := groupable(columns[i])
	selected, group := value+" AS v, COUNT(*) AS n", value
	empty := emptyShown(columns[i].declared)
	if empty != nil {
		// The text of an empty LOB is NULL.
		which := "CASE SYS.DBMS_LOB.GETLENGTH(" + quote(column) + ") WHEN 0 THEN 1 END"
		selected, group = selected+", "+which+" AS e", group+", "+which
	}
	query := fmt.Sprintf("SELECT %s FROM %s GROUP BY %s ORDER BY n DESC, v FETCH FIRST %d ROWS ONLY", selected, quote(schema, name), group, limit+1)
	result, err := d.ReadAll(ctx, d.db, query)
	if err != nil {
		return nil, false, err
	}
	for _, row := range result.GetRows() {
		if cells := row.GetCells(); empty != nil && !cells[2].GetIsNull() {
			cells[0] = empty
		}
	}
	values, truncated := engine.Distinct(result, limit)
	return values, truncated, nil
}

func (d *DB) BeginImport(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	return d.ImportWith(ctx, schema, name, columns, sqldb.ImportSpec{Exec: execLong})
}
