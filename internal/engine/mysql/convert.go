package mysql

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var (
	_ engine.Converter = (*MySQL)(nil)
	_ engine.Converter = (*MariaDB)(nil)
)

// aliases are the names MySQL takes for a type beside the one information_schema says.
var aliases = map[string]string{
	"integer": "int", "int1": "tinyint", "int2": "smallint", "int3": "mediumint", "int4": "int", "int8": "bigint", "middleint": "mediumint",
	"dec": "decimal", "numeric": "decimal", "fixed": "decimal", "real": "double", "float4": "float", "float8": "double",
	"character": "char", "nchar": "char", "nvarchar": "varchar", "varcharacter": "varchar", "long": "mediumtext",
	"geomcollection": "geometrycollection",
}

const (
	nameLength = 64
	// characterBytes is the most bytes a character of utf8mb4 takes, and rowBytes the most a row's columns may come
	// to, less what each adds beside its values.
	characterBytes = 4
	rowBytes       = 65000
	// indexBytes is the most InnoDB indexes.
	indexBytes = 3072
	// pageBytes is the most a row keeps in a page of 16 KB, less what each adds beside its values. A column whose longest
	// value is of 255 bytes stays there whole; of a longer one, MySQL counts keptBytes and MariaDB no more than a pointer.
	pageBytes    = 8040
	longestWhole = 255
	keptBytes    = 41
	pointerBytes = 23
	// longestChar and longestVarchar are the most characters of one, and keyLength those of a key's column whose
	// source says no length.
	longestChar    = 255
	longestVarchar = 16000
	keyLength      = 255
	longestBinary  = 64000
	special        = "mysql"
)

// words follow a type and say nothing of its values.
var words = regexp.MustCompile(`(?i)\s+(character set|charset|collate)\s+\S+|\s+(signed|zerofill)\b`)

func (d *DB) ColumnType(declared string) (engine.ColumnType, engine.DataColumn, bool) {
	declared = strings.TrimSpace(words.ReplaceAllString(declared, ""))
	name, rest := declared, ""
	if i := strings.IndexAny(declared, "( "); i >= 0 {
		name, rest = declared[:i], declared[i:]
	}
	name = strings.ToLower(name)
	if name == "double" {
		rest = strings.TrimPrefix(rest, " precision")
	}
	switch known, ok := aliases[name]; {
	case ok:
		name = known
	case name == "bool" || name == "boolean":
		name, rest = "tinyint", "(1)"
	case name == "serial":
		name, rest = "bigint", " unsigned"
	}
	declared = name + rest
	column := dataColumn(declared)
	column.Declared = declared
	if column.Type.Kind == engine.KindNone || !d.has(name) {
		return engine.ColumnType{}, column, false
	}
	length, digits := 0, 0
	if m := modifier.FindStringSubmatch(strings.ToLower(rest)); m != nil {
		first, _, _ := strings.Cut(m[1], ",")
		length, _ = strconv.Atoi(strings.TrimSpace(first))
		digits = length
	}
	t := engine.ColumnType{Kind: column.Type.Kind, Scale: column.Type.Scale, Fraction: column.Type.Fraction}
	t.Unsigned = strings.Contains(strings.ToLower(rest), "unsigned")
	maria := d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB
	switch name {
	case "tinyint":
		t.Bits = 8
	case "smallint":
		t.Bits = 16
	case "year":
		t.Bits, t.Unsigned = 16, true
	case "mediumint":
		t.Bits = 24
	case "int":
		t.Bits = 32
	case "bigint":
		t.Bits = 64
	case "bit":
		if t.Kind == engine.KindNumber {
			t.Bits, t.Unsigned = 64, true
		}
	case "decimal":
		if t.Digits = digits; digits == 0 {
			t.Digits = 10
		}
	case "float":
		t.Bits = 32
	case "double":
		t.Bits = 64
	case "char":
		t.Length, t.Fixed = max(length, 1), true
	case "varchar":
		t.Length = length
	case "tinytext":
		t.Length, t.Unit = 1<<8-1, engine.UnitBytes
	case "text":
		t.Length, t.Unit = 1<<16-1, engine.UnitBytes
	case "mediumtext":
		t.Length, t.Unit = 1<<24-1, engine.UnitBytes
	case "enum":
		t.Labels = enumLabels(declared)
	case "binary":
		t.Length, t.Fixed = max(length, 1), true
	case "varbinary":
		t.Length = length
	case "tinyblob":
		t.Length = 1<<8 - 1
	case "blob":
		t.Length = 1<<16 - 1
	case "mediumblob":
		t.Length = 1<<24 - 1
	case "date", "datetime":
		t.First, t.Special = "0001-01-01", special
	case "timestamp":
		t.First, t.Last, t.Special = "1970-01-01 00:00:01", "2038-01-19 03:14:07.999999", special
		if maria && d.since("11.5") {
			t.Last = "2106-02-07 06:28:15.999999"
		}
	case "time":
		t.First, t.Last = "-838:59:59", "838:59:59"
	case "json":
		t.Doubles, t.OneName = !maria, !maria
	}
	return t, column, true
}

