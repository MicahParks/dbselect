package sqlite

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var (
	_ engine.DataComparer = (*DB)(nil)
	_ engine.KeyCounter   = (*DB)(nil)
)

var dataDialect = engine.DataDialect{
	Dialect:     dialect,
	MaxParams:   999,
	InsertBatch: 100,
	Savepoints:  engine.Savepoints{Set: "SAVEPOINT dbselect_sync", Release: "RELEASE dbselect_sync", RollbackTo: "ROLLBACK TO dbselect_sync"},
	Literal: func(c engine.DataColumn, value []byte) (string, error) {
		switch {
		case c.Arg != nil:
			v, err := c.Arg(value)
			return storedLiteral(v), err
		case c.Type.Kind == engine.KindBytes:
			return storedLiteral(value), nil
		case c.Type.Kind == engine.KindNumber && engine.Numeral(string(value)):
			return string(value), nil
		}
		return storedLiteral(string(value)), nil
	},
	Script: engine.DataScript{
		Note:  "The sqlite3 shell goes on after an error and keeps the rest: run it with -bail.",
		Begin: []string{"PRAGMA foreign_keys = ON", "BEGIN IMMEDIATE"}, End: []string{"COMMIT"},
	},
}

func (*DB) DataDialect() engine.DataDialect { return dataDialect }

func (d *DB) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	r, err := d.Relation(ctx, schema, name)
	if err != nil {
		return engine.DataTable{}, err
	}
	out := engine.DataTableOf(r, func(c *dbselectv1.ColumnDetails) engine.DataColumn {
		out := dataColumn(c.GetDataType())
		if d.far {
			stored := *out.Exact
			stored.Read = d.farRead(stored.Read)
			out.Exact = &stored
			if out.Read != nil {
				out.Read = d.farRead(out.Read)
			}
			if out.Shown != nil {
				shown := *out.Shown
				shown.Read = d.farRead(shown.Read)
				out.Shown = &shown
			}
		}
		return out
	})
	for i := range out.Columns {
		// The one INTEGER of a key is the row's own number.
		c := &out.Columns[i]
		c.Numbered = len(out.Key) == 1 && out.Key[0] == c.Name && strings.EqualFold(c.Declared, "integer")
	}
	return out, nil
}

// exact reads a float to its last digit, where SQLite's own text stops at the 15th.
func exact(expr string) string {
	return "CASE typeof(" + expr + ") WHEN 'real' THEN " + printed + expr + ") ELSE " + expr + " END"
}

// stored is a column as SQLite keeps it, whatever its type says: each value in the class it was given, told by the
// class's first letter. Two columns whose types convert what they are given alike share affinity.
func stored(affinity string) engine.DataColumn {
	return engine.DataColumn{
		Type: engine.DataType{Kind: engine.KindOwn, Own: affinity},
		Read: func(expr string) string {
			return "CASE typeof(" + expr + ") WHEN 'blob' THEN " + expr + " WHEN 'real' THEN 'r' || " + printed + expr + " + 0.0)" +
				" ELSE substr(typeof(" + expr + "), 1, 1) || " + expr + " END"
		},
		Tagged:  true,
		Order:   func(expr string) string { return expr + " COLLATE BINARY" },
		Compare: compareStored,
		Arg:     storedArg,
		Show:    showStored,
	}
}

func storedArg(value []byte) (any, error) {
	if len(value) == 0 {
		return nil, errors.New("a value with no class")
	}
	switch text := string(value[1:]); value[0] {
	case 'i':
		return strconv.ParseInt(text, 10, 64)
	case 'r':
		return strconv.ParseFloat(text, 64)
	case 'b':
		return value[1:], nil
	default:
		return text, nil
	}
}

