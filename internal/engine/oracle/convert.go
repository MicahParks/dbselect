package oracle

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var _ engine.Converter = (*DB)(nil)

// aliases are the names Oracle takes for a type beside the one its dictionary says.
var aliases = map[string]string{
	"VARCHAR": "VARCHAR2", "CHARACTER": "CHAR", "CHARACTER VARYING": "VARCHAR2", "CHAR VARYING": "VARCHAR2", "NCHAR VARYING": "NVARCHAR2",
	"NUMERIC": "NUMBER", "DECIMAL": "NUMBER", "DEC": "NUMBER", "DOUBLE PRECISION": "FLOAT", "REAL": "FLOAT", "BOOL": "BOOLEAN",
}

const (
	nameBytes = 128
	// mostDigits is how many a NUMBER keeps, and characterBytes the most bytes a character takes.
	mostDigits     = 38
	characterBytes = 4
	// longestText is the most bytes of a VARCHAR2 under the standard MAX_STRING_SIZE, longestChar a CHAR's.
	longestText = 4000
	longestChar = 2000
	keyLength   = 255
	// indexBytes is the most a key holds in a database of blocks of 8 KB.
	indexBytes = 6000
	special    = "oracle"
	booleans   = 23
	jsons      = 21
)

var spaced = regexp.MustCompile(`\s+`)

func (d *DB) ColumnType(declared string) (engine.ColumnType, engine.DataColumn, bool) {
	full := strings.ToUpper(strings.TrimSpace(spaced.ReplaceAllString(declared, " ")))
	head, rest, bracket := strings.Cut(full, "(")
	head = strings.TrimSpace(head)
	if alias, ok := aliases[head]; ok {
		head = alias
	}
	switch head {
	case "JSON":
		if d.major < jsons {
			return engine.ColumnType{}, engine.DataColumn{}, false
		}
	case "BOOLEAN", "VECTOR":
		if d.major < booleans {
			return engine.ColumnType{}, engine.DataColumn{}, false
		}
	case "INTEGER", "INT", "SMALLINT":
		head, rest, bracket = "NUMBER", strconv.Itoa(mostDigits)+")", true
	}
	full = head
	if bracket {
		full += "(" + strings.ReplaceAll(rest, ", ", ",")
	}
	column := dataColumn(full)
	column.Declared = full
	if column.Type.Kind == engine.KindNone {
		return engine.ColumnType{}, column, false
	}
	inside, _, _ := strings.Cut(rest, ")")
	count, unit, _ := strings.Cut(strings.TrimSpace(inside), " ")
	count, _, _ = strings.Cut(count, ",")
	length, _ := strconv.Atoi(count)
	t := engine.ColumnType{Kind: column.Type.Kind, Scale: column.Type.Scale, Fraction: column.Type.Fraction, Zoned: column.Type.Zoned, EmptyNull: column.Type.EmptyNull}
	switch head {
	case "NUMBER":
		// Every NUMBER keeps 38 digits: one with no precision, or *, as many of them after its point as it needs.
		if t.Digits = length; length == 0 {
			t.Digits = mostDigits
		}
	case "FLOAT":
		t.Digits = mostDigits
	case "BINARY_FLOAT":
		t.Bits, t.NaN, t.Infinite = 32, true, true
	case "BINARY_DOUBLE":
		t.Bits, t.NaN, t.Infinite = 64, true, true
	case "VARCHAR2", "CHAR":
		t.Narrow, t.Fixed, t.Length, t.Unit = true, head == "CHAR", max(length, 1), engine.UnitBytes
		t.Bytes = longestText
		if t.Fixed {
			t.Bytes = longestChar
		}
		if strings.TrimSpace(unit) == "CHAR" {
			t.Unit = engine.UnitCharacters
		}
	case "NVARCHAR2", "NCHAR":
		t.Fixed, t.Length, t.Unit = head == "NCHAR", max(length, 1), engine.UnitUTF16
	case "CLOB", "LONG":
		t.Narrow = true
	case "RAW":
		t.Length = length
	case "JSON":
		t.OneName = true
	case "DATE":
		t.First, t.Special = "0001-01-01", special
	}
	if t.Kind == engine.KindTimestamp || t.Kind == engine.KindInstant {
		t.First, t.Special = "0001-01-01", special
	}
	if t.First != "" {
		// The day after 4 October 1582 is the 15th, which Oracle keeps in the place of any between.
		t.Skipped = [2]string{"1582-10-05", "1582-10-14"}
	}
	return t, column, true
}

