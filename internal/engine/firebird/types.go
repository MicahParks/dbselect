package firebird

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nakagami/firebirdsql"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// resultTypes are the driver's names for a result column's type, as Firebird's SQL names them.
var resultTypes = map[string]string{
	"SHORT": "smallint", "LONG": "integer", "INT64": "bigint", "INT128": "int128", "QUAD": "quad",
	"FLOAT": "float", "DOUBLE": "double precision", "D_FLOAT": "double precision",
	"DECFLOAT(16)": "decfloat(16)", "DECFLOAT(34)": "decfloat(34)",
	"TEXT": "char", "VARYING": "varchar", "CSTRING": "cstring",
	"DATE": "date", "TIME": "time", "TIMESTAMP": "timestamp",
	"TIME WITH TIMEZONE": "time with time zone", "TIMESTAMP WITH TIMEZONE": "timestamp with time zone",
	"BOOLEAN": "boolean", "BLOB": "blob", "ARRAY": "array",
}

// precisions are the most digits a scaled integer of each size holds, which a result does not report.
var precisions = map[string]int{"SHORT": 4, "LONG": 9, "INT64": 18, "INT128": 38}

// categoryOf classifies a declared type by its first words: char(4) character set octets is bytes.
func categoryOf(declared string) dbselectv1.TypeCategory {
	t := strings.ToLower(strings.TrimSpace(declared))
	switch {
	case strings.HasSuffix(t, "]"):
		return dbselectv1.TypeCategory_TYPE_CATEGORY_ARRAY
	case strings.Contains(t, "character set octets"), t == "blob sub_type binary":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
	case strings.HasPrefix(t, "blob sub_type text"), strings.HasPrefix(t, "char"), strings.HasPrefix(t, "varchar"),
		strings.HasPrefix(t, "cstring"):
		return dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
	case strings.HasPrefix(t, "boolean"):
		return dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL
	case strings.HasPrefix(t, "date"), strings.HasPrefix(t, "time"):
		return dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME
	}
	for _, number := range []string{"smallint", "integer", "bigint", "int128", "numeric", "decimal", "float", "double", "decfloat"} {
		if strings.HasPrefix(t, number) {
			return dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
		}
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
}

// column describes a result column. A scaled integer is a numeric.
func column(c *sql.ColumnType) *dbselectv1.ResultColumn {
	of, bytes := strings.CutSuffix(c.DatabaseTypeName(), octetsName)
	name := resultTypes[of]
	if name == "" {
		name = strings.ToLower(of)
	}
	if bytes {
		name += " character set octets"
	}
	if kind, ok := strings.CutPrefix(of, blobName); ok {
		subType, _ := strconv.Atoi(kind)
		name = blobType(subType)
	}
	_, scale, scaled := c.DecimalSize()
	if scaled && scale < 0 {
		name = fmt.Sprintf("numeric(%d,%d)", precisions[of], -scale)
	}
	return dbselectv1.ResultColumn_builder{
		Name:     proto.String(c.Name()),
		DataType: proto.String(name),
		Category: categoryOf(name).Enum(),
	}.Build()
}

// format writes a value as Firebird's CAST to VARCHAR writes it, but a float in the fewest digits that read back:
// the protocol sends values typed. A numeric, an INT128, and a DECFLOAT arrive as Firebird's text, and bytes as
// \x and their hex.
func format(v any, c *sql.ColumnType) string {
	switch v := v.(type) {
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		bits := 64
		if c.DatabaseTypeName() == "FLOAT" {
			bits = 32
		}
		return strconv.FormatFloat(v, 'g', -1, bits)
	case bool:
		if v {
			return "TRUE"
		}
		return "FALSE"
	case time.Time:
		return formatTime(v, c.DatabaseTypeName())
	case []byte:
		return `\x` + hex.EncodeToString(v)
	case string:
		return v
	case firebirdsql.ArrayValue:
		elements := make([]string, len(v.Elements))
		for i, e := range v.Elements {
			elements[i] = element(e)
		}
		return "[" + strings.Join(elements, ",") + "]"
	}
	return fmt.Sprint(v)
}

// element is one of an array's values.
func element(v any) string {
	switch v := v.(type) {
	case float32:
		return strconv.FormatFloat(float64(v), 'g', -1, 32)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case time.Time:
		return formatTime(v, "TIMESTAMP")
	case string:
		return strconv.Quote(v)
	}
	return fmt.Sprint(v)
}

// Firebird keeps a time to a ten-thousandth of a second, and writes all four digits.
const (
	timeLayout      = "15:04:05.0000"
	timestampLayout = "2006-01-02 15:04:05.0000"
)

// formatTime writes the wall clock the driver read, and a zone as Firebird names it: its region or its offset.
func formatTime(t time.Time, typeName string) string {
	switch typeName {
	case "DATE":
		return t.Format(time.DateOnly)
	case "TIME":
		return t.Format(timeLayout)
	case "TIME WITH TIMEZONE":
		return t.Format(timeLayout) + " " + zone(t)
	case "TIMESTAMP WITH TIMEZONE":
		return t.Format(timestampLayout) + " " + zone(t)
	}
	return t.Format(timestampLayout)
}

func zone(t time.Time) string {
	if name := t.Location().String(); name != "" && name != "Local" {
		return name
	}
	return t.Format("-07:00")
}

// typed is the dialect for the parameters bound for name's columns: Firebird reads no hex, so a column of bytes
// takes its text, \x and its hex as a result shows it, through HEX_DECODE, and a contains filter matches its
// HEX_ENCODE (Firebird 4 and later) as a BLOB, whose pattern Firebird does not hold to the hex's length.
func (d *DB) typed(ctx context.Context, _, name string) (engine.Dialect, error) {
	columns, err := d.columns(ctx, name)
	if err != nil {
		return engine.Dialect{}, err
	}
	return d.typedFor(ctx, columns)
}

// ownHexSQL finds a function of the database's own that Firebird runs in place of the built-in one of its name.
const ownHexSQL = `SELECT TRIM(RDB$FUNCTION_NAME) FROM RDB$FUNCTIONS
WHERE RDB$FUNCTION_NAME IN ('HEX_DECODE', 'HEX_ENCODE') AND RDB$PACKAGE_NAME IS NULL AND COALESCE(RDB$SYSTEM_FLAG, 0) = 0`

// typedFor refuses a dialect that would call another login's function: no statement can name the built-in one alone.
func (d *DB) typedFor(ctx context.Context, columns []declaredColumn) (engine.Dialect, error) {
	out := typedFor(columns)
	if !slices.ContainsFunc(columns, func(c declaredColumn) bool { return hexText(c.declared) != "" }) {
		return out, nil
	}
	return out, sqldb.Each(ctx, d.db, ownHexSQL, nil, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		return fmt.Errorf("the database has a function of its own named %s, which Firebird would run in place of its built-in one to read or write a column of bytes: rename it, or use a query tab", name)
	})
}