func showStored(value []byte) string {
	v, err := storedArg(value)
	if err != nil {
		return string(value)
	}
	switch v := v.(type) {
	case float64:
		if math.IsInf(v, 0) {
			return strings.TrimPrefix(strings.Replace(strconv.FormatFloat(v, 'g', -1, 64), "Inf", "Infinity", 1), "+")
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	case []byte:
		return `\x` + hex.EncodeToString(v)
	}
	return string(value[1:])
}

// compareStored orders as SQLite does: numbers, text, then blobs.
func compareStored(a, b []byte) int {
	rank := func(v []byte) int { return max(0, strings.IndexByte("tb", v[0])+1) }
	if x, y := rank(a), rank(b); x != y {
		return cmp.Compare(x, y)
	}
	if rank(a) > 0 {
		return bytes.Compare(a[1:], b[1:])
	}
	x, _ := storedArg(a)
	y, _ := storedArg(b)
	if i, ok := x.(int64); ok {
		if j, ok := y.(int64); ok {
			return cmp.Compare(i, j)
		}
	}
	return bigFloat(x).Cmp(bigFloat(y))
}

func bigFloat(v any) *big.Float {
	out := new(big.Float).SetPrec(64)
	switch v := v.(type) {
	case int64:
		out.SetInt64(v)
	case float64:
		out.SetFloat64(v)
	}
	return out
}

// floatArg gives a float as one, since the text of an infinity is text to SQLite.
func floatArg(value []byte) (any, error) {
	if f, err := strconv.ParseFloat(string(value), 64); err == nil && !math.IsNaN(f) {
		return f, nil
	}
	return string(value), nil
}

func boolArg(value []byte) (any, error) {
	switch string(value) {
	case "true":
		return int64(1), nil
	case "false":
		return int64(0), nil
	}
	return string(value), nil
}

// storedLiteral writes a value Arg makes.
func storedLiteral(v any) string {
	switch v := v.(type) {
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		if math.IsInf(v, 0) {
			// A number too large to hold is an infinity.
			if v < 0 {
				return "-9e999"
			}
			return "9e999"
		}
		// Written with an exponent, 5e+00 stays a float where 5 is an integer.
		return strconv.FormatFloat(v, 'e', -1, 64)
	case []byte:
		return "x'" + hex.EncodeToString(v) + "'"
	case string:
		return text(v)
	}
	return "NULL"
}

// text writes a literal, with a mark for a zero byte, which would end it, and for a carriage return where the sqlite3
// shell drops it, before a line feed.
func text(value string) string {
	signs := engine.Marks(value, "\u2400", "\u240D")
	marked := strings.ReplaceAll(strings.ReplaceAll(value, "\x00", signs[0]), "\r\n", signs[1]+"\n")
	out := engine.Literal(marked)
	if strings.Contains(marked, signs[0]) {
		out = "replace(" + out + ", '" + signs[0] + "', char(0))"
	}
	if strings.Contains(marked, signs[1]) {
		out = "replace(" + out + ", '" + signs[1] + "', char(13))"
	}
	return out
}

// dataColumn reads a declared type by the names other databases use before SQLite's own rules of affinity, as the
// app's grid does. A column holds any class whatever its type: a value its kind cannot read is compared as its text.
func dataColumn(declared string) engine.DataColumn {
	out, as := typed(declared), stored(affinity(declared))
	out.Shown, out.Exact = shownColumn(out), &as
	return out
}

// shownColumn is a column for a pair with a file. One of bytes reads the hex a file has of them by its kind.
func shownColumn(c engine.DataColumn) *engine.DataColumn {
	if c.Type.Kind == engine.KindBytes {
		return nil
	}
	out := &engine.DataColumn{Type: c.Type, Read: func(expr string) string {
		return "CASE typeof(" + expr + ") WHEN 'blob' THEN '\\x' || lower(hex(" + expr + ")) ELSE " + render(c.Read, expr) + " END"
	}, Arg: func(value []byte) (any, error) {
		raw, ok := shownBytes(string(value))
		switch {
		case ok:
			return raw, nil
		case c.Arg != nil:
			return c.Arg(value)
		}
		return string(value), nil
	}}
	switch c.Type.Kind {
	case engine.KindText:
	case engine.KindOwn:
		out.Type = engine.DataType{Kind: engine.KindText}
		out.Read = func(expr string) string {
			return "CASE typeof(" + expr + ") WHEN 'blob' THEN '\\x' || lower(hex(" + expr + ")) WHEN 'real' THEN " + printed + expr + ") ELSE CAST(" + expr + " AS TEXT) END"
		}
		out.Arg = func(value []byte) (any, error) { return shownArg(string(value)), nil }
	default:
		return out
	}
	out.Order = func(expr string) string { return out.Read(expr) + " COLLATE BINARY" }
	return out
}

func affinity(declared string) string {
	name := strings.ToUpper(declared)
	has := func(word string) bool { return strings.Contains(name, word) }
	switch {
	case has("INT"):
		return "numeric"
	case has("CHAR"), has("CLOB"), has("TEXT"):
		return "text"
	case has("BLOB"), strings.TrimSpace(name) == "":
		return "none"
	case has("REAL"), has("FLOA"), has("DOUB"):
		return "real"
	}
	return "numeric"
}

func typed(declared string) engine.DataColumn {
	name := strings.ToUpper(strings.TrimSpace(declared))
	if i := strings.IndexByte(name, '('); i >= 0 {
		name = strings.TrimSpace(name[:i])
	}
	has := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(name, word) {
				return true
			}
		}
		return false
	}
	switch {
	case name == "" || name == "ANY":
	case has("JSON"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindJSON}}
	case has("UUID", "GUID", "UNIQUEIDENTIFIER"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindUUID}}
	case has("DATETIME", "TIMESTAMP"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTimestamp, Fraction: 9}, Read: exact}
	case has("DATE"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindDate}, Read: exact}
	case has("TIME"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTime, Fraction: 9}, Read: exact}
	case has("BOOL"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBool}, Arg: boolArg}
	case has("INT"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale, Bits: 64}, Read: exact}
	case has("CHAR", "CLOB", "TEXT"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindText}, Order: func(expr string) string { return expr + " COLLATE BINARY" }}
	case has("BLOB"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBytes}}
	case has("REAL", "FLOA", "DOUB"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindFloat, Bits: 64}, Read: exact, Arg: floatArg}
	case has("NUM", "DEC", "MONEY"):
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale, Bits: 64}, Read: exact}
	}
	own := name
	if own == "" {
		own = "a column with no type"
	}
	return stored(own)
}

