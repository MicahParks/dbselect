package engine

import (
	"context"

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
	Why string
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
	// Tagged is a column whose Read begins a value with a letter for the class it is stored in. A reader puts a b
	// before one that the driver hands over as bytes.
	Tagged bool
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
}

// DataReader is a connection of its own, whose reads see the database at one moment where the engine can hold one.
type DataReader interface {
	// ReadData runs st and hands row each row's values, NULL as nil, which it must not keep past its return.
	// columns are what st selects.
	ReadData(ctx context.Context, st DataStatement, columns []DataColumn, row func(values [][]byte) error) error
	// Moves says why two reads may see the rows at two moments; empty where they cannot.
	Moves() string
	Close()
}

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

// DataComparer is an engine whose tables' rows are compared with another database's, and written to match them.
type DataComparer interface {
	DB
	SchemaDiagrammer
	DataDialect() DataDialect
	DataTable(ctx context.Context, schema, name string) (DataTable, error)
	// Referencing lists the foreign keys that point at a table, from any schema.
	Referencing(ctx context.Context, schema, name string) ([]ForeignKey, error)
	// DataReader opens a snapshot. beside is a reader that runs while a DataWriter of the same database holds its
	// changes: it must not wait for them.
	DataReader(ctx context.Context, beside bool) (DataReader, error)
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

// DataTableOf is what every engine's DataTable takes from its Relation: column says how a column is read and written.
func DataTableOf(r *dbselectv1.RelationDetails, column func(c *dbselectv1.ColumnDetails) DataColumn) DataTable {
	t := DataTable{Schema: r.GetSchema(), Name: r.GetName(), Rows: r.GetEstimatedRows()}
	named := make(map[string]bool, len(r.GetColumns()))
	for _, c := range r.GetColumns() {
		named[c.GetName()] = true
		out := column(c)
		out.Name, out.Declared, out.Nullable = c.GetName(), c.GetDataType(), c.GetNullable()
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
	for _, i := range r.GetIndexes() {
		if i.GetUnique() && !sameColumns(i.GetColumns(), t.Key) {
			t.Unique = true
		}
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