// has reports a type only one of the two engines has, or only since a version.
func (d *DB) has(name string) bool {
	since := map[string]string{"uuid": "10.7", "inet6": "10.5", "inet4": "10.10", "vector": "11.7"}
	if d.info.Engine != dbselectv1.Engine_ENGINE_MARIADB {
		since = map[string]string{"uuid": "", "inet6": "", "inet4": "", "vector": "9.0"}
	}
	version, some := since[name]
	return !some || version != "" && d.since(version)
}

func (d *DB) title() string {
	if d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		return "MariaDB"
	}
	return "MySQL"
}

// since reports a server of a version or a later one.
func (d *DB) since(version string) bool {
	has := d.info.ServerVersion
	if i := strings.IndexFunc(has, func(r rune) bool { return r != '.' && (r < '0' || r > '9') }); i >= 0 {
		has = has[:i]
	}
	return semver.Compare("v"+has, "v"+version) >= 0
}

func (d *DB) Carry(c engine.DataColumn) (engine.ColumnType, engine.DataColumn, string, bool) {
	if c.Type.Kind != engine.KindOwn {
		return engine.ColumnType{}, c, "", false
	}
	as := "its text"
	switch own := c.Type.Own; own {
	case "vector":
		as = "its numbers as text"
		c.Read, c.Text = nil, vectorText
	case "inet4", "inet6":
	default:
		as = "well-known text with its SRID"
		c.Read = func(expr string) string {
			return "CONCAT('SRID=', ST_SRID(" + expr + "), ';', ST_AsText(" + expr + "))"
		}
	}
	c.Type, c.Write = engine.DataType{Kind: engine.KindText}, nil
	return engine.ColumnType{Kind: engine.KindText}, c, as, true
}

// vectorText is a vector's numbers, each as the fewest digits that read back as it: both engines' own functions write
// six. Its bytes are 32-bit floats, the lowest byte first.
func vectorText(value []byte) []byte {
	out := []byte{'['}
	for ; len(value) >= 4; value = value[4:] {
		if len(out) > 1 {
			out = append(out, ',')
		}
		f := math.Float32frombits(binary.LittleEndian.Uint32(value))
		format := byte('f')
		if a := math.Abs(float64(f)); a != 0 && (a < 1e-6 || a >= 1e21) {
			format = 'e'
		}
		out = strconv.AppendFloat(out, float64(f), format, -1, 32)
	}
	return append(out, ']')
}

const foldedSQL = `
SELECT TABLE_NAME, COLUMN_NAME FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = ? AND COLLATION_NAME LIKE '%\_ci'`

func (d *DB) Folded(ctx context.Context, schema string) (map[[2]string]bool, error) {
	out := map[[2]string]bool{}
	err := d.each(ctx, foldedSQL, []any{schema}, func(rows *sql.Rows) error {
		var at [2]string
		err := rows.Scan(&at[0], &at[1])
		out[at] = true
		return err
	})
	return out, err
}

const (
	convertSQL = `SELECT @@lower_case_table_names`
	takenSQL   = `
SELECT TABLE_NAME, 1 FROM information_schema.TABLES WHERE TABLE_SCHEMA = ?
UNION ALL
SELECT CONSTRAINT_NAME, 0 FROM information_schema.TABLE_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = ? AND CONSTRAINT_TYPE IN ('FOREIGN KEY', 'CHECK')`
)