func (d *DB) Referencing(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
	return d.cascader(d.db).Referencing(ctx, schema, name)
}

// DataReader takes its snapshot with its first read, which it makes at once.
func (d *DB) DataReader(ctx context.Context, _ bool) (engine.DataReader, error) {
	return d.DataConn(ctx, sqldb.DataSpec{Setup: []string{"BEGIN", "SELECT COUNT(*) FROM main.sqlite_master"}})
}

// DataWriter keeps its changes in memory until the commit, where SQLite would write them to the file early only once
// no other connection reads it: the compare's own reader does until then. A file with a write-ahead log has no such
// wait, so there it keeps the first 64 MB or so.
func (d *DB) DataWriter(ctx context.Context) (engine.DataWriter, error) {
	var journal string
	if err := d.db.QueryRowContext(ctx, "PRAGMA main.journal_mode").Scan(&journal); err != nil {
		return nil, fmt.Errorf("failed to read the journal's mode: %w", err)
	}
	spill := "OFF"
	if strings.EqualFold(journal, "wal") {
		spill = "16384"
	}
	return d.DataConn(ctx, sqldb.DataSpec{Setup: []string{"PRAGMA cache_spill = " + spill, "BEGIN IMMEDIATE"}})
}

// EditTx takes the write lock at once, as an edit's transaction does.
func (d *DB) EditTx(ctx context.Context) (engine.EditTx, error) {
	return d.EditConn(ctx, sqldb.EditSpec{DataSpec: sqldb.DataSpec{Setup: []string{"BEGIN IMMEDIATE"}}})
}

// LastNumber is what an AUTOINCREMENT remembers. Any other key takes one past its highest.
func (*DB) LastNumber(schema, table, _ string, read func(engine.DataStatement, int) ([][]byte, error)) (last, step string, ok bool, err error) {
	from := quote(schema)
	row, err := read(engine.DataStatement{SQL: "SELECT COUNT(*) FROM " + from + ".sqlite_master WHERE name = 'sqlite_sequence'"}, 1)
	if err != nil || row == nil || string(row[0]) == "0" {
		return "", "1", err == nil, err
	}
	row, err = read(engine.DataStatement{SQL: "SELECT CAST(MAX(seq) AS TEXT) FROM " + from + ".sqlite_sequence WHERE name = ? COLLATE NOCASE", Args: []any{table}}, 1)
	if err != nil || row == nil {
		return "", "1", err == nil, err
	}
	return string(row[0]), "1", true, nil
}
