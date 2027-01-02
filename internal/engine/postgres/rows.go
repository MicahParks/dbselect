package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	rel := ident(p.Schema, p.Name)
	typed, err := d.Filtered(ctx, p.Schema, p.Name, p.Filters)
	if err != nil {
		return nil, nil, err
	}
	where, params, err := typed.Predicate(p.Filters, p.Where)
	if err != nil {
		return nil, nil, err
	}
	args := textArgs(params)
	// The row key orders a browse, after any sort the customer chose, and names what CockroachDB's SELECT *
	// leaves out.
	key, err := d.rowKey(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	// A row key SELECT * leaves out, CockroachDB's rowid, ends each row, outside the result's columns.
	hidden, err := d.hiddenKey(ctx, p.Schema, p.Name, key)
	if err != nil {
		return nil, nil, err
	}
	selected := "*"
	for _, column := range hidden {
		selected += ", " + ident(column)
	}

	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to acquire connection: %w", err)
	}
	defer conn.Release()
	pc := conn.Conn().PgConn()

	count, err := p.Counted(func() (*dbselectv1.RowCount, error) {
		return d.count(ctx, pc, rel, where, args, p.ExactCountThreshold)
	})
	if err != nil {
		return nil, nil, err
	}
	page := d.dialect().Page(p, key, count)
	sql := "SELECT " + selected + " FROM " + rel + where + page.OrderBy + fmt.Sprintf(" LIMIT %d OFFSET %d", page.Limit, page.Offset)
	result, _, err := d.readAll(ctx, pc, sql, args)
	if err != nil {
		return nil, nil, err
	}
	result.SetColumns(result.GetColumns()[:len(result.GetColumns())-len(hidden)])
	count, err = page.Count(result, count, func() (uint64, error) { return d.countExact(ctx, pc, rel, where, args) })
	if err != nil {
		return nil, nil, err
	}
	return result, count, nil
}

// count estimates the row count through the planner and counts exactly when the estimate is small.
func (d *DB) count(ctx context.Context, pc *pgconn.PgConn, rel, where string, args [][]byte, threshold uint64) (*dbselectv1.RowCount, error) {
	explain, _, err := d.readAll(ctx, pc, d.explainPrefix(false)+"SELECT * FROM "+rel+where, args)
	if err != nil {
		return nil, err
	}
	var estimate float64
	if d.cockroach {
		estimate = cockroachEstimate(explain)
	} else if len(explain.GetRows()) == 1 && len(explain.GetRows()[0].GetCells()) == 1 {
		var plans []struct {
			Plan struct {
				Rows float64 `json:"Plan Rows"`
			} `json:"Plan"`
		}
		if err := json.Unmarshal([]byte(explain.GetRows()[0].GetCells()[0].GetText()), &plans); err == nil && len(plans) == 1 {
			estimate = plans[0].Plan.Rows
		}
	}
	if estimate > float64(threshold) {
		return dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(estimate)), Exact: proto.Bool(false)}.Build(), nil
	}
	exact, err := d.countExact(ctx, pc, rel, where, args)
	if err != nil {
		return nil, err
	}
	return dbselectv1.RowCount_builder{Value: proto.Uint64(exact), Exact: proto.Bool(true)}.Build(), nil
}

func (d *DB) countExact(ctx context.Context, pc *pgconn.PgConn, rel, where string, args [][]byte) (uint64, error) {
	result, _, err := d.readAll(ctx, pc, "SELECT "+d.dialect().Func("count")+"(*) FROM "+rel+where, args)
	if err != nil {
		return 0, err
	}
	var n uint64
	if _, err := fmt.Sscan(result.GetRows()[0].GetCells()[0].GetText(), &n); err != nil {
		return 0, fmt.Errorf("failed to parse row count: %w", err)
	}
	return n, nil
}

// Count runs an exact count for the browsing predicate on a pooled connection.
func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, rawWhere string) (uint64, error) {
	typed, err := d.Filtered(ctx, schema, name, filters)
	if err != nil {
		return 0, err
	}
	where, params, err := typed.Predicate(filters, rawWhere)
	if err != nil {
		return 0, err
	}
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to acquire connection: %w", err)
	}
	defer conn.Release()
	return d.countExact(ctx, conn.Conn().PgConn(), ident(schema, name), where, textArgs(params))
}

func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	dialect := d.dialect()
	columns, err := d.heldColumns(ctx, schema, name)
	if err != nil {
		return nil, false, err
	}
	text := dialect.Text
	if c := columns[column]; c.held != nil && c.held.cast {
		text = asText
	}
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("failed to acquire connection: %w", err)
	}
	defer conn.Release()
	sql := fmt.Sprintf("SELECT %s, %s(*) FROM %s GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT %d",
		text(ident(column)), dialect.Func("count"), ident(schema, name), limit+1)
	result, _, err := d.readAll(ctx, conn.Conn().PgConn(), sql, nil)
	if err != nil {
		return nil, false, err
	}
	values, truncated := engine.Distinct(result, limit)
	return values, truncated, nil
}

// readAll runs one parameterized statement with text-format parameters and results. Its columns' types are asked for on
// pc once the rows are read: pc may be the only connection the pool has.
func (d *DB) readAll(ctx context.Context, pc *pgconn.PgConn, sql string, args [][]byte) (*dbselectv1.ResultSet, pgconn.CommandTag, error) {
	rr := pc.ExecParams(ctx, sql, args, nil, nil, nil)
	fds := slices.Clone(rr.FieldDescriptions())
	var rows []*dbselectv1.Row
	for rr.NextRow() {
		rows = append(rows, engine.RowOf(rr.Values()))
	}
	tag, err := rr.Close()
	if err != nil {
		return nil, tag, err
	}
	types, err := d.typesOn(ctx, pc, oidsOf(fds))
	if err != nil {
		return nil, tag, err
	}
	return dbselectv1.ResultSet_builder{Columns: columnsOf(fds, types), Rows: rows}.Build(), tag, nil
}
