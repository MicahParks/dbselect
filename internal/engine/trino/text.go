package trino

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/trinodb/trino-go-client/trino"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/trinotype"
)

// unbounded is the length Trino gives a varchar declared without one.
const unbounded = 2147483647

// defaultPrecision is a time's or a timestamp's fraction digits where its type names none.
const defaultPrecision = 3

// nanoseconds is the most fraction digits the driver's time.Time holds: Trino's go to 12.
const nanoseconds = 9

type typ = trinotype.Type

var parsed sync.Map

// typeOf parses a type's name, as the catalog writes it or as the driver does.
func typeOf(name string) *typ {
	if t, ok := parsed.Load(name); ok {
		return t.(*typ)
	}
	t := trinotype.Parse(name)
	parsed.Store(name, t)
	return t
}

// precisionOf is a time's or a timestamp's fraction digits.
func precisionOf(t *typ) int {
	if len(t.Params) > 0 {
		if p, err := strconv.Atoi(t.Params[0]); err == nil {
			return p
		}
	}
	return defaultPrecision
}

// categories are the types that are not numbers of their own name.
var categories = map[string]dbselectv1.TypeCategory{
	"boolean":                  dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL,
	"tinyint":                  dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"smallint":                 dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"integer":                  dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"bigint":                   dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"real":                     dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"double":                   dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"decimal":                  dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"number":                   dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	"varchar":                  dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"char":                     dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"date":                     dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"time":                     dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"time with time zone":      dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"timestamp":                dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"timestamp with time zone": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"uuid":                     dbselectv1.TypeCategory_TYPE_CATEGORY_UUID,
	"json":                     dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"variant":                  dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"array":                    dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"map":                      dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"row":                      dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"bingtile":                 dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"kdbtree":                  dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"varbinary":                dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"hyperloglog":              dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"p4hyperloglog":            dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"qdigest":                  dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"tdigest":                  dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	"setdigest":                dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
}

// categoryOf is a type's category. An array, a map, and a row are shown as JSON, so they are JSON's.
func categoryOf(typeName string) dbselectv1.TypeCategory {
	if c, ok := categories[typeOf(typeName).Base]; ok {
		return c
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
}

// typeName is a result column's type as the catalog writes it: the driver names it in upper case and keeps a
// top-level type's parameters apart.
func typeName(c *sql.ColumnType) string {
	name := fold(c.DatabaseTypeName())
	switch name {
	case "decimal":
		if precision, scale, ok := c.DecimalSize(); ok {
			return fmt.Sprintf("decimal(%d,%d)", precision, scale)
		}
	case "varchar", "char":
		if length, ok := c.Length(); ok && length < unbounded {
			return fmt.Sprintf("%s(%d)", name, length)
		}
	case "time", "timestamp":
		if precision, _, ok := c.DecimalSize(); ok {
			return fmt.Sprintf("%s(%d)", name, precision)
		}
	case "time with time zone", "timestamp with time zone":
		if precision, _, ok := c.DecimalSize(); ok {
			return fmt.Sprintf("%s(%d) with time zone", strings.TrimSuffix(name, " with time zone"), precision)
		}
	}
	return name
}

// fold writes a type's name in lower case, as the catalog does, but for a field's name in quotes, which is as
// it was declared.
func fold(name string) string {
	var b strings.Builder
	quoted := false
	for _, r := range name {
		if r == '"' {
			quoted = !quoted
		}
		if quoted {
			b.WriteRune(r)
		} else {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

func resultColumn(c *sql.ColumnType) *dbselectv1.ResultColumn {
	name := typeName(c)
	return dbselectv1.ResultColumn_builder{
		Name:     new(c.Name()),
		DataType: new(name),
		Category: categoryOf(name).Enum(),
	}.Build()
}

// format writes a value the driver hands over typed as Trino writes it: the protocol sends JSON, which the
// driver reads into Go values.
func format(v any, column *sql.ColumnType) string {
	return text(v, typeOf(typeName(column)))
}

// text is a value of type t as a cell shows it. An array, a map, and a row are JSON: Trino has no text of its
// own for them.
func text(v any, t *typ) string {
	switch v := v.(type) {
	case []any, map[string]any, trino.Row:
		var b strings.Builder
		writeJSON(&b, v, t)
		return b.String()
	}
	return scalar(v, t)
}

// scalar is a value that is not a container.
func scalar(v any, t *typ) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case bool:
		return strconv.FormatBool(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		if t.Base == "real" {
			return float(v, 32)
		}
		return float(v, 64)
	case string:
		return v
	case []byte:
		return `\x` + hex.EncodeToString(v)
	case time.Time:
		return moment(v, t)
	case trino.Variant:
		return v.String()
	}
	return fmt.Sprint(v)
}

// float writes a real or a double as Java does, which is how Trino's own clients show one: 1.5, 100.0, 1.0E10.
func float(v float64, bits int) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "Infinity"
	case math.IsInf(v, -1):
		return "-Infinity"
	case v == 0:
		if math.Signbit(v) {
			return "-0.0"
		}
		return "0.0"
	}
	// The fewest digits that read back, as d.ddde±xx.
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(v, 'e', -1, bits), "e")
	exp, _ := strconv.Atoi(exponent)
	sign := ""
	if strings.HasPrefix(mantissa, "-") {
		sign, mantissa = "-", mantissa[1:]
	}
	digits := strings.Replace(mantissa, ".", "", 1)
	if exp < -3 || exp >= 7 {
		fraction := digits[1:]
		if fraction == "" {
			fraction = "0"
		}
		return sign + digits[:1] + "." + fraction + "E" + strconv.Itoa(exp)
	}
	if exp < 0 {
		return sign + "0." + strings.Repeat("0", -exp-1) + digits
	}
	if len(digits) <= exp+1 {
		return sign + digits + strings.Repeat("0", exp+1-len(digits)) + ".0"
	}
	return sign + digits[:exp+1] + "." + digits[exp+1:]
}