func (d *DB) Convert(ctx context.Context, schema string) (*engine.ConvertTarget, error) {
	var lower int
	if err := d.db.QueryRowContext(ctx, convertSQL).Scan(&lower); err != nil {
		return nil, fmt.Errorf("failed to read the server's settings: %w", err)
	}
	maria := d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB
	out := &engine.ConvertTarget{
		TablesByCase: lower == 0, NameLength: nameLength, KeepsCase: true, FoldsCase: true,
		Type: d.typeFor, Collate: d.collate,
		Identity: "AUTO_INCREMENT", OneIdentity: true, KeyIdentity: true,
		Numbers: func(t engine.ColumnType) bool { return t.Kind == engine.KindNumber && t.Bits > 0 },
		Unindexed: func(t engine.ColumnType) string {
			switch {
			case t.Kind == engine.KindJSON:
				return d.title() + " indexes no JSON"
			case (t.Kind == engine.KindText || t.Kind == engine.KindBytes) && !t.Fixed && len(t.Labels) == 0 &&
				(t.Length == 0 || t.Unit == engine.UnitBytes || t.Length > longestVarchar):
				return d.title() + " indexes text and bytes with no length only by their first characters"
			}
			return ""
		},
		RowBytes: rowBytes, IndexBytes: indexBytes, IndexesByTable: true,
		Width: func(t engine.ColumnType) int {
			switch {
			case t.Kind != engine.KindText && t.Kind != engine.KindBytes, len(t.Labels) > 0:
				return 10
			case t.Length == 0 || t.Unit == engine.UnitBytes:
				return 12
			case t.Kind == engine.KindBytes:
				return t.Length + 2
			}
			return t.Length*characterBytes + 2
		},
		PageBytes: pageBytes,
		InPage: func(t engine.ColumnType) (int, engine.ColumnType) {
			long := keptBytes
			if maria {
				long = pointerBytes
			}
			most := 0
			switch {
			case t.Kind == engine.KindUUID && (!maria || !d.since("10.7")):
				most = 36 * characterBytes
			case t.Kind != engine.KindText && t.Kind != engine.KindBytes:
				return max(8, t.Digits/2+2), engine.ColumnType{}
			case len(t.Labels) > 0:
				return 8, engine.ColumnType{}
			case t.Length == 0:
				return long, engine.ColumnType{}
			case t.Kind == engine.KindBytes || t.Unit == engine.UnitBytes:
				most = t.Length
			default:
				most = t.Length * characterBytes
			}
			if most > longestWhole {
				return long, engine.ColumnType{}
			}
			apart := engine.ColumnType{Kind: t.Kind, Length: longestWhole + 1, Unit: t.Unit}
			if t.Kind == engine.KindText {
				apart.Length = longestWhole/characterBytes + 1
			}
			if t.Kind == engine.KindUUID || most < long {
				apart = engine.ColumnType{}
			}
			return most + 1, apart
		},
		Actions: []string{"NO ACTION", "RESTRICT", "CASCADE", "SET NULL"},
		Expressions: engine.ConvertExpressions{
			Now: "CURRENT_TIMESTAMP", UTC: "(UTC_TIMESTAMP())", Today: "(CURRENT_DATE)", UUID: "(UUID())",
			True: "1", False: "0", Length: "CHAR_LENGTH(%s)", Wrap: true, NowDigits: true,
			Text:  func(text string) string { return engine.Literal(escapes.Replace(text)) },
			Bytes: func(value []byte) string { return "x'" + hex.EncodeToString(value) + "'" },
		},
	}
	if maria {
		out.Expressions.UTC, out.Expressions.Today, out.Expressions.UUID = "utc_timestamp()", "curdate()", "uuid()"
		out.Expressions.Wrap = false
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

// collate has a key's column compare text by its bytes, trailing spaces among them, and another by its characters.
func (d *DB) collate(t engine.ColumnType, folded, key bool) string {
	if t.Kind != engine.KindText {
		return ""
	}
	collation := "utf8mb4_0900_as_cs"
	switch maria := d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB; {
	case maria && folded && d.since("10.10"):
		collation = "utf8mb4_uca1400_nopad_as_ci"
	case maria && folded:
		collation = "utf8mb4_general_nopad_ci"
	case maria && !key && d.since("10.10"):
		collation = "utf8mb4_uca1400_nopad_as_cs"
	case maria:
		collation = "utf8mb4_nopad_bin"
	case folded:
		collation = "utf8mb4_0900_as_ci"
	case key:
		collation = "utf8mb4_0900_bin"
	}
	return "CHARACTER SET utf8mb4 COLLATE " + collation
}

func (d *DB) typeFor(t engine.ColumnType, key bool) string {
	maria := d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB
	fraction := func(name string) string {
		n := min(t.Fraction, 6)
		switch t.Fraction {
		case engine.FractionDatetime:
			n = 3
		case engine.FractionMinute:
			n = 0
		}
		if n <= 0 {
			return name
		}
		return name + "(" + strconv.Itoa(n) + ")"
	}
	switch t.Kind {
	case engine.KindNumber:
		if t.Bits == 0 {
			// 65 digits, 30 of them after the point, are the most either database keeps.
			digits, scale := t.Digits, t.Scale
			if digits == 0 || scale == engine.AnyScale {
				digits = 65
			}
			if scale == engine.AnyScale {
				scale = 30
			}
			scale = min(scale, 30)
			return fmt.Sprintf("decimal(%d,%d)", min(max(digits, scale, 1), 65), scale)
		}
		name := "bigint"
		switch {
		case t.Bits <= 8:
			name = "tinyint"
		case t.Bits <= 16:
			name = "smallint"
		case t.Bits <= 24:
			name = "mediumint"
		case t.Bits <= 32:
			name = "int"
		}
		if t.Unsigned {
			name += " unsigned"
		}
		return name
	case engine.KindFloat:
		if t.Bits == 32 {
			return "float"
		}
		return "double"
	case engine.KindBool:
		return "tinyint(1)"
	case engine.KindBytes:
		switch {
		case t.Fixed && t.Length <= longestChar:
			return fmt.Sprintf("binary(%d)", t.Length)
		case t.Length > 0 && t.Length <= longestBinary:
			return fmt.Sprintf("varbinary(%d)", t.Length)
		case key:
			return fmt.Sprintf("varbinary(%d)", keyLength)
		}
		return "longblob"
	case engine.KindDate:
		return "date"
	case engine.KindTime:
		return fraction("time")
	case engine.KindTimestamp, engine.KindInstant:
		return fraction("datetime")
	case engine.KindUUID:
		if maria && d.since("10.7") {
			return "uuid"
		}
		return "char(36)"
	case engine.KindJSON:
		return "json"
	}
	switch {
	case t.Fixed && t.Length <= longestChar:
		return fmt.Sprintf("char(%d)", t.Length)
	case t.Length > 0 && t.Length <= longestVarchar:
		return fmt.Sprintf("varchar(%d)", t.Length)
	case key:
		return fmt.Sprintf("varchar(%d)", keyLength)
	}
	return "longtext"
}

// remainsSQL are what a schema holds beyond its tables; MariaDB adds its sequences.
const (
	remainsSQL = `
SELECT 'view', TABLE_NAME, '', COALESCE(VIEW_DEFINITION, '') FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ?
UNION ALL
SELECT LOWER(ROUTINE_TYPE), ROUTINE_NAME, '', COALESCE(ROUTINE_DEFINITION, '') FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ?
UNION ALL
SELECT 'trigger', TRIGGER_NAME, EVENT_OBJECT_TABLE, CONCAT(ACTION_TIMING, ' ', EVENT_MANIPULATION, ' ', ACTION_STATEMENT) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?
UNION ALL
SELECT 'event', EVENT_NAME, '', COALESCE(EVENT_DEFINITION, '') FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?
ORDER BY 1, 3, 2`
	mariaDBSequencesSQL = `SELECT 'sequence', TABLE_NAME, '', '' FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'SEQUENCE' ORDER BY 2`
)

func (d *DB) Remains(ctx context.Context, schema string) ([]engine.Remainder, error) {
	var out []engine.Remainder
	list := func(query string, args ...any) error {
		return d.each(ctx, query, args, func(rows *sql.Rows) error {
			var r engine.Remainder
			err := rows.Scan(&r.Kind, &r.Name, &r.Table, &r.Source)
			out = append(out, r)
			return err
		})
	}
	err := list(remainsSQL, schema, schema, schema, schema)
	if err == nil && d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		err = list(mariaDBSequencesSQL, schema)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list what the schema holds beside its tables: %w", err)
	}
	return out, nil
}

const (
	// loadBytes is how long one insert grows, under the 16 MB a server may take at least, and loadRows how many rows
	// it holds. A load commits every commitBytes, so InnoDB's undo stays small.
	loadBytes   = 1 << 20
	loadRows    = 5000
	commitBytes = 64 << 20
)

// bulkLoad writes many rows an insert, as literals the server reads faster than parameters.
type bulkLoad struct {
	conn    *sqldb.DataConn
	columns []engine.DataColumn
	head    string
	sql     []byte
	rows    int
	since   int
	limit   int
	// whole is a load of a transaction that commits all of its tables together.
	whole bool
}

func (d *DB) BulkLoad(ctx context.Context, schema, name string, columns []engine.DataColumn) (engine.BulkLoad, error) {
	conn, err := d.DataConn(ctx, sqldb.DataSpec{Setup: []string{
		d.patience(),
		// Its own modes would refuse a zero date the source keeps.
		"SET SESSION sql_mode = '" + dataModes + "'",
		"SET SESSION foreign_key_checks = 0, unique_checks = 0",
		"SET SESSION TRANSACTION ISOLATION LEVEL READ COMMITTED",
		"START TRANSACTION",
	}})
	if err != nil {
		return nil, err
	}
	l, err := newLoad(ctx, conn, schema, name, columns)
	if err != nil {
		conn.Rollback()
		return nil, err
	}
	return l, nil
}

func newLoad(ctx context.Context, conn *sqldb.DataConn, schema, name string, columns []engine.DataColumn) (*bulkLoad, error) {
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = quote(c.Name)
	}
	l := &bulkLoad{conn: conn, columns: columns, head: "INSERT INTO " + quote(schema, name) + " (" + strings.Join(names, ", ") + ") VALUES "}
	var packet int
	if err := conn.Conn().QueryRowContext(ctx, "SELECT @@max_allowed_packet").Scan(&packet); err != nil {
		return nil, fmt.Errorf("failed to read max_allowed_packet: %w", err)
	}
	l.limit = min(loadBytes, packet/2)
	return l, nil
}