func (*DB) Carry(c engine.DataColumn) (engine.ColumnType, engine.DataColumn, string, bool) {
	switch {
	case c.Type.Kind == engine.KindOwn:
	case c.Declared == "ROWID" || strings.HasPrefix(c.Declared, "UROWID"):
		c.Read = func(expr string) string { return "ROWIDTOCHAR(" + expr + ")" }
	default:
		return engine.ColumnType{}, c, "", false
	}
	if strings.HasPrefix(c.Type.Own, "INTERVAL") {
		c.Read = inCharset
	}
	c.Type, c.Write = engine.DataType{Kind: engine.KindText, EmptyNull: true}, nil
	return engine.ColumnType{Kind: engine.KindText, EmptyNull: true}, c, "the text Oracle writes for it", true
}

func (*DB) Folded(context.Context, string) (map[[2]string]bool, error) { return nil, nil }

const (
	convertSQL = `
SELECT value FROM sys.nls_database_parameters WHERE parameter = 'NLS_CHARACTERSET'`
	takenSQL = `
SELECT object_name, CASE WHEN object_type IN ('TABLE', 'VIEW', 'MATERIALIZED VIEW') THEN 1 ELSE 0 END
FROM sys.all_objects WHERE owner = :1 AND object_type IN ('TABLE', 'VIEW', 'MATERIALIZED VIEW', 'INDEX', 'SEQUENCE', 'SYNONYM', 'PROCEDURE', 'FUNCTION', 'PACKAGE', 'TYPE')
UNION ALL
SELECT constraint_name, 0 FROM sys.all_constraints WHERE owner = :2`
)

