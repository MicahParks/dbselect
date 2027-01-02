package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

var (
	ErrImportEnded     = errors.New("the import has ended")
	ErrNoImportColumns = errors.New("an import needs at least one column")
)

// Import is one table's import: rows inserted in a transaction of its own, which keeps all of them or none.
type Import interface {
	// Insert adds rows, each a cell per column of the import. Any error ends the import and keeps nothing; a row
	// the database refused is a *RowError.
	Insert(ctx context.Context, rows []*dbselectv1.Row) error
	Commit(ctx context.Context) error
	// Rollback keeps nothing. It does nothing to an import that has ended.
	Rollback()
}

// Cutter is an Import that tells which columns keep less of some values than the file has.
type Cutter interface {
	Cut() []*dbselectv1.CutValues
}

// ValueError is a value its column would store as another one, where the database says nothing of it. Text is the value,
// empty where Err says it.
type ValueError struct {
	Column, Text string
	Err          error
}

func (e *ValueError) Error() string {
	if e.Text != "" {
		return fmt.Sprintf("%q would not keep %q: %v", e.Column, brief(e.Text), e.Err)
	}
	return e.Column + ": " + e.Err.Error()
}

func (e *ValueError) Unwrap() error {
	return e.Err
}

// RowError is the row of an import that could not be inserted, counted from 1.
type RowError struct {
	Row uint64
	Err error
}

func (e *RowError) Error() string {
	return fmt.Sprintf("row %d: %v", e.Row, e.Err)
}

func (e *RowError) Unwrap() error {
	return e.Err
}

// InsertSQL is one statement that inserts rows of a value per column, whatever the values are.
func (d Dialect) InsertSQL(rel string, columns []string, rows int) string {
	return d.insertSQL(rel, columns, rows, func(int, int) string { return "" })
}

// InsertRowsSQL is InsertSQL for these rows, for columns that OwnValues reports.
func (d Dialect) InsertRowsSQL(rel string, columns []string, rows []*dbselectv1.Row) string {
	return d.insertSQL(rel, columns, len(rows), func(row, column int) string { return rows[row].GetCells()[column].GetText() })
}

// OwnValues reports whether what a statement writes to one of columns depends on the value's text.
func (d Dialect) OwnValues(columns []string) bool {
	return slices.ContainsFunc(columns, func(c string) bool { return d.loose[c].Value != nil })
}

func (d Dialect) insertSQL(rel string, columns []string, rows int, text func(row, column int) string) string {
	params := make([][]string, rows)
	n := 0
	for i := range params {
		params[i] = make([]string, len(columns))
		for j := range params[i] {
			n++
			params[i][j] = d.value(columns[j], d.Param(n), text(i, j))
		}
	}
	into := "INSERT INTO " + rel + " (" + d.Columns(columns) + ") "
	if d.InsertRows != nil {
		return into + d.InsertRows(params)
	}
	tuples := make([]string, rows)
	for i, row := range params {
		tuples[i] = "(" + strings.Join(row, ", ") + ")"
	}
	return into + "VALUES " + strings.Join(tuples, ", ")
}

// ImportWidth refuses rows that do not hold a cell per column. first is the number of the first row.
func ImportWidth(rows []*dbselectv1.Row, columns int, first uint64) error {
	for i, row := range rows {
		if got := len(row.GetCells()); got != columns {
			return &RowError{Row: first + uint64(i), Err: fmt.Errorf("it has %d values for %d columns", got, columns)}
		}
	}
	return nil
}
