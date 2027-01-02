package sqlserver

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var _ engine.Converter = (*DB)(nil)

// aliases are the names SQL Server takes for a type beside the one its catalog says.
var aliases = map[string]string{
	"integer": "int", "dec": "decimal", "double precision": "float", "character": "char", "character varying": "varchar",
	"char varying": "varchar", "national character varying": "nvarchar", "national char varying": "nvarchar",
	"national character": "nchar", "national char": "nchar", "binary varying": "varbinary", "rowversion": "timestamp",
}

// known are the types a column may have, beside those of the database's own.
var known = map[string]bool{}

func init() {
	for name := range categories {
		known[strings.ToLower(name)] = true
	}
	for _, name := range []string{"vector", "hierarchyid", "geometry", "geography", "sql_variant"} {
		known[name] = true
	}
}

const (
	nameLength = 128
	// mostDigits is a decimal's, and keyCharacters the longest text a clustered key of 900 bytes holds.
	mostDigits    = 38
	longestText   = 4000
	longestBytes  = 8000
	longestNtext  = 1<<30 - 1
	keyCharacters = 450
	keyBytes      = 900
	// spareScale is a decimal's scale where the source says none.
	spareScale = 10
)

var declaration = regexp.MustCompile(`^([a-z_][a-z0-9_ ]*?)\s*(?:\(\s*(max|\d+)\s*(?:,\s*(\d+)\s*)?\))?$`)

func (d *DB) ColumnType(declared string) (engine.ColumnType, engine.DataColumn, bool) {
	m := declaration.FindStringSubmatch(strings.ToLower(strings.TrimSpace(declared)))
	if m == nil {
		return engine.ColumnType{}, engine.DataColumn{}, false
	}
	name := strings.Join(strings.Fields(m[1]), " ")
	if alias, ok := aliases[name]; ok {
		name = alias
	}
	if !known[name] || !d.json && (name == "json" || name == "vector") {
		return engine.ColumnType{}, engine.DataColumn{}, false
	}
	given := m[2] != ""
	first, _ := strconv.Atoi(m[2])
	second, _ := strconv.Atoi(m[3])
	length, precision, scale := first, first, second
	switch name {
	case "char", "varchar", "binary", "varbinary":
		if !given {
			length = 1
		}
	case "nchar", "nvarchar":
		if !given {
			length = 1
		}
		length *= 2
	case "vector":
		length = vectorHeader + 4*first
	case "decimal", "numeric":
		if !given {
			precision = 18
		}
	case "float":
		switch {
		case !given || first > 24:
			precision = 53
		default:
			precision = 24
		}
	case "datetime2", "time", "datetimeoffset":
		if scale = 7; given {
			scale = first
		}
	}
	if m[2] == "max" {
		length = -1
	}
	column := d.dataColumn(name, length, precision, scale)
	column.Declared = typeName(name, length, precision, scale)
	if column.Type.Kind == engine.KindNone {
		return engine.ColumnType{}, column, false
	}
	t := engine.ColumnType{Kind: column.Type.Kind, Scale: column.Type.Scale, Fraction: column.Type.Fraction, Zoned: column.Type.Zoned}
	switch name {
	case "tinyint":
		t.Bits, t.Unsigned = 8, true
	case "smallint":
		t.Bits = 16
	case "int":
		t.Bits = 32
	case "bigint":
		t.Bits = 64
	case "decimal", "numeric":
		t.Digits = precision
	case "money":
		t.Digits = 19
	case "smallmoney":
		t.Digits = 10
	case "json":
		t.OneName = true
	case "real", "float":
		t.Bits = column.Type.Bits
	case "char", "varchar", "binary", "varbinary":
		t.Length, t.Fixed = max(length, 0), name == "char" || name == "binary"
		if t.Kind == engine.KindText {
			t.Unit, t.Narrow = engine.UnitBytes, true
		}
	case "nchar", "nvarchar":
		t.Length, t.Fixed, t.Unit = max(length, 0)/2, name == "nchar", engine.UnitUTF16
	case "sysname":
		t.Length, t.Unit = nameLength, engine.UnitUTF16
	case "text":
		t.Narrow = true
	case "ntext":
		t.Length, t.Unit = longestNtext, engine.UnitUTF16
	case "date", "datetime2", "datetimeoffset":
		t.First, t.Last = "0001-01-01", "9999-12-31 23:59:59.999999999"
	case "datetime":
		t.First, t.Last = "1753-01-01", "9999-12-31 23:59:59.999999999"
	case "smalldatetime":
		t.First, t.Last = "1900-01-01", "2079-06-06 23:59:29.999"
	case "time":
		t.First, t.Last = "00:00:00", "23:59:59.999999999"
	}
	return t, column, true
}

