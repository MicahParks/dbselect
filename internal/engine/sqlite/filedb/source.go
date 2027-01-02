// Package filedb serves tables that are not a database's as one: a read-only connection whose SQL is SQLite's. A
// Source gives named tables, their columns, and their rows, from wherever it reads them; the package makes each a
// virtual table of a SQLite database in memory, and holds every statement to reading those tables. No statement writes,
// and none reaches a file, whoever sends it.
//
// A table that only scans its rows is a whole one: SQL pages, filters, sorts, and joins it. One that does so faster
// itself is a Reader too, and the grid reads it by that.
package filedb

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Source is the tables of one connection. It is closed with the connection, after the last read of it.
type Source interface {
	// Info is what the connection says of itself: the package fills in what is the same of every source.
	Info() engine.Info
	// Tables are in the order they are listed, and are always the same. No two names are alike but for the case of
	// their letters.
	Tables() []Table
	Close()
}

// Growing is a Source that finds its tables as it reads: Tables returns more of them each time, after those before, and
// the columns of each are final. A statement that names one not found yet waits for it.
type Growing interface {
	Source
	// Grown returns once there are more than n tables, and is false once no more will come.
	Grown(ctx context.Context, n int) (bool, error)
}

// Explaining is a Source that also knows the names of what has no rows in it, as a view.
type Explaining interface {
	Source
	// Missing is why a name, as SQL has it, is none of the tables, and nil where it is nothing's.
	Missing(name string) error
}

// Placed is a Table of a schema other than main. SQLite holds few schemas at once: a table of any more is named with
// its own in main, as "schema.table".
type Placed interface {
	Table
	Schema() string
}

// Table is one table of a source. Any number of calls may read it at once.
type Table interface {
	Name() string
	// Comment says where the table is from, as a file's path. It may be empty.
	Comment() string
	// Columns are the table's as far as is known: their types may still change until Ready returns. There are no more
	// than 2,000, and no two names are alike but for the case of their letters.
	Columns() []Column
	// Ready returns once Columns and Count are final, or with the reason the table cannot be read.
	Ready(ctx context.Context) error
	// Count is how many rows there are, once Ready has returned.
	Count() int64
	// Scan reads the rows from one on, the first being 0, in an order that is the same every time.
	Scan(ctx context.Context, from int64) (Rows, error)
}

// Changing is a Table that knows when what it is read from is no longer what was opened.
type Changing interface {
	Table
	Changed() error
}

// Rows are a scan's.
type Rows interface {
	// Next moves to the next row. It is false after the last, and where the rows cannot be read on: Err says which.
	Next(ctx context.Context) bool
	// Value is the row's value in a column, by its place in Columns. It holds until Next.
	Value(column int) Value
	Err() error
	Close()
}

// Lazy are Rows that read a value when it is asked for, and so may fail there.
type Lazy interface {
	Rows
	// Failed is why the last Value could not be read, nil where it was. A statement that asked for it ends with that.
	Failed() error
}

type Column struct {
	Name string
	Type Type
	// Declared is the type's name where the source has one of its own, and Category what its values are shown as.
	Declared string
	Category dbselectv1.TypeCategory
	// Single is a Real of 32 bits, whose Value is the shortest number that reads back as it.
	Single bool
	// AnyCase is a Text that SQL compares, sorts, and groups without regard to the case of its letters or to spaces at
	// its end, as the server it is from does.
	AnyCase bool
}

func (c Column) declared() string {
	if c.Declared != "" {
		return c.Declared
	}
	return types[c.Type].declared
}

func (c Column) category() dbselectv1.TypeCategory {
	if c.Category != dbselectv1.TypeCategory_TYPE_CATEGORY_UNSPECIFIED {
		return c.Category
	}
	return types[c.Type].category
}

// Type is what a column's values are.
type Type int

const (
	Text Type = iota
	Integer
	Real
	// Boolean is 0 or 1, an Integer's Value.
	Boolean
	// Date and Timestamp are text as SQLite's date functions read it: 2026-01-31, and 2026-01-31 15:04:05.
	Date
	Timestamp
	Blob
	// JSON is text of that form.
	JSON
	// Decimal is a number as text, every digit kept: SQL compares and sorts it by its value, and adds it as a float.
	Decimal
)

var types = map[Type]struct {
	declared string
	category dbselectv1.TypeCategory
}{
	Text:      {"TEXT", dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT},
	Integer:   {"INTEGER", dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	Real:      {"REAL", dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	Boolean:   {"BOOLEAN", dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL},
	Date:      {"DATE", dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
	Timestamp: {"TIMESTAMP", dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
	Blob:      {"BLOB", dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY},
	JSON:      {"JSON", dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
	Decimal:   {"DECIMAL", dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
}

// Value is one value: NULL where it is the zero Value.
type Value struct {
	kind  kind
	whole int64
	float float64
	bytes []byte
}

type kind uint8

const (
	null kind = iota
	integer
	float
	text
	blob
)

// Each hands the value to the one of the four that takes its class. NULL goes to none.
func (v Value) Each(whole func(int64), real func(float64), characters, bytes func([]byte)) {
	switch v.kind {
	case integer:
		whole(v.whole)
	case float:
		real(v.float)
	case text:
		characters(v.bytes)
	case blob:
		bytes(v.bytes)
	}
}

func IntegerValue(v int64) Value { return Value{kind: integer, whole: v} }
func RealValue(v float64) Value  { return Value{kind: float, float: v} }

// TextValue is UTF-8 text, and BlobValue bytes. Neither is kept past the row's Next.
func TextValue(v []byte) Value { return Value{kind: text, bytes: v} }
func BlobValue(v []byte) Value { return Value{kind: blob, bytes: v} }

// Reader is a Table that pages, filters, and sorts itself, for one that does it faster than SQL would.
type Reader interface {
	Table
	// Page reads a page of the rows a query keeps. Its count is not exact while the table is not Ready.
	Page(ctx context.Context, q Query, offset uint64, limit uint32) ([]*dbselectv1.Row, *dbselectv1.RowCount, error)
	CountRows(ctx context.Context, q Query) (uint64, error)
	// Distinct is a column's commonest values, and whether there are more than limit.
	Distinct(ctx context.Context, column string, limit uint32) (values []*dbselectv1.DistinctValue, more bool, err error)
}

// Streamer is a Reader that hands over all of a query's rows quicker than by its pages, a few thousand at a time.
type Streamer interface {
	Reader
	Each(ctx context.Context, q Query, send func(rows []*dbselectv1.Row) error) error
}

// Query is what the grid asks of a Reader. It means what the same means of an engine's table, and a filter that names
// no column is one that any may match.
type Query struct {
	Filters []*dbselectv1.ColumnFilter
	Sort    []*dbselectv1.SortKey
	// Where is the rows a condition in SQL holds for, nil without one, and Condition its text, by which one query is
	// told from another.
	Where     *RowSet
	Condition string
}

// RowSet is a set of a table's rows.
type RowSet struct {
	bits []uint64
	n    int64
}

func (s *RowSet) add(row int64) {
	at := int(row / 64)
	for at >= len(s.bits) {
		s.bits = append(s.bits, 0)
	}
	s.bits[at] |= 1 << (row % 64)
	s.n++
}

// Has reports a row in the set, the first being 0.
func (s *RowSet) Has(row int64) bool {
	at := int(row / 64)
	return at < len(s.bits) && s.bits[at]&(1<<(row%64)) != 0
}

// Len is how many rows are in the set.
func (s *RowSet) Len() int64 { return s.n }
