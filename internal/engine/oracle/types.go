package oracle

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	oratypes "github.com/sijms/go-ora/v3/types"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var categories = map[string]dbselectv1.TypeCategory{
	"VARCHAR2": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "NVARCHAR2": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"CHAR": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "NCHAR": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"CLOB": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "NCLOB": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"LONG": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "ROWID": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"UROWID": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "XMLTYPE": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"NUMBER": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "FLOAT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"INTEGER": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, "BINARY_FLOAT": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"BINARY_DOUBLE": dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"BOOLEAN":       dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL,
	"DATE":          dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, "TIMESTAMP": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"JSON": dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"RAW":  dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, "BLOB": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
}

// hexBytes reads a RAW or a BLOB from the text a result shows it as, \x and its hex: HEXTORAW refuses text that
// is not hex, and a RAW key compared with it is still found by its index. A contains filter matches the hex in
// lower case, a BLOB's first 2,000 bytes, as much as a RAW holds.
var hexBytes = map[string]engine.Bytes{
	"RAW": {
		Decode: decodeHex,
		Hex:    func(expr string) string { return "LOWER(RAWTOHEX(" + expr + "))" },
	},
	"BLOB": {
		Decode: decodeHex,
		Hex:    func(expr string) string { return "LOWER(RAWTOHEX(SYS.DBMS_LOB.SUBSTR(" + expr + ", 2000, 1)))" },
	},
}

func decodeHex(param string) string {
	return "HEXTORAW(REPLACE(" + param + `, '\x'))`
}

// typed is the dialect for the parameters bound for schema.name's columns: a RAW and a BLOB take their text, \x and
// its hex, which Oracle would read as hex with the \x refused.
func (d *DB) typed(ctx context.Context, schema, name string) (engine.Dialect, error) {
	columns, err := d.columns(ctx, schema, name)
	if err != nil {
		return engine.Dialect{}, err
	}
	return d.typedFor(columns), nil
}

func (d *DB) typedFor(columns []columnInfo) engine.Dialect {
	bytes := map[string]engine.Bytes{}
	var numbers []string
	for _, c := range columns {
		name, _, _ := strings.Cut(c.declared, "(")
		if b, ok := hexBytes[name]; ok {
			bytes[c.name] = b
		} else if categoryOf(c.declared) == dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER {
			numbers = append(numbers, c.name)
		}
	}
	return withZones(dialect, columns).WithBytes(bytes).WithNumbers(numbers).WithLoose(d.text.looseOf(columns))
}