// variantText is a sql_variant's value as text that holds all of it: by itself CONVERT keeps six digits of a float, two
// of money's four decimals, and a datetime's minutes alone, and reads bytes as characters.
const variantText = `CASE CONVERT(NVARCHAR(128), SQL_VARIANT_PROPERTY(%[1]s, 'BaseType'))
  WHEN 'float' THEN CASE WHEN CONVERT(FLOAT, CONVERT(NVARCHAR(60), CONVERT(FLOAT, %[1]s))) = CONVERT(FLOAT, %[1]s)
    THEN CONVERT(NVARCHAR(60), CONVERT(FLOAT, %[1]s)) ELSE CONVERT(NVARCHAR(60), CONVERT(FLOAT, %[1]s), 3) END
  WHEN 'real' THEN CASE WHEN CONVERT(REAL, CONVERT(NVARCHAR(60), CONVERT(REAL, %[1]s))) = CONVERT(REAL, %[1]s)
    THEN CONVERT(NVARCHAR(60), CONVERT(REAL, %[1]s)) ELSE CONVERT(NVARCHAR(60), CONVERT(REAL, %[1]s), 3) END
  WHEN 'money' THEN CONVERT(NVARCHAR(60), CONVERT(MONEY, %[1]s), 2)
  WHEN 'smallmoney' THEN CONVERT(NVARCHAR(60), CONVERT(MONEY, %[1]s), 2)
  WHEN 'datetime' THEN CONVERT(NVARCHAR(60), CONVERT(DATETIME, %[1]s), 121)
  WHEN 'smalldatetime' THEN CONVERT(NVARCHAR(60), CONVERT(SMALLDATETIME, %[1]s), 120)
  WHEN 'date' THEN CONVERT(NVARCHAR(60), CONVERT(DATE, %[1]s), 121)
  WHEN 'time' THEN CONVERT(NVARCHAR(60), CONVERT(TIME, %[1]s), 121)
  WHEN 'datetime2' THEN CONVERT(NVARCHAR(60), CONVERT(DATETIME2, %[1]s), 121)
  WHEN 'datetimeoffset' THEN CONVERT(NVARCHAR(60), CONVERT(DATETIMEOFFSET, %[1]s), 121)
  WHEN 'binary' THEN CONVERT(NVARCHAR(MAX), CONVERT(VARBINARY(8000), %[1]s), 1)
  WHEN 'varbinary' THEN CONVERT(NVARCHAR(MAX), CONVERT(VARBINARY(8000), %[1]s), 1)
  ELSE CONVERT(NVARCHAR(MAX), %[1]s) END`

func (d *DB) Carry(c engine.DataColumn) (engine.ColumnType, engine.DataColumn, string, bool) {
	as := ""
	read := func(format string) { c.Read = func(expr string) string { return fmt.Sprintf(format, expr) } }
	switch own := strings.ToLower(c.Declared); {
	case own == "sql_variant":
		as = "its text: the type each value had is not kept"
		read(variantText)
	case c.Type.Kind != engine.KindOwn:
		return engine.ColumnType{}, c, "", false
	case c.Type.Own == "hierarchyid":
		as = "its path"
		read("CONVERT(NVARCHAR(MAX), %s.ToString())")
	case c.Type.Own == "geometry", c.Type.Own == "geography":
		as = "well-known text with its SRID"
		read("'SRID=' + CONVERT(NVARCHAR(MAX), %[1]s.STSrid) + ';' + CONVERT(NVARCHAR(MAX), %[1]s.AsTextZM())")
	case c.Type.Own == "vector":
		as = "its numbers as text, each with the eight digits that SQL Server writes"
	default:
		as = "its text"
	}
	c.Type, c.Write, c.Order = engine.DataType{Kind: engine.KindText}, nil, d.bytewise
	return engine.ColumnType{Kind: engine.KindText}, c, as, true
}

const (
	foldedSQL = `
SELECT t.name, c.name
FROM sys.columns c JOIN sys.tables t ON t.object_id = c.object_id
WHERE t.schema_id = SCHEMA_ID(@p1) AND c.collation_name LIKE '%[_]CI[_]%'`
	convertSQL = `
SELECT CONVERT(NVARCHAR(200), DATABASEPROPERTYEX(DB_NAME(), 'Collation')),
       CAST(COLLATIONPROPERTY(CONVERT(NVARCHAR(200), DATABASEPROPERTYEX(DB_NAME(), 'Collation')), 'CodePage') AS INT)`
	takenSQL = `
SELECT name, CASE WHEN type IN ('U', 'V') THEN 1 ELSE 0 END FROM sys.objects WHERE schema_id = SCHEMA_ID(@p1)`
)

