package engine

import (
	"context"
	"time"
)

// Exported is what a file says of the table it was exported from, its rows to be edited and brought back.
type Exported struct {
	// Engine names the database's engine, and Database tells it from another.
	Engine, Database string
	// Salt is what Database was made with.
	Salt          string
	Schema, Table string
	// Part is an export of some of the table's rows.
	Part    bool
	At      time.Time
	Columns []string
	// Left are the table's columns that were not exported.
	Left []string
	// Marked is a file that still numbers its rows, so each is known for the one it was exported as.
	Marked bool
	// Others are the workbook's other tables that number rows of the export as well.
	Others []string
	// Refused says why the file cannot be compared as it is read; empty where it can.
	Refused string
}

// EditedSource is a WrittenSource some of whose files were exported to be edited, and hold the rows as they were.
type EditedSource interface {
	WrittenSource
	// Exported is what a table's file says of its export. It is nil where the file is no such export, and an error
	// where it is one whose record cannot be read.
	Exported(ctx context.Context, table string) (*Exported, error)
}

// EditedReader reads the rows of an EditedSource beside the ones that were exported.
type EditedReader interface {
	WrittenReader
	// ReadEdited is ReadWritten of an Exported table, each row with its Edit, and with a row for each exported one that
	// the file no longer has.
	ReadEdited(ctx context.Context, table string, columns []EditedColumn, key func(out []byte, values [][]byte) []byte, row func(r WrittenRow) error) error
}

// EditedColumn is a column of the file, and the one of the database's table it is compared with. One without a Name is
// not in the file, or not compared, and only what it was exported as is asked for: those come last.
type EditedColumn struct {
	Name, Target string
	Type         DataType
	Key          bool
}

// RowEdit is what a row is beside the one it was exported as. A place in it is a column's in ReadEdited.
type RowEdit struct {
	// Known is a row that was exported: Old are its values then, and Sums the SHA-256 of those too long to be kept, by
	// their places. A value is as a file writes it.
	Known bool
	Old   [][]byte
	Sums  map[int][]byte
	// Kept are the values no one edited, and ByExcel those of them that Excel changed by itself.
	Kept, ByExcel []bool
	// Formulas are the values that a formula computes.
	Formulas []bool
	// Gone is an exported row the file no longer has. Its values are Old. Doubt is one that may be there all the same.
	Gone, Doubt bool
	// Unproven is a row that may not be the one its values are of: it is known by its key alone, its number gone or
	// another's, or it has an edit in one of the Moved columns, whose values were sorted or shifted without the rest of
	// their rows, or it is Covered, in a run of cells filled at once of which the sheet hides some.
	Unproven bool
	Moved    []bool
	Covered  bool
	// Hidden is a row the sheet does not show.
	Hidden bool
	// Fresh is a new row without a key, which the database is to number.
	Fresh bool
	// Why says why the row is not compared, and Column the place of the value at fault, below zero where the whole row
	// is. Lost is a row that may be any of the table's.
	Why    string
	Column int
	Lost   bool
}