// categoryOf classifies a type by its name: the word before any length or qualifier, LONG RAW binary.
func categoryOf(typeName string) dbselectv1.TypeCategory {
	name := strings.ToUpper(strings.TrimSpace(typeName))
	if strings.HasPrefix(name, "LONG RAW") {
		return dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
	}
	if i := strings.IndexAny(name, "( "); i >= 0 {
		name = name[:i]
	}
	if c, ok := categories[name]; ok {
		return c
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
}

func column(c *sql.ColumnType) *dbselectv1.ResultColumn {
	return engine.WithDecimalSize(resultColumn(c.Name(), c.DatabaseTypeName()), c)
}

func resultColumn(name, typeName string) *dbselectv1.ResultColumn {
	return dbselectv1.ResultColumn_builder{
		Name:     proto.String(name),
		DataType: proto.String(strings.ToLower(typeName)),
		Category: categoryOf(typeName).Enum(),
	}.Build()
}

// format writes a value go-ora hands over typed. A NUMBER, an INTERVAL, and text arrive as Oracle's own text, JSON as
// its text by String; a date and a time as the session's NLS formats write them, a fraction to its last digit that
// is not zero, so the text reads back as the value. A vector is its elements as TO_VECTOR reads them, a BINARY one's
// arriving as bytes, and a sparse one its dimensions, indexes, and values. A BFILE is the name of its file, as SQL*Plus
// writes it.
func format(v any, c *sql.ColumnType) string {
	switch v := v.(type) {
	case string:
		return v
	case []byte:
		if c.DatabaseTypeName() == "VECTOR" {
			return list(v, func(b byte) string { return strconv.Itoa(int(b)) })
		}
		return string(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float32:
		return float32Text(v)
	case float64:
		return float64Text(v)
	case bool:
		return strconv.FormatBool(v)
	case time.Time:
		return formatTime(v, c.DatabaseTypeName())
	case []float32:
		return list(v, float32Text)
	case []float64:
		return list(v, float64Text)
	case []int8:
		return list(v, func(n int8) string { return strconv.Itoa(int(n)) })
	case oratypes.SparseVector:
		indexes := list(v.Indices, func(n uint32) string { return strconv.FormatUint(uint64(n), 10) })
		return "[" + strconv.Itoa(v.Dimensions) + "," + indexes + "," + format(v.Values, c) + "]"
	case *oratypes.BFile:
		return "bfilename('" + v.GetDirName() + "', '" + v.GetFileName() + "')"
	}
	return fmt.Sprint(v)
}

func float32Text(f float32) string {
	return strconv.FormatFloat(float64(f), 'g', -1, 32)
}

func float64Text(f float64) string {
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func list[T any](values []T, text func(T) string) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = text(v)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func formatTime(t time.Time, typeName string) string {
	if typeName == "DATE" {
		return t.Format(time.DateTime)
	}
	switch typeName {
	case "TIMESTAMP WITH TIME ZONE":
		return formatZoned(t)
	case "TIMESTAMP WITH LOCAL TIME ZONE":
		// It keeps no zone: UTC, which says the moment whatever the session's zone is.
		t = t.UTC()
		if t.Year() > 9999 {
			// Oracle reads no later year, and the last hours of 9999 are past it in UTC.
			t = t.In(time.FixedZone("-12:00", -12*60*60))
		}
		return formatZoned(t)
	}
	return t.Format("2006-01-02 15:04:05.999999999")
}

// typeName is a column's type as it is declared: NUMBER(10,2), VARCHAR2(20 CHAR), RAW(16). TIMESTAMP and INTERVAL
// carry their precision in their name already.
func typeName(name string, length, charLength int, charUsed string, precision, scale sql.NullInt64) string {
	switch name {
	case "VARCHAR2", "CHAR":
		if charUsed == "C" {
			return fmt.Sprintf("%s(%d CHAR)", name, charLength)
		}
		return fmt.Sprintf("%s(%d)", name, length)
	case "NVARCHAR2", "NCHAR":
		return fmt.Sprintf("%s(%d)", name, charLength)
	case "RAW":
		return fmt.Sprintf("RAW(%d)", length)
	case "UROWID":
		if length > 0 && length < longestUROWID {
			return fmt.Sprintf("UROWID(%d)", length)
		}
	case "FLOAT":
		if precision.Valid {
			return fmt.Sprintf("FLOAT(%d)", precision.Int64)
		}
	case "NUMBER":
		switch {
		case precision.Valid && scale.Valid && scale.Int64 != 0:
			return fmt.Sprintf("NUMBER(%d,%d)", precision.Int64, scale.Int64)
		case precision.Valid:
			return fmt.Sprintf("NUMBER(%d)", precision.Int64)
		case scale.Valid:
			return fmt.Sprintf("NUMBER(*,%d)", scale.Int64)
		}
	}
	return name
}

// longestUROWID is the length of a UROWID that names none.
const longestUROWID = 4000

// vectorType is a vector's type from what the dictionary says of it: VECTOR(3,FLOAT32,DENSE) is VECTOR(3,FLOAT32), and
// one of any dimensions and format is VECTOR.
func vectorType(info string) string {
	inside := strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(info, " ", ""), "VECTOR("), ")")
	if inside = strings.TrimSuffix(inside, ",DENSE"); inside == "*,*" || inside == "VECTOR" {
		return "VECTOR"
	}
	return "VECTOR(" + inside + ")"
}
