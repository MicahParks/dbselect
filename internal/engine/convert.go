package engine

import (
	"context"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// TextUnit is what a text column's length counts.
type TextUnit int

const (
	UnitCharacters TextUnit = iota
	UnitBytes
	// UnitUTF16 counts a character past the first 65,536 twice, as SQL Server's nvarchar does.
	UnitUTF16
)

// ColumnType is what a column's type holds, in terms no engine owns. Each engine reads its own types into one and
// names the type of its own that holds one, so a table is made in another database, and a value is held to what the
// new column takes, with no rule for a pair of engines.
type ColumnType struct {
	Kind DataKind
	// Bits is an integer's size, 8 to 64, or a float's, 32 or 64; 0 for a number told by its digits.
	Bits     int
	Unsigned bool
	// Digits is how many a number holds in all, 0 where its type says none, and Scale how many of them after its
	// point, or AnyScale.
	Digits, Scale int
	// NaN and Infinite are a number that may be neither finite nor text.
	NaN, Infinite bool
	// Length is the most a KindText holds, counted in Unit, or a KindBytes in bytes; 0 where there is no limit.
	Length int
	Unit   TextUnit
	// Bytes is the most a KindText holds in bytes beside its Length, 0 where there is no such limit.
	Bytes int
	// Fixed is a column that fills a value to its length.
	Fixed bool
	// Fraction is DataType's.
	Fraction int
	Zoned    bool
	// First and Last are the first and the last a date, a time, or a moment may be, as its kind's text; empty where
	// there is no limit.
	First, Last string
	// Skipped are the first and the last of the days the column's calendar leaves out.
	Skipped [2]string
	// Special is a date or a moment the column takes and no calendar names: an infinity, a year before the first, a
	// zero date. Only a column with the same Special takes it.
	Special string
	// NoZero is a KindText that holds no zero character, and a KindJSON that holds no escaped one.
	NoZero bool
	// EmptyNull is DataType's.
	EmptyNull bool
	// Doubles is a KindJSON whose numbers past a 64-bit integer are kept as 64-bit floats.
	Doubles bool
	// OneName is a KindJSON that keeps one value of a name an object holds twice, or refuses it.
	OneName bool
	// Narrow is a KindText kept in the database's own character set: ConvertTarget.Holds.
	Narrow bool
	// Labels are the values an enum takes, in their order.
	Labels []string
	// Loose is a column that may hold a value its type does not name, as any of SQLite's may.
	Loose bool
}

// Fits reports text no longer than the column holds.
func (t ColumnType) Fits(text []byte) bool {
	if t.Bytes > 0 && len(text) > t.Bytes {
		return false
	}
	return t.Length == 0 || len(text) <= t.Length || t.Measure(text) <= t.Length
}

// Measure is text's length in the column's unit.
func (t ColumnType) Measure(text []byte) int {
	switch t.Unit {
	case UnitBytes:
		return len(text)
	case UnitUTF16:
		n := 0
		for _, r := range string(text) {
			if n++; r > 0xFFFF {
				n++
			}
		}
		return n
	}
	return utf8.RuneCount(text)
}

// Cut is text's start, as much of it as the column holds.
func (t ColumnType) Cut(text []byte) []byte {
	bytes, units := 0, 0
	for bytes < len(text) {
		r, size := utf8.DecodeRune(text[bytes:])
		more := 1
		switch {
		case t.Unit == UnitBytes:
			more = size
		case t.Unit == UnitUTF16 && r > 0xFFFF:
			more = 2
		}
		if (t.Length > 0 && units+more > t.Length) || (t.Bytes > 0 && bytes+size > t.Bytes) {
			break
		}
		bytes, units = bytes+size, units+more
	}
	return text[:bytes]
}

// ConvertSource is what a conversion reads: a Converter, or a dump of one's database.
type ConvertSource interface {
	DataComparer
	Comparison() Comparison
	// ColumnType reads a type as a column declares it, by any of the names the engine takes for it. ok is false for
	// a type the engine does not have, or one whose values the app does not write.
	ColumnType(declared string) (t ColumnType, column DataColumn, ok bool)
	// Carry is a column of the engine's own type read as one any engine has, for a database that lacks it, and what
	// that is, as a sentence says it; false where it cannot be read so.
	Carry(c DataColumn) (t ColumnType, column DataColumn, as string, ok bool)
	// Folded are a schema's text columns whose values are compared without their case, as table and column.
	Folded(ctx context.Context, schema string) (map[[2]string]bool, error)
	// Remains lists what a schema holds beyond its tables and their columns, keys, and indexes: its views,
	// routines, triggers, and sequences, each with its source.
	Remains(ctx context.Context, schema string) ([]Remainder, error)
}

// Converter is an engine whose tables are made in another database, and that takes another's.
type Converter interface {
	ConvertSource
	SchemaComparer
	BulkLoader
	// Convert reads what the database holds that a table made in it must fit.
	Convert(ctx context.Context, schema string) (*ConvertTarget, error)
}

// ConvertTypes is what a Converter knows of its engine's types with no server to ask.
type ConvertTypes interface {
	Comparison() Comparison
	DataDialect() DataDialect
	ColumnType(declared string) (t ColumnType, column DataColumn, ok bool)
	Carry(c DataColumn) (t ColumnType, column DataColumn, as string, ok bool)
}

// ConvertedDump is a DumpFile whose tables are made in a database.
type ConvertedDump interface {
	DumpFile
	// ConvertSource is a schema of the dump. It waits for the dump to be read, and is an error where it is not.
	ConvertSource(ctx context.Context, schema string) (ConvertSource, error)
}

// DoubtedSource is a ConvertSource that may hold other rows than its database did.
type DoubtedSource interface {
	// Doubt says so of the tables named, as a sentence of the plan; empty where it is so of none.
	Doubt(tables []string) string
}

// Remainder is an object a conversion leaves behind.
type Remainder struct {
	// Kind is what a sentence calls it: "view", "function", "trigger".
	Kind string
	Name string
	// Table is a trigger's.
	Table  string
	Source string
	// Why says why it stays behind, where that is not that it is no table.
	Why string
}

// ConvertTarget is how a database makes a table given in terms no engine owns.
type ConvertTarget struct {
	// Fold is a name in the case the engine gives one that is not quoted; nil where it keeps a name as it is.
	Fold func(name string) string
	// TablesByCase and ColumnsByCase report two names that differ only by case as two names.
	TablesByCase, ColumnsByCase bool
	// NameLength is the longest name, in bytes where NameBytes is set, else in characters.
	NameLength int
	NameBytes  bool
	// Taken are the names in the schema a table, a key, or an index cannot have again, and Tables those of them that
	// are tables or views.
	Taken, Tables []string
	// Type names the type of the engine that holds t. key is a column of a key or an index, whose length is bounded.
	Type func(t ColumnType, key bool) string
	// Holds reports a character the database's own character set has; nil where it has them all.
	Holds func(r rune) bool
	// Collate follows a text column's type: the characters it holds, and what it tells apart. folded is a source
	// that compares without case, and key a column of a key, which tells apart every value the source's does.
	Collate func(t ColumnType, folded, key bool) string
	// FoldsCase and KeepsCase are how a text column compares after Collate, for a folded source and another.
	FoldsCase, KeepsCase bool
	// Known reports a type the engine names as its own that this database does not have; nil where none can be.
	Known func(ctx context.Context, declared string) (bool, error)
	// Unindexed says why a column of a type cannot be in a key or an index; empty where it can.
	Unindexed func(t ColumnType) string
	// Identity follows the type of a column the database numbers, and Numbers reports a type one may have. OneIdentity
	// is a table that has one such column at most, and KeyIdentity one that has it first in its primary key.
	Identity    string
	Numbers     func(t ColumnType) bool
	OneIdentity bool
	KeyIdentity bool
	// Invisible follows the type of a column that SELECT * leaves out, before Identity; empty where a converted table
	// has none.
	Invisible string
	// SoleIdentity is a table whose number is its whole primary key.
	SoleIdentity bool
	// Inline is an engine that takes a table's keys and checks only as the table is made.
	Inline bool
	// Orphans counts, by the table referenced, the rows of the table it is given whose key has no row there, for an
	// engine that keeps a key its rows break.
	Orphans string
	// RowBytes bounds the bytes of a table's columns together where the engine refuses a longer row, and Width is
	// what a column adds; 0 where there is no limit.
	RowBytes int
	Width    func(t ColumnType) int
	// PageBytes bounds what a row keeps in its page, whatever is kept apart from it, and InPage is the most a column
	// does, with the type that keeps less there, of KindNone where none does; nil where there is no such limit.
	PageBytes int
	InPage    func(t ColumnType) (bytes int, apart ColumnType)
	// IndexBytes is the most a key's columns may come to by Width, 0 where there is no such limit.
	IndexBytes int
	// IndexesByTable is an engine where two tables may each have an index of one name.
	IndexesByTable bool
	// OneNull is a unique key that holds NULL once, as SQL Server's does.
	OneNull bool
	// Actions are what a foreign key may do on delete, beside nothing.
	Actions []string
	// OneCascade is an engine that refuses a key whose action would reach one table by two ways, or its own.
	OneCascade bool
	// Young reports the error of a snapshot that reads a table made only seconds before it; nil where there is none.
	Young func(err error) bool
	// Expressions are the engine's own spellings of what a default or a check may call.
	Expressions ConvertExpressions
}

// ConvertExpressions spell what a default or a check is translated to. One left empty is not translated.
type ConvertExpressions struct {
	// Now is the moment, UTC the same as a date and a time in UTC, Today the date, and UUID a new one. NowDigits is a
	// Now that must say as many digits of a second as its column keeps.
	Now, UTC, Today, UUID string
	NowDigits             bool
	// True and False are a boolean column's values.
	True, False string
	// Length is a text's length in characters, with %s for the text.
	Length string
	// Concat is ||, or empty where the engine has a function instead.
	Concat string
	// Spelled writes each operator and function of an expression (Dialect.Op, Dialect.Func).
	Spelled Dialect
	// Text writes text as a literal, and Bytes bytes.
	Text  func(text string) string
	Bytes func(value []byte) string
	// Date, Time, and Moment write a literal of the kind, with %s for its quoted text; the text alone where empty.
	Date, Time, Moment string
	// Wrap is a default of long text, bytes, or JSON in the parentheses MySQL asks for.
	Wrap bool
}

// FoldLower and FoldUpper are the cases an engine gives a name that is not quoted.
func FoldLower(name string) string { return strings.ToLower(name) }

func FoldUpper(name string) string { return strings.ToUpper(name) }

// CreateTableWith is a table with its keys and checks in one statement, for an engine that adds none later.
func (d Dialect) CreateTableWith(rel string, t *dbselectv1.TableSpec, constraints []*dbselectv1.ConstraintSpec) (Statement, error) {
	st, err := d.CreateTable(rel, t)
	if err != nil || len(constraints) == 0 {
		return st, err
	}
	// SQLite, whose keys come so, takes no schema before the table one references: it is always the key's own.
	quote := d.Quote
	d.Quote = func(parts ...string) string { return quote(parts[len(parts)-1:]...) }
	body := strings.TrimSuffix(st.SQL, "\n)")
	for _, c := range constraints {
		clause, err := d.ConstraintClause(c)
		if err != nil {
			return Statement{}, err
		}
		body += ",\n  " + clause
	}
	return DDL(body + "\n)"), nil
}

// OwnIndexes are a table's indexes beside its keys': plain ones, a list of columns in the engine's own method, and
// the rest, which no other engine makes alike.
func OwnIndexes(c Comparison, r *dbselectv1.RelationDetails) (plain []*dbselectv1.IndexSpec, other []*dbselectv1.Index) {
	k := &comparer{c: c}
	for _, i := range k.indexes(r) {
		// What a unique index has beside its columns may say which rows it takes: NULLS NOT DISTINCT does.
		if spec := k.indexSpec(r, i); spec != nil && (spec.GetBeyond() == "" || !spec.GetUnique()) {
			spec.ClearBeyond()
			plain = append(plain, spec)
			continue
		}
		other = append(other, i)
	}
	return plain, other
}

// CheckCondition is a check's condition, and DeleteAction a foreign key's action, NO ACTION where it names none.
func CheckCondition(c *dbselectv1.Constraint) string { return checkOf(c) }

func DeleteAction(c *dbselectv1.Constraint) string { return onDeleteOf(c) }

// WithTable is a context in which a table a conversion is to make, by the statements given, is planned as if it were
// there.
func WithTable(ctx context.Context, schema, name string, stmts []Statement) context.Context {
	return context.WithValue(ctx, plannedKey{}, &planned{schema: schema, tables: map[string][]Statement{name: stmts}})
}
