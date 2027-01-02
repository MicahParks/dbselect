package sqlite

import (
	"context"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// HostedTable is a table of a host's in a schema of its own, where nothing else of a DB looks.
type HostedTable struct {
	// Name is the table's in SQL, its schema's before it.
	Name    string
	Columns []HostedColumn
}

// HostedColumn is a column by its name and its declared type.
type HostedColumn struct{ Name, Declared string }

func (t HostedTable) columns() []columnInfo {
	out := make([]columnInfo, len(t.Columns))
	for i, c := range t.Columns {
		out[i] = columnInfo{name: c.Name, declared: c.Declared, keeps: affinity(c.Declared) == "none"}
	}
	return out
}

// RowsOf is Rows for a HostedTable.
func (d *DB) RowsOf(ctx context.Context, t HostedTable, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	var key []string
	for _, alias := range rowIDNames {
		if !slices.ContainsFunc(t.Columns, func(c HostedColumn) bool { return strings.EqualFold(c.Name, alias) }) {
			key = []string{alias}
			break
		}
	}
	rows, count, err := d.page(ctx, p, t.Name, t.columns(), key)
	if err != nil {
		return nil, nil, err
	}
	// Nothing is edited by the row id that a row ends with, which is its place in the table.
	for _, row := range rows.GetRows() {
		cells := row.GetCells()
		if len(cells) > len(t.Columns) {
			if number, err := strconv.ParseUint(cells[len(t.Columns)].GetText(), 10, 64); err == nil {
				row.SetNumber(number)
			}
		}
		row.SetCells(cells[:len(t.Columns)])
	}
	return rows, count, nil
}

// CountOf is Count for a HostedTable.
func (d *DB) CountOf(ctx context.Context, t HostedTable, filters []*dbselectv1.ColumnFilter, rawWhere string) (uint64, error) {
	return d.countWhere(ctx, t.Name, typedFor(t.columns()), filters, rawWhere)
}

// DistinctValuesOf is DistinctValues for a HostedTable.
func (d *DB) DistinctValuesOf(ctx context.Context, t HostedTable, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	return d.distinct(ctx, t.Name, t.columns(), column, limit)
}
