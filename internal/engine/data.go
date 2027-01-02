package engine

import (
	"context"
	"slices"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// DataKind is what a column's values are, in one word for every engine: two columns are compared, and one is written
// from the other, by their kinds, so no rule names a pair of engines or a pair of types.
type DataKind int

const (
	// KindNone is a column a compare leaves out: DataType.Why says why.
	KindNone DataKind = iota
	KindNumber
	KindFloat
	KindBool
	KindText
	KindBytes
	KindDate
	KindTime
	// KindTimestamp is a date and a time with no zone, KindInstant one that names a moment.
	KindTimestamp
	KindInstant
	KindUUID
	KindJSON
	// KindOwn is a type of the engine's own, compared as its text and only with the same type of the same engine.
	KindOwn
	// KindWritten is text as a file has it, of no type of its own: every kind but KindOwn reads its own values from it.
	KindWritten
)

const (
	// AnyScale is a number that keeps every digit after its point.
	AnyScale = -1
	// FractionDatetime is SQL Server's datetime, which keeps a 300th of a second; FractionMinute its smalldatetime.
	FractionDatetime = -1
	FractionMinute   = -2
)

// DataType is a column's type as a compare sees it: its kind, and what of a value the column keeps.
type DataType struct {
	Kind DataKind
	// Scale is how many digits a number keeps after its point, or AnyScale.
	Scale int
	// Fraction is how many digits of a second a time keeps, or one of the two constants.
	Fraction int
	// Bits is a float's size, 32 or 64. On a KindNumber it is a column that keeps what no 64-bit integer holds as a
	// float of that size, as SQLite's does.
	Bits int
	// Length is the bytes a KindBytes holds at most, 0 where it says none.
	Length int
	// Padded is a column that fills a value to its length, with spaces or zero bytes, which a compare passes over.
	Padded bool
	// EmptyNull is a column that keeps empty text as NULL, as Oracle's do.
	EmptyNull bool
	// Zoned is a KindInstant that keeps the offset it was written with.
	Zoned bool
	// Own names a KindOwn's type.
	Own string
	// Region is a KindOwn of a date and a time, with nine digits of a second and the zone that names them. It keeps
	// Fraction digits.
	Region bool
	Why    string
}

// DataColumn is a column as a compare reads it and a sync writes it. A value goes both ways as its kind's text, a
// KindBytes as its bytes: a number in digits, true or false, a date as 2026-01-31, a time as 15:04:05.999, a timestamp
// as the two with a space between. A KindInstant is read in UTC or with its offset, and written in UTC, followed by its
// offset where it is Zoned.
type DataColumn struct {
	Name     string
	Declared string
	// Base is the type beneath one the database's owner made, a domain or an alias; empty where Declared is it.
	Base     string
	Type     DataType
	Nullable bool
	// Computed says why the database alone writes the column, for one a compare leaves out until it is asked for.
	Computed string
	// Identity is a column the database numbers, which an insert gives its number all the same.
	Identity bool
	// Fixed says why an update cannot set the column; empty where it can.
	Fixed string
	// Always is a column every update must set, since one that leaves it out changes it: MySQL's ON UPDATE.
	Always bool
	// Alone is a column no insert of several rows can hold: Oracle's LOBs.
	Alone bool
	// Show is what of the value is shown, all of it where nil.
	Show func(value []byte) string
	// Read selects the column as that text, and Order is what sorts its rows as Go compares it. Write renders a
	// parameter holding the text as the column's value, and Match as what the column is compared with, Write where
	// nil. Each is the expression it is given where nil.
	Read, Order, Write, Match func(expr string) string
	// By is what the column is compared by.
	By Compared
	// Seek is Match for a value that the column may have no characters for, which finds no row with it and is no error.
	Seek func(expr string) string
	// Tagged is a column whose Read begins a value with a letter for the class it is stored in. A reader puts a b
	// before one that the driver hands over as bytes.
	Tagged bool
	// Text writes what Read gives as the column's text, for a type whose database writes none that holds all of it.
	Text func(value []byte) []byte
	// Compare orders two values of a KindOwn as Order does, by their bytes where nil.
	Compare func(a, b []byte) int
	// Arg is the parameter that holds a value, its text or its bytes where nil.
	Arg func(value []byte) (any, error)
	// Refuse says why the column would keep another value than the one it is given, where the database keeps it and
	// says nothing.
	Refuse func(value []byte) error
	// As is what a compare takes a value for once it is read, as a conversion made it; false is a row the conversion
	// left out. nil takes each as it is.
	As func(value []byte) ([]byte, bool)
	// Exact is the column read and written as it is stored, for a pair with one whose Exact has the same Own.
	Exact *DataColumn
	// Shown has the Type, Read, Order, and Arg of the column as a result shows it, for a pair with a file, which has no
	// more of a value than that, or with a column whose Exact is another type. Nil is a column that shows each of its
	// values as its kind's text.
	Shown *DataColumn
	// Native is what a KindWritten's text is on the server that wrote it, for a pair with a column of that type there.
	Native *NativeType
	// Excel is a KindWritten of a workbook, whose values Excel may have changed by itself.
	Excel bool
	// Default is a column the database fills where an insert leaves it out, and Numbered one it numbers.
	Default, Numbered bool
}

// NativeType is a KindOwn's type of an engine.
type NativeType struct {
	Engine dbselectv1.Engine
	Own    string
}

// DataTable is a table as a compare plans it.
type DataTable struct {
	Schema, Name string
	// Only is a table read and changed without the rows of those that inherit from it, which are tables of their own.
	Only    bool
	Columns []DataColumn
	// Key is the columns that name one row, none where the table has no such columns.
	Key []string
	// Unique reports a unique key beside Key: a row's value there may be one another row gives up.
	Unique bool
	// Indexes are the columns of each index a row is found by, its key's among them.
	Indexes []DataIndex
	// ForeignKeys are the keys the table holds.
	ForeignKeys []DataForeignKey
	// Triggers are its enabled triggers, which fire as a sync writes.
	Triggers []string
	// Rows is the planner's estimate, negative where there is none.
	Rows float64
	// NoSync says why a sync cannot write the table, NoInsert why it cannot insert into it; empty where it can.
	NoSync, NoInsert string
	// Moves says why the table's rows may change under a snapshot; empty where they cannot.
	Moves string
	// Hidden says why the login may be shown fewer rows than the table holds, or other values; empty where it is not.
	Hidden string
	// Unsure says why that cannot be known for this login.
	Unsure string
	// Sorted is the SELECT that reads rows in an order, where the engine's own would hold them all in memory; nil where
	// it does not.
	Sorted func(selected, from, where, order string) string
}

// AsShown is the column read and written by what a result shows of its values.
func (c DataColumn) AsShown() DataColumn {
	if s := c.Shown; s != nil {
		c.Type, c.Read, c.Order, c.Arg = s.Type, s.Read, s.Order, s.Arg
		c.Tagged, c.Show, c.Compare, c.Exact, c.Shown = false, nil, nil, nil, nil
	}
	return c
}

// ForFile is the table as a compare with a file reads and writes it.
func (t DataTable) ForFile() DataTable {
	t.Columns = slices.Clone(t.Columns)
	for i, c := range t.Columns {
		t.Columns[i] = c.AsShown()
	}
	return t
}

// DataIndex is an index's columns in its order, those before the first that is an expression.
type DataIndex struct {
	Columns []string
	Unique  bool
}

type DataForeignKey struct {
	Name       string
	Columns    []string
	RefSchema  string
	RefTable   string
	RefColumns []string
}

// DataStatement is one statement of a sync. An argument is nil, a string, a KindBytes' []byte, or what Arg makes.
type DataStatement struct {
	SQL  string
	Args []any
	// Rows is what SQL reads, said for a reader that runs none.
	Rows *DataRows
}

// DataRows is a read of a table's rows.
type DataRows struct {
	Table, Where string
	Columns      []string
	// Key appends the bytes a row is sorted by, nil where any order will do. It is called from several goroutines at
	// once.
	Key func(out []byte, values [][]byte) []byte
}

// MayMiss ends what a Moves says where a read may pass over a row, and not only see it at another moment.
const MayMiss = "may be missed or read twice"

// DataReader is a connection of its own, whose reads see the database at one moment where the engine can hold one.
type DataReader interface {
	// ReadData runs st and hands row each row's values, NULL as nil, which it must not keep past its return.
	// columns are what st selects.
	ReadData(ctx context.Context, st DataStatement, columns []DataColumn, row func(values [][]byte) error) error
	// Moves says why two reads may see the rows at two moments; empty where they cannot.
	Moves() string
	Close()
}

// RowsOnly is a DataReader that runs no SQL: it reads a DataStatement's Rows.
type RowsOnly interface{ ReadsRowsOnly() }

// DataWriter is one transaction over as many tables as a sync writes, on a connection of its own.
type DataWriter interface {
	ReadData(ctx context.Context, st DataStatement, columns []DataColumn, row func(values [][]byte) error) error
	// ExecData runs the statements in order, together where the engine takes them so, and stops at the first the
	// database refuses. changed holds the rows each that ran changed.
	ExecData(ctx context.Context, stmts []DataStatement) (changed []int64, err error)
	Commit(ctx context.Context) error
	// Rollback keeps nothing, and closes the connection. It does nothing after Commit.
	Rollback()
}

// DataDialect is how an engine spells what a sync runs.
type DataDialect struct {
	Dialect
	// MaxParams is the most parameters a statement takes, InsertBatch the most rows an insert holds. An insert of
	// more than one is set inside Savepoints, to find the row of it the database refused.
	MaxParams   int
	InsertBatch int
	Savepoints  Savepoints
	// LockHint follows a table's name, and LockClause ends a query, to hold the rows it reads until the commit.
	LockHint, LockClause string
	// LockTable is the statement that keeps every other session from adding a row to a table until the commit, for an
	// engine that lets one add a row that references a row held. Nil is one that does not, or whose LockHint on the
	// table that references it is enough.
	LockTable func(rel string) string
	// Overriding follows an insert's columns where it gives an identity its value.
	Overriding string
	// IdentityInsert is the statement that lets a table's inserts give its identity a value, and the one that ends
	// that; nil where none is needed.
	IdentityInsert func(rel string, on bool) string
	// Literal writes a value into a script; nil is a value the script cannot hold, said by the error.
	Literal func(c DataColumn, value []byte) (string, error)
	// Script is what a script of the engine's begins and ends with, around its transaction.
	Script DataScript
}

type DataScript struct {
	Begin, End []string
	// Note is said at the script's head, where another tool that runs it needs telling.
	Note string
}

// Savepoints are the statements that set, release, and return to a savepoint; Release is empty where none is needed.
type Savepoints struct {
	Set, Release, RollbackTo string
}

// MovedSequence is a sequence a sync moved past the values it wrote: Column is the column it numbers.
type MovedSequence struct {
	Table, Column, Next string
}

// DataSource is an engine whose tables' rows are compared with another's: a DataComparer, or a WrittenSource.
type DataSource interface {
	DB
	DataTable(ctx context.Context, schema, name string) (DataTable, error)
	// DataReader opens a snapshot. beside is a reader that runs while a DataWriter of the same database holds its
	// changes: it must not wait for them.
	DataReader(ctx context.Context, beside bool) (DataReader, error)
}

// WrittenSource is a DataSource of files, whose values are KindWritten and which nothing writes: no target of a sync.
// Its DataReader is a WrittenReader.
type WrittenSource interface {
	DataSource
	DataTables() []string
	// Opening tells one opening of a table's file from another: it equals what it was until the file is opened again.
	Opening(table string) any
	// MatchWritten compares a table of its own with one of another's. progress is given the share of the work done.
	MatchWritten(ctx context.Context, table string, other WrittenSource, theirs string, how WrittenMatch, progress func(done float64)) (*WrittenMatched, error)
}

// SchemaSource is a DataSource of several schemas whose tables' rows are read a schema at a time.
type SchemaSource interface {
	DataSource
	// InSchema is the source of one schema alone, a WrittenSource.
	InSchema(schema string) DataSource
}

// WrittenReader reads rows no SQL sorts.
type WrittenReader interface {
	DataReader
	// ReadWritten hands row each row that where keeps, in the order of the bytes key appends for it, and the file's own
	// where those are alike. key is called from several goroutines at once, with the columns' values.
	ReadWritten(ctx context.Context, table, where string, columns []string, key func(out []byte, values [][]byte) []byte, row func(r WrittenRow) error) error
}

// WrittenRow is a row of a file. Its values hold until the next is read.
type WrittenRow struct {
	Values [][]byte
	// Number is the row's place in the file, from 1.
	Number uint64
	// Malformed says why its values may not be its columns' own; empty where they are.
	Malformed string
	// Missing are the places of the values the row has no field for, which are nil as an empty field's is.
	Missing []int
	// Edit is what the row is beside the one it was exported as, nil in a file that was not exported to be edited.
	Edit *RowEdit
}

// WrittenMatch is how two files' tables are compared.
type WrittenMatch struct {
	Columns []WrittenPair
	// Key is the places in Columns of those that name one row. Without one, whole rows are compared, each as often as
	// it is there.
	Key []int
	// Where and TheirWhere are the conditions of the rows compared, and Shown how many of each kind are listed.
	Where, TheirWhere string
	Shown             int
	// Each is given every difference, and none is listed. A row of a repeated key is given by itself, as Repeated.
	Each func(d WrittenDifference) error
}

// WrittenPair is a column of each. Numbers and Dates are how far apart two values may be and still be the same, nil
// where they are compared as they are written.
type WrittenPair struct {
	Own, Other            string
	Numbers               *float64
	Dates                 *time.Duration
	IgnoreCase, TrimSpace bool
}

// WrittenMatched is what a compare of two files found: the counts are exact, and the lists the first of each.
type WrittenMatched struct {
	Same, Different, OnlyOwn, OnlyOther, Repeated uint64
	Differ, Own, Other                            []WrittenDifference
	Repeats                                       []WrittenRepeat
}

// WrittenDifference is a row of each, or of one alone. Its values are the columns' of the match, and its own to keep.
type WrittenDifference struct {
	Own, Other *WrittenRow
	// Times is how many such rows there are, above one where whole rows are compared.
	Times uint64
	// Changed are the places in Columns of the values that differ.
	Changed  []int
	Repeated bool
}

// WrittenRepeat is a key that more than one row of a side has: the first of its rows on each, and how many there are.
type WrittenRepeat struct {
	Own, Other         []WrittenRow
	OwnRows, OtherRows uint64
}

// DataComparer is an engine whose tables' rows are compared with another database's, and written to match them.
type DataComparer interface {
	DataSource
	SchemaDiagrammer
	DataDialect() DataDialect
	// Referencing lists the foreign keys that point at a table, from any schema.
	Referencing(ctx context.Context, schema, name string) ([]ForeignKey, error)
	DataWriter(ctx context.Context) (DataWriter, error)
}

// SequenceMover is a DataComparer whose identities do not move past the numbers an insert gave them.
type SequenceMover interface {
	// MoveSequences moves the sequences behind the table's columns that are behind their greatest value. w is the
	// sync's transaction, still open, and nil once it has committed: an engine moves them at the one or the other.
	MoveSequences(ctx context.Context, w DataWriter, schema, name string, columns []string) ([]MovedSequence, error)
	// SequenceScript is the text that does the same at the end of a script, before or after its transaction.
	SequenceScript(schema, name string, columns []string) (text string, after bool)
}

// KeyCounter is a DataComparer that says how far the counter behind a column has come.
type KeyCounter interface {
	// LastNumber is the last number that the counter of the table's column gave, empty for a column that takes one past
	// its highest value, and step what it counts by. It is not ok where the column has no counter that can be read.
	// read runs a statement of so many columns, and answers its first row, nil for none.
	LastNumber(schema, table, column string, read func(st DataStatement, columns int) ([][]byte, error)) (last, step string, ok bool, err error)
}

// DataTableOf is what every engine's DataTable takes from its Relation: column says how a column is read and written.
func DataTableOf(r *dbselectv1.RelationDetails, column func(c *dbselectv1.ColumnDetails) DataColumn) DataTable {
	t := DataTable{Schema: r.GetSchema(), Name: r.GetName(), Rows: r.GetEstimatedRows()}
	named := make(map[string]bool, len(r.GetColumns()))
	for _, c := range r.GetColumns() {
		named[c.GetName()] = true
		out := column(c)
		out.Name, out.Declared, out.Nullable = c.GetName(), c.GetDataType(), c.GetNullable()
		out.Default = c.GetDefaultValue() != "" && !strings.EqualFold(c.GetDefaultValue(), "null")
		out.Numbered = c.GetIdentity() != "" || strings.Contains(strings.ToLower(c.GetDefaultValue()), "nextval")
		if c.GetGenerated() != "" && out.Computed == "" {
			out.Computed = "the database computes it"
		}
		if out.Exact != nil {
			out.Exact.Name, out.Exact.Declared, out.Exact.Nullable = out.Name, out.Declared, out.Nullable
		}
		t.Columns = append(t.Columns, out)
	}
	t.Key = r.GetRowKey()
	for _, k := range t.Key {
		// A row id is where a row is in its own table, which says nothing of another's.
		if !named[k] {
			t.Key = nil
			break
		}
	}
	index := func(columns []string, unique bool) {
		for i, c := range columns {
			if !named[c] {
				columns, unique = columns[:i], false
				break
			}
		}
		if len(columns) > 0 {
			t.Indexes = append(t.Indexes, DataIndex{Columns: columns, Unique: unique})
		}
	}
	index(t.Key, true)
	for _, i := range r.GetIndexes() {
		if i.GetUnique() && !sameColumns(i.GetColumns(), t.Key) {
			t.Unique = true
		}
		index(i.GetColumns(), i.GetUnique())
	}
	for _, c := range r.GetConstraints() {
		switch c.GetKind() {
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION:
			if !sameColumns(c.GetColumns(), t.Key) {
				t.Unique = true
			}
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
			ref := c.GetReferencedSchema()
			if ref == "" {
				ref = r.GetSchema()
			}
			t.ForeignKeys = append(t.ForeignKeys, DataForeignKey{Name: c.GetName(), Columns: c.GetColumns(), RefSchema: ref, RefTable: c.GetReferencedTable(), RefColumns: c.GetReferencedColumns()})
		}
	}
	for _, trigger := range r.GetTriggers() {
		if trigger.GetEnabled() {
			t.Triggers = append(t.Triggers, trigger.GetName())
		}
	}
	return t
}

func sameColumns(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	in := make(map[string]bool, len(a))
	for _, c := range a {
		in[c] = true
	}
	for _, c := range b {
		if !in[c] {
			return false
		}
	}
	return true
}