func typedFor(columns []declaredColumn) engine.Dialect {
	bytes := make(map[string]engine.Bytes, len(columns))
	var numbers []string
	for _, c := range columns {
		if categoryOf(c.declared) == dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER {
			numbers = append(numbers, c.name)
		}
		if text := hexText(c.declared); text != "" {
			bytes[c.name] = engine.Bytes{
				Decode: func(param string) string {
					return `HEX_DECODE(TRIM(LEADING '\x' FROM CAST(` + param + " AS " + text + ")))"
				},
				Hex: func(expr string) string { return "LOWER(CAST(HEX_ENCODE(" + expr + ") AS BLOB SUB_TYPE TEXT))" },
			}
		}
	}
	return dialect.WithBytes(bytes).WithNumbers(numbers)
}

// maxVarchar is the most characters of one byte a VARCHAR holds.
const maxVarchar = 32765

// hexText is the type a column of bytes takes its text as: a VARCHAR in ASCII as long as \x and its hex, which
// a key's index still finds its row by, or a BLOB where no VARCHAR is that long. Empty for a column of another
// type.
func hexText(declared string) string {
	if categoryOf(declared) != dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY {
		return ""
	}
	if n := hexLength(declared); n > 0 && n <= maxVarchar {
		return "VARCHAR(" + strconv.Itoa(n) + ") CHARACTER SET ASCII"
	}
	return "BLOB SUB_TYPE TEXT"
}

// hexLength is the length of a CHAR or VARCHAR of bytes as \x and its hex, or zero for another type.
func hexLength(declared string) int {
	t := strings.ToLower(declared)
	m := sized.FindStringSubmatch(t)
	if m == nil || !strings.Contains(t, "character set octets") || strings.HasSuffix(t, "]") {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return 2 + 2*n
}

// field is a column's type as RDB$FIELDS keeps it.
type field struct {
	kind, subType, length, precision, scale, charLength int
	charset                                             string
	dimensions                                          []string
}

// declared is the type a column was declared with, as Firebird spells it: varchar(20), numeric(10,2),
// blob sub_type text, char(16) character set octets, integer[3].
func (f field) declared() string {
	name := f.base()
	if len(f.dimensions) > 0 {
		name += "[" + strings.Join(f.dimensions, ",") + "]"
	}
	return name
}

func (f field) base() string {
	switch f.kind {
	case 7, 8, 16, 26:
		integer := map[int]string{7: "smallint", 8: "integer", 16: "bigint", 26: "int128"}[f.kind]
		switch {
		case f.subType == 1:
			return fmt.Sprintf("numeric(%d,%d)", f.precision, -f.scale)
		case f.subType == 2:
			return fmt.Sprintf("decimal(%d,%d)", f.precision, -f.scale)
		case f.scale < 0:
			return fmt.Sprintf("numeric(18,%d)", -f.scale)
		}
		return integer
	case 10:
		return "float"
	case 11, 27:
		return "double precision"
	case 12:
		return "date"
	case 13:
		return "time"
	case 35:
		return "timestamp"
	case 28:
		return "time with time zone"
	case 29:
		return "timestamp with time zone"
	case 23:
		return "boolean"
	case 24:
		return "decfloat(16)"
	case 25:
		return "decfloat(34)"
	case 14, 37, 40:
		name := map[int]string{14: "char", 37: "varchar", 40: "cstring"}[f.kind]
		length := f.charLength
		if length == 0 {
			length = f.length
		}
		name += "(" + strconv.Itoa(length) + ")"
		if f.charset == "OCTETS" {
			name += " character set octets"
		}
		return name
	case 261:
		return blobType(f.subType)
	case 9:
		return "quad"
	}
	return "unknown(" + strconv.Itoa(f.kind) + ")"
}

func blobType(subType int) string {
	switch subType {
	case 0:
		return "blob sub_type binary"
	case 1:
		return "blob sub_type text"
	}
	return "blob sub_type " + strconv.Itoa(subType)
}
