package sqlserver

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var categories = map[string]dbselectv1.TypeCategory{
	"CHAR": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "VARCHAR": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"NCHAR": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "NVARCHAR": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"TEXT": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "NTEXT": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"SYSNAME": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "XML": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"TINYINT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "SMALLINT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"INT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "BIGINT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"DECIMAL": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "NUMERIC": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"FLOAT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "REAL": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"MONEY": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "SMALLMONEY": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	// A bit is shown as SQL Server shows it, 1 or 0, so it is a number.
	"BIT":  dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"DATE": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, "TIME": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"DATETIME": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, "DATETIME2": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"SMALLDATETIME": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, "DATETIMEOFFSET": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"UNIQUEIDENTIFIER": dbselectv1.TypeCategory_TYPE_CATEGORY_UUID,
	"JSON":             dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"BINARY":           dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "VARBINARY": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"IMAGE": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "TIMESTAMP": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"ROWVERSION": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
}

// hexBytes reads a column of bytes from the text a result shows it as, \x and its hex: CONVERT's style 2 reads hex
// without its 0x and refuses text that is not hex, and a binary(n) key compared with a varbinary(max) is still
// sought by its index. A contains filter matches the hex in lower case.
var hexBytes = engine.Bytes{
	Decode: func(param string) string { return `CONVERT(VARBINARY(MAX), REPLACE(` + param + `, '\x', ''), 2)` },
	Hex: func(expr string) string {
		return "LOWER(CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), " + expr + "), 2))"
	},
}

// typed is the dialect for the parameters bound for schema.name's columns: a column of bytes takes its text, \x and
// its hex, which SQL Server would not convert from nvarchar.
func (d *DB) typed(ctx context.Context, schema, name string) (engine.Dialect, error) {
	types, err := d.columnTypes(ctx, quote(schema, name))
	if err != nil {
		return engine.Dialect{}, err
	}
	return typedFor(types), nil
}

// typedFor is the dialect for a relation whose columns have types, by name.
func typedFor(types map[string]columnType) engine.Dialect {
	bytes := map[string]engine.Bytes{}
	sent := map[string]engine.SentText{}
	var numbers []string
	for name, t := range types {
		if s := sentTo(t); s != nil {
			sent[name] = s
		}
		switch categoryOf(t.name) {
		case dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY:
			bytes[name] = hexBytes
		case dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER:
			numbers = append(numbers, name)
		}
	}
	d := dialect.WithBytes(bytes).WithNumbers(numbers).WithSent(sent).WithLoose(looseOf(types))
	d.Value = func(column, param string) string {
		switch name := types[column].name; name {
		case sqlVariant:
			return variantParam(param)
		case "hierarchyid", "geometry", "geography":
			return clrParam(name, param)
		}
		return param
	}
	return d
}

// categoryOf classifies a type by its name: the word before any length.
func categoryOf(typeName string) dbselectv1.TypeCategory {
	name := strings.ToUpper(strings.TrimSpace(typeName))
	if i := strings.IndexAny(name, "( "); i >= 0 {
		name = name[:i]
	}
	if c, ok := categories[name]; ok {
		return c
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
}

func column(c *sql.ColumnType) *dbselectv1.ResultColumn {
	return engine.WithDecimalSize(dbselectv1.ResultColumn_builder{
		Name:     proto.String(c.Name()),
		DataType: proto.String(strings.ToLower(c.DatabaseTypeName())),
		Category: categoryOf(c.DatabaseTypeName()).Enum(),
	}.Build(), c)
}

// format writes a value as SQL Server's own CONVERT writes it, style 121 for a date and a time: the protocol sends
// values typed, so there is no server text to pass on.
func format(v any, c *sql.ColumnType) string {
	switch v := v.(type) {
	case bool:
		if v {
			return "1"
		}
		return "0"
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		bits := 64
		if c.DatabaseTypeName() == "REAL" {
			bits = 32
		}
		return floatText(v, bits)
	case time.Time:
		return formatTime(v, c)
	case []byte:
		switch c.DatabaseTypeName() {
		case "UNIQUEIDENTIFIER":
			return uuidText(v)
		case "DECIMAL", "MONEY", "SMALLMONEY":
			// They arrive as their digits.
			return string(v)
		case "SQL_VARIANT":
			// Its type is not told: bytes that are no digits are not a decimal's.
			if engine.Numeral(string(v)) {
				return string(v)
			}
		}
		// A hierarchyid's bytes may be letters by chance.
		return `\x` + hex.EncodeToString(v)
	case string:
		return v
	}
	return fmt.Sprint(v)
}

func floatText(v float64, bits int) string {
	return strconv.FormatFloat(v, 'g', -1, bits)
}

func uuidText(v []byte) string {
	var id mssql.UniqueIdentifier
	if err := id.Scan(v); err != nil {
		return string(v)
	}
	return id.String()
}

func formatTime(t time.Time, c *sql.ColumnType) string {
	_, scale, ok := c.DecimalSize()
	if !ok {
		scale = 7
	}
	name := strings.ToLower(c.DatabaseTypeName())
	// A sql_variant's type is not told. Only a datetimeoffset has a zone, whose name is empty.
	if name == sqlVariant && t.Location().String() == "" {
		name = "datetimeoffset"
	}
	return timeText(t, name, int(min(scale, 7)))
}

// timeText writes a date and a time as a column of the type name and scale shows it.
func timeText(t time.Time, name string, scale int) string {
	fraction := ""
	if scale > 0 {
		fraction = "." + strings.Repeat("0", scale)
	}
	switch name {
	case "date":
		return t.Format(time.DateOnly)
	case "time":
		return t.Format("15:04:05" + fraction)
	case "datetime", "smalldatetime":
		return t.Format("2006-01-02 15:04:05.000")
	case "datetimeoffset":
		return t.Format("2006-01-02 15:04:05" + fraction + " -07:00")
	}
	return t.Format("2006-01-02 15:04:05" + fraction)
}

// vectorHeader is the bytes a vector begins with.
const vectorHeader = 8

// typeName is a column's type as it is declared: nvarchar(50), decimal(10,2), varchar(max), datetime2(3).
func typeName(name string, maxLength, precision, scale int) string {
	switch name {
	case "varchar", "char", "varbinary", "binary":
		return name + "(" + length(maxLength, 1) + ")"
	case "nvarchar", "nchar":
		return name + "(" + length(maxLength, 2) + ")"
	case "decimal", "numeric":
		return fmt.Sprintf("%s(%d,%d)", name, precision, scale)
	case "datetime2", "time", "datetimeoffset":
		return fmt.Sprintf("%s(%d)", name, scale)
	case "float":
		if precision != 53 {
			return fmt.Sprintf("float(%d)", precision)
		}
	case "vector":
		// A header, then each dimension's four bytes.
		return fmt.Sprintf("vector(%d)", (maxLength-vectorHeader)/4)
	}
	return name
}

// length is a column's length in characters from its bytes, max where it has none.
func length(maxLength, perCharacter int) string {
	if maxLength < 0 {
		return "max"
	}
	return strconv.Itoa(maxLength / perCharacter)
}