func (d *DB) Convert(ctx context.Context, schema string) (*engine.ConvertTarget, error) {
	var charset string
	if err := d.db.QueryRowContext(ctx, convertSQL).Scan(&charset); err != nil {
		return nil, fmt.Errorf("failed to read the database's character set: %w", err)
	}
	unicode := charset == "AL32UTF8" || charset == "UTF8"
	out := &engine.ConvertTarget{
		Fold: engine.FoldUpper, TablesByCase: true, ColumnsByCase: true, NameLength: nameBytes, NameBytes: true, KeepsCase: true,
		Type:     func(t engine.ColumnType, key bool) string { return typeFor(t, key, d.major, unicode) },
		Collate:  func(engine.ColumnType, bool, bool) string { return "" },
		Identity: "GENERATED BY DEFAULT AS IDENTITY", OneIdentity: true, Invisible: "INVISIBLE",
		Numbers: func(t engine.ColumnType) bool { return t.Kind == engine.KindNumber && t.Scale == 0 },
		Unindexed: func(t engine.ColumnType) string {
			if t.Kind == engine.KindJSON || (t.Kind == engine.KindText || t.Kind == engine.KindBytes) && t.Length == 0 {
				return "Oracle indexes no LOB"
			}
			return ""
		},
		IndexBytes: indexBytes, Width: width,
		Actions: []string{"NO ACTION", "CASCADE", "SET NULL"},
		Expressions: engine.ConvertExpressions{
			Now: "SYSTIMESTAMP", UTC: "SYS_EXTRACT_UTC(SYSTIMESTAMP)", Today: "TRUNC(SYSDATE)",
			True: "1", False: "0", Length: "LENGTH(%s)", Concat: "||",
			Text:  engine.Literal,
			Bytes: func(value []byte) string { return "HEXTORAW('" + hex.EncodeToString(value) + "')" },
			Date:  "DATE %s", Moment: "TIMESTAMP %s",
		},
	}
	if d.major >= booleans {
		out.Expressions.True, out.Expressions.False = "TRUE", "FALSE"
	}
	if !unicode {
		out.Holds = func(r rune) bool { return r < 0x80 }
	}
	err := d.each(ctx, takenSQL, []any{schema, schema}, func(rows *sql.Rows) error {
		var name string
		var table bool
		if err := rows.Scan(&name, &table); err != nil {
			return err
		}
		out.Taken = append(out.Taken, name)
		if table {
			out.Tables = append(out.Tables, name)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list the schema's names: %w", err)
	}
	return out, nil
}

// width is the bytes a column adds to a key.
func width(t engine.ColumnType) int {
	switch {
	case t.Kind == engine.KindText && t.Unit == engine.UnitCharacters:
		return min(characterBytes*t.Length, longestText)
	case t.Kind == engine.KindText || t.Kind == engine.KindBytes:
		return t.Length
	}
	return 22
}

func typeFor(t engine.ColumnType, key bool, major int, unicode bool) string {
	fraction := func() string {
		n := min(t.Fraction, 9)
		switch t.Fraction {
		case engine.FractionDatetime:
			n = 3
		case engine.FractionMinute:
			n = 0
		}
		return fmt.Sprintf("TIMESTAMP(%d)", n)
	}
	text := func(length int) string {
		switch {
		case length > 0 && t.Fixed && length*characterBytes <= longestChar:
			if !unicode {
				return fmt.Sprintf("NCHAR(%d)", length)
			}
			return fmt.Sprintf("CHAR(%d CHAR)", length)
		case length > 0 && !unicode && length*2 <= longestText:
			return fmt.Sprintf("NVARCHAR2(%d)", length)
		case length > 0 && unicode && length <= longestText:
			return fmt.Sprintf("VARCHAR2(%d CHAR)", length)
		case !unicode:
			return "NCLOB"
		}
		return "CLOB"
	}
	switch t.Kind {
	case engine.KindNumber:
		switch {
		case t.Bits > 0:
			digits := map[int]int{8: 3, 16: 5, 24: 8, 32: 10, 64: 19}[t.Bits]
			if t.Unsigned && t.Bits == 64 {
				digits = 20
			}
			return fmt.Sprintf("NUMBER(%d)", digits)
		case t.Digits == 0 || t.Digits > mostDigits || t.Scale == engine.AnyScale:
			return "NUMBER"
		case t.Scale == 0:
			return fmt.Sprintf("NUMBER(%d)", t.Digits)
		}
		return fmt.Sprintf("NUMBER(%d,%d)", max(t.Digits, t.Scale), t.Scale)
	case engine.KindFloat:
		if t.Bits == 32 {
			return "BINARY_FLOAT"
		}
		return "BINARY_DOUBLE"
	case engine.KindBool:
		if major >= booleans {
			return "BOOLEAN"
		}
		return "NUMBER(1)"
	case engine.KindBytes:
		switch {
		case t.Length > 0 && t.Length <= longestChar:
			return fmt.Sprintf("RAW(%d)", t.Length)
		case key:
			return fmt.Sprintf("RAW(%d)", keyLength)
		}
		return "BLOB"
	case engine.KindDate:
		return "DATE"
	case engine.KindTime:
		return "VARCHAR2(20 CHAR)"
	case engine.KindTimestamp:
		return fraction()
	case engine.KindInstant:
		return fraction() + " WITH TIME ZONE"
	case engine.KindUUID:
		return text(36)
	case engine.KindJSON:
		if major >= jsons {
			return "JSON"
		}
		return text(0)
	}
	if t.Length == 0 && key {
		return text(keyLength)
	}
	return text(t.Length)
}

const remainsSQL = `
SELECT LOWER(s.type), s.name, NVL(t.table_name, ' '), s.line, s.text
FROM sys.all_source s
LEFT JOIN sys.all_triggers t ON s.type = 'TRIGGER' AND t.owner = s.owner AND t.trigger_name = s.name
WHERE s.owner = :1 AND s.type IN ('PROCEDURE', 'FUNCTION', 'PACKAGE', 'PACKAGE BODY', 'TYPE', 'TYPE BODY', 'TRIGGER')
ORDER BY 1, 2, 4`

const (
	viewsSQL              = `SELECT 'view', view_name, text FROM sys.all_views WHERE owner = :1 ORDER BY 2`
	mviewsSQL             = `SELECT 'materialized view', mview_name, query FROM sys.all_mviews WHERE owner = :1 ORDER BY 2`
	remainingSequencesSQL = `SELECT 'sequence', sequence_name, ' ' FROM sys.all_sequences WHERE sequence_owner = :1 AND sequence_name NOT LIKE 'ISEQ$$\_%' ESCAPE '\' ORDER BY 2`
	synonymsSQL           = `SELECT 'synonym', synonym_name, table_owner || '.' || table_name FROM sys.all_synonyms WHERE owner = :1 ORDER BY 2`
)

func (d *DB) Remains(ctx context.Context, schema string) ([]engine.Remainder, error) {
	var out []engine.Remainder
	for _, query := range []string{viewsSQL, mviewsSQL, remainingSequencesSQL, synonymsSQL} {
		err := d.each(ctx, query, []any{schema}, func(rows *sql.Rows) error {
			var r engine.Remainder
			var source sql.NullString
			err := rows.Scan(&r.Kind, &r.Name, &source)
			r.Source = strings.TrimSpace(source.String)
			out = append(out, r)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list what the schema holds beside its tables: %w", err)
		}
	}
	err := d.each(ctx, remainsSQL, []any{schema}, func(rows *sql.Rows) error {
		var r engine.Remainder
		var line int
		var text sql.NullString
		if err := rows.Scan(&r.Kind, &r.Name, &r.Table, &line, &text); err != nil {
			return err
		}
		r.Table = strings.TrimSpace(r.Table)
		if last := len(out) - 1; last >= 0 && out[last].Kind == r.Kind && out[last].Name == r.Name {
			out[last].Source += text.String
			return nil
		}
		r.Source = text.String
		out = append(out, r)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list what the schema holds beside its tables: %w", err)
	}
	return out, nil
}

const (
	// arrayRows and arrayBytes bound the rows one insert is given as arrays, and commitArrays how many run before
	// their transaction commits, so the undo stays small.
	arrayRows    = 2000
	arrayBytes   = 1 << 20
	commitArrays = 50
	// boundText and boundBytes are the longest values an array holds: a longer one is a LOB of its own row.
	boundText  = 4000
	boundBytes = 2000
)

// bulkLoad inserts arrays of rows, and a row with a long value by itself.
type bulkLoad struct {
	conn    *sqldb.DataConn
	columns []engine.DataColumn
	rel     string
	insert  string
	arrays  [][]any
	// empties says which LOBs of the arrays are empty, each a column's array of '1' and NULL.
	empties [][]any
	empty   bool
	rows    int
	bytes   int
	ran     int
	// whole is a load of a transaction that commits all of its tables together.
	whole bool
}

func (d *DB) BulkLoad(ctx context.Context, schema, name string, columns []engine.DataColumn) (engine.BulkLoad, error) {
	conn, err := d.DataConn(ctx, sqldb.DataSpec{Ready: holdTransactions, Setup: []string{dataSession}})
	if err != nil {
		return nil, err
	}
	return newLoad(conn, schema, name, columns), nil
}

func newLoad(conn *sqldb.DataConn, schema, name string, columns []engine.DataColumn) *bulkLoad {
	names, params := make([]string, len(columns)), make([]string, len(columns))
	for i, c := range columns {
		names[i], params[i] = quote(c.Name), dialect.Param(i+1)
		if c.Write != nil {
			params[i] = c.Write(params[i])
		}
	}
	rel := quote(schema, name)
	return &bulkLoad{
		conn: conn, columns: columns, rel: rel, arrays: make([][]any, len(columns)), empties: make([][]any, len(columns)),
		insert: "INSERT INTO " + rel + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(params, ", ") + ")",
	}
}

func (l *bulkLoad) Load(ctx context.Context, rows [][][]byte) error {
	for _, row := range rows {
		long, size := false, 0
		for i, v := range row {
			most := boundText
			if l.columns[i].Type.Kind == engine.KindBytes {
				most = boundBytes
			}
			long, size = long || len(v) > most, size+len(v)
		}
		if long {
			args := make([]any, len(row))
			for i, v := range row {
				arg, err := sqldb.Arg(&l.columns[i], v)
				if err != nil {
					return err
				}
				args[i] = arg
			}
			if err := l.run(ctx, l.insert, args); err != nil {
				return err
			}
			continue
		}
		for i, v := range row {
			var arg any
			switch {
			case l.columns[i].Type.Kind == engine.KindBytes:
				// Bytes even where it is NULL: the driver takes an array's type from its last value.
				arg = append([]byte(nil), v...)
			case v == nil:
			default:
				arg = string(v)
			}
			l.arrays[i] = append(l.arrays[i], arg)
			if emptyOf(l.columns[i].Declared) == "" {
				continue
			}
			var empty any
			if v != nil && len(v) == 0 {
				empty, l.empty = "1", true
			}
			l.empties[i] = append(l.empties[i], empty)
		}
		l.rows, l.bytes = l.rows+1, l.bytes+size
		if l.rows >= arrayRows || l.bytes >= arrayBytes {
			if err := l.flush(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *bulkLoad) flush(ctx context.Context) error {
	if l.rows == 0 {
		return nil
	}
	insert, args := l.insert, make([]any, len(l.arrays))
	for i := range l.arrays {
		args[i] = l.arrays[i]
	}
	if l.empty {
		insert, args = l.arraysOf()
	}
	if err := l.run(ctx, insert, args); err != nil {
		return err
	}
	for i := range l.arrays {
		l.arrays[i], l.empties[i] = l.arrays[i][:0], l.empties[i][:0]
	}
	l.rows, l.bytes, l.empty = 0, 0, false
	if l.ran++; l.whole || l.ran%commitArrays != 0 {
		return nil
	}
	return l.conn.Again(ctx, "")
}

func (l *bulkLoad) Commit(ctx context.Context) error {
	if l.conn == nil {
		return errors.New("the load has ended")
	}
	if err := l.flush(ctx); err != nil {
		return err
	}
	conn := l.conn
	l.conn = nil
	return conn.Commit(ctx)
}

func (l *bulkLoad) Rollback() {
	if l.conn != nil {
		l.conn.Rollback()
		l.conn = nil
	}
}