func (d *DB) Folded(ctx context.Context, schema string) (map[[2]string]bool, error) {
	return again(func() (map[[2]string]bool, error) { return d.folded(ctx, schema) })
}

func (d *DB) folded(ctx context.Context, schema string) (map[[2]string]bool, error) {
	out := map[[2]string]bool{}
	err := d.each(ctx, foldedSQL, []any{schema}, func(rows *sql.Rows) error {
		var at [2]string
		err := rows.Scan(&at[0], &at[1])
		out[at] = true
		return err
	})
	return out, err
}

func (d *DB) Convert(ctx context.Context, schema string) (*engine.ConvertTarget, error) {
	return again(func() (*engine.ConvertTarget, error) { return d.convertTarget(ctx, schema) })
}

func (d *DB) convertTarget(ctx context.Context, schema string) (*engine.ConvertTarget, error) {
	var collation string
	var codePage int
	if err := d.row(ctx, convertSQL).Scan(&collation, &codePage); err != nil {
		return nil, fmt.Errorf("failed to read the database's collation: %w", err)
	}
	byCase := strings.Contains(collation, "_CS") || strings.Contains(collation, "_BIN")
	out := &engine.ConvertTarget{
		TablesByCase: byCase, ColumnsByCase: byCase, NameLength: nameLength, KeepsCase: true, FoldsCase: true,
		Type: typeFor, Collate: collate,
		Identity: "IDENTITY(1,1)", OneIdentity: true,
		Numbers: func(t engine.ColumnType) bool {
			return t.Kind == engine.KindNumber && (t.Bits > 0 || t.Digits > 0 && t.Scale == 0)
		},
		Unindexed: func(t engine.ColumnType) string {
			switch {
			case t.Kind == engine.KindJSON:
				return "SQL Server indexes no JSON"
			case (t.Kind == engine.KindText || t.Kind == engine.KindBytes) && t.Length == 0:
				return "SQL Server indexes no text or bytes of type max"
			}
			return ""
		},
		OneNull: true, IndexBytes: keyBytes, IndexesByTable: true, Width: width,
		Actions: []string{"NO ACTION", "CASCADE", "SET NULL", "SET DEFAULT"}, OneCascade: true,
		Expressions: engine.ConvertExpressions{
			Now: "SYSDATETIMEOFFSET()", UTC: "SYSUTCDATETIME()", Today: "CONVERT(date, SYSDATETIME())", UUID: "NEWID()",
			True: "1", False: "0", Length: "LEN(CONVERT(NVARCHAR(MAX), %s) + N'.') - 1", Concat: "+",
			Text:  keptLiteral,
			Bytes: func(value []byte) string { return "0x" + hex.EncodeToString(value) },
		},
	}
	out.Holds = holds(codePage)
	err := d.each(ctx, takenSQL, []any{schema}, func(rows *sql.Rows) error {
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
	switch t.Kind {
	case engine.KindText:
		return 2 * t.Length
	case engine.KindBytes:
		return t.Length
	}
	return 16
}

// collate has a key's column compare text by its bytes, and another by its characters.
func collate(t engine.ColumnType, folded, key bool) string {
	if t.Kind != engine.KindText || t.Narrow {
		return ""
	}
	name := "Latin1_General_100_CS_AS"
	switch {
	case folded:
		name = "Latin1_General_100_CI_AS"
	case key:
		return "COLLATE Latin1_General_100_BIN2"
	}
	if t.Length != longestNtext {
		// ntext takes no collation that knows a character past the first 65,536.
		name += "_SC"
	}
	return "COLLATE " + name
}

func typeFor(t engine.ColumnType, key bool) string {
	fraction := func(name string) string {
		n := min(t.Fraction, 7)
		switch t.Fraction {
		case engine.FractionDatetime:
			n = 3
		case engine.FractionMinute:
			n = 0
		}
		return fmt.Sprintf("%s(%d)", name, n)
	}
	switch t.Kind {
	case engine.KindNumber:
		bits := t.Bits
		// Its own smallest integer has no sign, and its others do.
		if bits > 0 && t.Unsigned != (bits <= 8) {
			bits++
		}
		switch {
		case bits == 0:
			digits, scale := t.Digits, t.Scale
			if digits == 0 {
				digits = mostDigits
			}
			if scale == engine.AnyScale || digits > mostDigits && scale > spareScale {
				scale = spareScale
			}
			return fmt.Sprintf("decimal(%d,%d)", min(max(digits, scale, 1), mostDigits), min(scale, mostDigits))
		case bits <= 8:
			return "tinyint"
		case bits <= 16:
			return "smallint"
		case bits <= 32:
			return "int"
		case bits <= 64:
			return "bigint"
		}
		return "decimal(20,0)"
	case engine.KindFloat:
		if t.Bits == 32 {
			return "real"
		}
		return "float"
	case engine.KindBool:
		return "bit"
	case engine.KindBytes:
		switch {
		case t.Length > 0 && t.Length <= longestBytes && t.Fixed:
			return fmt.Sprintf("binary(%d)", t.Length)
		case t.Length > 0 && t.Length <= longestBytes:
			return fmt.Sprintf("varbinary(%d)", t.Length)
		case key:
			return fmt.Sprintf("varbinary(%d)", keyBytes)
		}
		return "varbinary(max)"
	case engine.KindDate:
		return "date"
	case engine.KindTime:
		return fraction("time")
	case engine.KindTimestamp:
		return fraction("datetime2")
	case engine.KindInstant:
		return fraction("datetimeoffset")
	case engine.KindUUID:
		return "uniqueidentifier"
	case engine.KindJSON:
		return "nvarchar(max)"
	}
	switch {
	case t.Length > 0 && t.Length <= longestText && t.Fixed:
		return fmt.Sprintf("nchar(%d)", t.Length)
	case t.Length > 0 && t.Length <= longestText:
		return fmt.Sprintf("nvarchar(%d)", t.Length)
	case key:
		return fmt.Sprintf("nvarchar(%d)", keyCharacters)
	}
	return "nvarchar(max)"
}

const remainsSQL = `
SELECT CASE o.type WHEN 'V' THEN 'view' WHEN 'P' THEN 'procedure' WHEN 'TR' THEN 'trigger' ELSE 'function' END,
       o.name, CASE WHEN o.type = 'TR' THEN COALESCE(OBJECT_NAME(o.parent_object_id), '') ELSE '' END, COALESCE(m.definition, '')
FROM sys.objects o LEFT JOIN sys.sql_modules m ON m.object_id = o.object_id
WHERE o.schema_id = SCHEMA_ID(@p1) AND o.type IN ('V', 'P', 'PC', 'FN', 'IF', 'TF', 'FS', 'FT', 'AF', 'TR', 'TA') AND o.is_ms_shipped = 0
UNION ALL
SELECT 'sequence', name, '', '' FROM sys.sequences WHERE schema_id = SCHEMA_ID(@p1)
UNION ALL
SELECT 'synonym', name, '', base_object_name FROM sys.synonyms WHERE schema_id = SCHEMA_ID(@p1)
ORDER BY 1, 3, 2`

func (d *DB) Remains(ctx context.Context, schema string) ([]engine.Remainder, error) {
	return again(func() ([]engine.Remainder, error) { return d.remains(ctx, schema) })
}

func (d *DB) remains(ctx context.Context, schema string) ([]engine.Remainder, error) {
	var out []engine.Remainder
	err := d.each(ctx, remainsSQL, []any{schema}, func(rows *sql.Rows) error {
		var r engine.Remainder
		err := rows.Scan(&r.Kind, &r.Name, &r.Table, &r.Source)
		out = append(out, r)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list what the schema holds beside its tables: %w", err)
	}
	return out, nil
}

// bulkRows is how many rows one INSERT BULK takes before its transaction commits, so the log does not hold them all.
const bulkRows = 100_000

// bulkLoad is the bulk copy of SQL Server's protocol.
type bulkLoad struct {
	conn    *sqldb.DataConn
	table   string
	names   []string
	values  []func(v []byte) (any, error)
	bulk    *mssql.Bulk
	pending int
	options mssql.BulkOptions
}

func (d *DB) BulkLoad(ctx context.Context, schema, name string, columns []engine.DataColumn) (engine.BulkLoad, error) {
	rel := quote(schema, name)
	setup := []string{"SET XACT_ABORT ON"}
	for _, c := range columns {
		if c.Identity {
			setup = append(setup, dataDialect.IdentityInsert(rel, true))
		}
	}
	conn, err := d.DataConn(ctx, sqldb.DataSpec{Setup: setup})
	if err != nil {
		return nil, err
	}
	load, err := openLoad(ctx, conn, rel, columns)
	if err == nil {
		_, err = conn.Conn().ExecContext(ctx, "BEGIN TRANSACTION")
	}
	if err != nil {
		conn.Rollback()
		return nil, err
	}
	return load, nil
}

func openLoad(ctx context.Context, conn *sqldb.DataConn, rel string, columns []engine.DataColumn) (engine.BulkLoad, error) {
	if l := newLoad(conn, rel, columns); l != nil {
		l.options = mssql.BulkOptions{KeepNulls: true, Tablock: true}
		return l, nil
	}
	staged, err := newStagedLoad(ctx, conn, rel, columns, stageRows)
	if err != nil {
		return nil, err
	}
	if staged != nil {
		return staged, nil
	}
	return &sqldb.InsertLoad{Conn: conn, Dialect: dataDialect, Rel: rel, Columns: columns}, nil
}

// newLoad is nil where the bulk copy does not take a column's type.
func newLoad(conn *sqldb.DataConn, rel string, columns []engine.DataColumn) *bulkLoad {
	l := &bulkLoad{conn: conn, table: rel}
	for _, c := range columns {
		value := bulkValue(c)
		if value == nil {
			return nil
		}
		l.names, l.values = append(l.names, c.Name), append(l.values, value)
	}
	return l
}

const (
	momentText = "2006-01-02 15:04:05"
	zonedText  = "2006-01-02 15:04:05 -07:00"
	clockText  = "15:04:05"
)

// bulkValue makes a column's value what the driver's bulk copy takes, or is nil where it takes none of the type.
func bulkValue(c engine.DataColumn) func(v []byte) (any, error) {
	name, _, _ := strings.Cut(c.Declared, "(")
	moment := func(layout string) func(v []byte) (any, error) {
		return func(v []byte) (any, error) { return time.Parse(layout, string(v)) }
	}
	switch name {
	case "tinyint", "smallint", "int", "bigint":
		// The driver keeps the lowest bytes of a number too large for its column.
		bits := map[string]int{"tinyint": 9, "smallint": 16, "int": 32, "bigint": 64}[name]
		return func(v []byte) (any, error) {
			n, err := strconv.ParseInt(string(v), 10, bits)
			if name == "tinyint" && n < 0 {
				return nil, errors.New("a tinyint has no sign")
			}
			return n, err
		}
	case "decimal", "numeric", "money", "smallmoney", "nvarchar", "nchar":
		return func(v []byte) (any, error) { return string(v), nil }
	case "real", "float":
		bits := c.Type.Bits
		return func(v []byte) (any, error) { return strconv.ParseFloat(string(v), bits) }
	case "bit":
		return func(v []byte) (any, error) { return string(v) == "true", nil }
	case "binary", "varbinary", "image":
		return func(v []byte) (any, error) { return v, nil }
	case "date":
		return moment(time.DateOnly)
	case "datetime2", "datetime", "smalldatetime":
		return moment(momentText)
	case "datetimeoffset":
		return moment(zonedText)
	case "time":
		return moment(clockText)
	case "uniqueidentifier":
		return func(v []byte) (any, error) {
			raw, err := hex.DecodeString(strings.ReplaceAll(string(v), "-", ""))
			if err != nil || len(raw) != 16 {
				return nil, errors.New("it is not a UUID")
			}
			// Its first three numbers are kept with their lowest byte first.
			for _, pair := range [][2]int{{0, 3}, {1, 2}, {4, 5}, {6, 7}} {
				raw[pair[0]], raw[pair[1]] = raw[pair[1]], raw[pair[0]]
			}
			return raw, nil
		}
	}
	return nil
}

var errLoadEnded = errors.New("the load has ended")

func (l *bulkLoad) Load(ctx context.Context, rows [][][]byte) error {
	return l.conn.Conn().Raw(func(raw any) error {
		conn, ok := raw.(*mssql.Conn)
		if !ok {
			return fmt.Errorf("the driver handed over a %T", raw)
		}
		values := make([]any, len(l.values))
		for _, row := range rows {
			if l.bulk == nil {
				l.bulk = conn.CreateBulkContext(ctx, l.table, l.names)
				l.bulk.Options = l.options
			}
			for i, v := range row {
				values[i] = nil
				if v == nil {
					continue
				}
				value, err := l.values[i](v)
				if err != nil {
					return fmt.Errorf("%s: %w", l.names[i], err)
				}
				values[i] = value
			}
			if err := l.bulk.AddRow(values); err != nil {
				return err
			}
			if l.pending++; l.pending >= bulkRows {
				if err := l.send(); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (l *bulkLoad) send() error {
	if l.bulk == nil {
		return nil
	}
	_, err := l.bulk.Done()
	l.bulk, l.pending = nil, 0
	return err
}

func (l *bulkLoad) Commit(ctx context.Context) error {
	if l.conn == nil {
		return errLoadEnded
	}
	if err := l.conn.Conn().Raw(func(any) error { return l.send() }); err != nil {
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