// moment writes a date, a time, or a timestamp as Trino does, with its type's fraction digits and its own zone.
func moment(v time.Time, t *typ) string {
	switch t.Base {
	case "date":
		return v.Format("2006-01-02")
	case "time":
		return v.Format("15:04:05") + fraction(v, t)
	case "time with time zone":
		return v.Format("15:04:05") + fraction(v, t) + v.Format("-07:00")
	case "timestamp with time zone":
		return v.Format("2006-01-02 15:04:05") + fraction(v, t) + " " + zone(v)
	}
	return v.Format("2006-01-02 15:04:05") + fraction(v, t)
}

func fraction(v time.Time, t *typ) string {
	digits := min(precisionOf(t), nanoseconds)
	if digits <= 0 {
		return ""
	}
	return "." + fmt.Sprintf("%09d", v.Nanosecond())[:digits]
}

// zone is a timestamp's zone as Trino names it: a region, UTC, or an offset.
func zone(v time.Time) string {
	if name := v.Location().String(); name == "UTC" || strings.Contains(name, "/") {
		return name
	}
	if _, offset := v.Zone(); offset == 0 {
		return "UTC"
	}
	return v.Format("-07:00")
}

// writeJSON writes a value inside an array, a map, or a row, or one of those itself, as JSON: a number as it
// is, a decimal as its digits, and every other scalar as the text a cell of its own would show.
func writeJSON(b *strings.Builder, v any, t *typ) {
	switch v := v.(type) {
	case nil:
		b.WriteString("null")
	case []any:
		element := arg(t, 0)
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSON(b, item, element)
		}
		b.WriteByte(']')
	case map[string]any:
		// The driver hands a map over unordered; a Trino map has no order of its own.
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		value := arg(t, 1)
		b.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, key)
			b.WriteByte(':')
			writeJSON(b, v[key], value)
		}
		b.WriteByte('}')
	case trino.Row:
		writeRow(b, v, t)
	case bool, int64:
		b.WriteString(scalar(v, t))
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			writeString(b, scalar(v, t))
			return
		}
		b.WriteString(scalar(v, t))
	case string:
		switch {
		case t.Base == "decimal" || t.Base == "number":
			b.WriteString(v)
		case t.Base == "json" && json.Valid([]byte(v)):
			b.WriteString(v)
		default:
			writeString(b, v)
		}
	case trino.Variant:
		b.WriteString(v.String())
	default:
		writeString(b, scalar(v, t))
	}
}

// writeRow writes a row as an object of its fields in order, or as an array where a field has no name.
func writeRow(b *strings.Builder, row trino.Row, t *typ) {
	named := len(t.Names) == row.Len() && !slices.Contains(t.Names, "")
	if named {
		b.WriteByte('{')
	} else {
		b.WriteByte('[')
	}
	for i := range row.Len() {
		if i > 0 {
			b.WriteByte(',')
		}
		if named {
			// The driver keeps a field's name as it was declared; the type's name was folded to lower case.
			writeString(b, row.Name(i))
			b.WriteByte(':')
		}
		writeJSON(b, row.Value(i), arg(t, i))
	}
	if named {
		b.WriteByte('}')
	} else {
		b.WriteByte(']')
	}
}

// arg is a container's nth type, a type of no name where its own was not read.
func arg(t *typ, n int) *typ {
	if n < len(t.Args) {
		return t.Args[n]
	}
	return &typ{}
}

// writeString writes text as a JSON string, its characters as they are but for what JSON must escape.
func writeString(b *strings.Builder, s string) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		b.WriteString(`""`)
		return
	}
	b.Write(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
}