func (l *bulkLoad) Load(ctx context.Context, rows [][][]byte) error {
	for _, row := range rows {
		if l.rows == 0 {
			l.sql = append(l.sql[:0], l.head...)
		} else {
			l.sql = append(l.sql, ',')
		}
		l.sql = append(l.sql, '(')
		for i, v := range row {
			if i > 0 {
				l.sql = append(l.sql, ',')
			}
			l.sql = appendLiteral(l.sql, &l.columns[i], v)
		}
		l.sql = append(l.sql, ')')
		if l.rows++; l.rows >= loadRows || len(l.sql) >= l.limit {
			if err := l.flush(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

func appendLiteral(out []byte, c *engine.DataColumn, v []byte) []byte {
	if v == nil {
		return append(out, "NULL"...)
	}
	switch {
	case c.Type.Kind == engine.KindBytes:
		return append(hex.AppendEncode(append(out, "x'"...), v), '\'')
	case c.Write != nil:
		return append(out, c.Write(string(appendText(nil, v)))...)
	}
	return appendText(out, v)
}

func appendText(out, v []byte) []byte {
	out = append(out, '\'')
	for _, b := range v {
		switch b {
		case 0:
			out = append(out, '\\', '0')
		case '\'', '\\':
			out = append(out, '\\', b)
		default:
			out = append(out, b)
		}
	}
	return append(out, '\'')
}

func (l *bulkLoad) flush(ctx context.Context) error {
	if l.rows == 0 {
		return nil
	}
	if _, err := l.conn.Conn().ExecContext(ctx, string(l.sql)); err != nil {
		return err
	}
	l.rows, l.since = 0, l.since+len(l.sql)
	if l.whole || l.since < commitBytes {
		return nil
	}
	l.since = 0
	for _, st := range []string{"COMMIT", "START TRANSACTION"} {
		if _, err := l.conn.Conn().ExecContext(ctx, st); err != nil {
			return err
		}
	}
	return nil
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
