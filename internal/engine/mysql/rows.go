package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	rel := quote(p.Schema, p.Name)
	typed, err := d.Filtered(ctx, p.Schema, p.Name, p.Filters)
	if err != nil {
		return nil, nil, err
	}
	where, params, err := typed.Predicate(p.Filters, p.Where)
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
	query := "SELECT * FROM " + rel + where + page.OrderBy + fmt.Sprintf(" LIMIT %d OFFSET %d", page.Limit, page.Offset)
	result, err := d.ReadAll(ctx, d.db, query, args...)
	if err != nil {
		return nil, nil, err
	}
	count, err = page.Count(result, count, func() (uint64, error) { return d.countExact(ctx, rel, where, args) })
	if err != nil {
		return nil, nil, err
	}
	return result, count, nil
}

// count is the optimizer's estimate of the rows a browse reads where that is over threshold, and their exact count
// below it.
func (d *DB) count(ctx context.Context, rel, where string, args []any, threshold uint64) (*dbselectv1.RowCount, error) {
	if estimate, ok := d.estimate(ctx, rel, where, args); ok && estimate > float64(threshold) {
		return dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(estimate)), Exact: proto.Bool(false)}.Build(), nil
	}
	exact, err := d.countExact(ctx, rel, where, args)
	if err != nil {
		return nil, err
	}
	return dbselectv1.RowCount_builder{Value: proto.Uint64(exact), Exact: proto.Bool(true)}.Build(), nil
}

// estimate asks the optimizer how many rows the browse would read: the rows of its plan's first step, scaled by
// the share the conditions keep where the server reports one. MariaDB reports none.
func (d *DB) estimate(ctx context.Context, rel, where string, args []any) (float64, bool) {
	plan, err := d.ReadAll(ctx, d.db, "EXPLAIN SELECT * FROM "+rel+where, args...)
	if err != nil || len(plan.GetRows()) == 0 {
		return 0, false
	}
	rows, kept, found := 0.0, 100.0, false
	for i, c := range plan.GetColumns() {
		value, err := strconv.ParseFloat(plan.GetRows()[0].GetCells()[i].GetText(), 64)
		if err != nil {
			continue
		}
		switch strings.ToLower(c.GetName()) {
		case "rows":
			rows, found = value, true
		case "filtered":
			kept = value
		}
	}
	return rows * kept / 100, found
}

func (d *DB) countExact(ctx context.Context, rel, where string, args []any) (uint64, error) {
	var n uint64
	err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+rel+where, args...).Scan(&n)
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

func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	query := fmt.Sprintf("SELECT %s, COUNT(*) FROM %s GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT %d",
		dialect.Text(quote(column)), quote(schema, name), limit+1)
	result, err := d.ReadAll(ctx, d.db, query)
	if err != nil {
		return nil, false, err
	}
	values, truncated := engine.Distinct(result, limit)
	return values, truncated, nil
}

// BeginImport inserts as a sync does: a session that is not strict cuts a value to fit its column, and makes a date
// it cannot read 0000-00-00, with no more than a warning.
func (d *DB) BeginImport(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	var transactions, storage string
	if err := d.db.QueryRowContext(ctx, dataTableSQL, schema, name).Scan(&transactions, &storage); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return d.ImportWith(ctx, schema, name, columns, sqldb.ImportSpec{
		Session: []string{
			"SET @dbselect_modes = @@SESSION.sql_mode",
			"SET SESSION sql_mode = CONCAT(@@SESSION.sql_mode, '," + dataModes + "')",
		},
		Restore: []string{"SET SESSION sql_mode = @dbselect_modes"},
		Kept:    transactions == "NO",
	})
}
