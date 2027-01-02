package clickhouse

import (
	"fmt"
	"math"
	"math/big"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/chcol"
	chcolumn "github.com/ClickHouse/clickhouse-go/v2/lib/column"
	"github.com/google/uuid"
	"github.com/paulmach/orb"
	"github.com/shopspring/decimal"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// valueText is a value as ClickHouse writes it as text, toString's, for a value the driver read from a column of
// typeName; false is NULL. The native protocol sends values typed, so this is the text a client shows.
func valueText(v any, typeName string) (string, bool) {
	v, ok := deref(v)
	if !ok {
		return "", false
	}
	if variant, isVariant := v.(chcol.Variant); isVariant {
		if variant.Nil() {
			return "", false
		}
		return valueText(variant.Any(), variant.Type())
	}
	return format(v, typeName, false), true
}

// deref follows pointers to the value, false where one is nil.
func deref(v any) (any, bool) {
	for {
		if v == nil {
			return nil, false
		}
		rv := reflect.ValueOf(v)
		if rv.Kind() != reflect.Pointer || isOpaque(v) {
			return v, true
		}
		if rv.IsNil() {
			return nil, false
		}
		v = rv.Elem().Interface()
	}
}

// isOpaque is a pointer the formatter reads as it is.
func isOpaque(v any) bool {
	switch v.(type) {
	case *big.Int, *chcol.JSON:
		return true
	}
	return false
}

// base is a type without the wrappers that do not change how its values are written.
func base(typeName string) string {
	t := strings.TrimSpace(typeName)
	for {
		switch {
		case wraps(t, "Nullable"), wraps(t, "LowCardinality"):
			t = strings.TrimSpace(t[strings.IndexByte(t, '(')+1 : len(t)-1])
		case wraps(t, "SimpleAggregateFunction"):
			params := parameters(t)
			if len(params) < 2 {
				return t
			}
			t = params[len(params)-1]
		default:
			return t
		}
	}
}

func wraps(t, name string) bool {
	return strings.HasPrefix(t, name+"(") && strings.HasSuffix(t, ")")
}

// family is a type's name before its parameters: DateTime64 of DateTime64(3, 'UTC').
func family(typeName string) string {
	t := base(typeName)
	if i := strings.IndexByte(t, '('); i >= 0 {
		return t[:i]
	}
	return t
}

// args are a type's parameters, split at its top-level commas, under Nullable and LowCardinality:
// Map(String, Array(UInt8)) has String and Array(UInt8). A named tuple's are "name Type".
func args(typeName string) []string {
	return parameters(base(typeName))
}

// parameters are the parameters of t as it is written.
func parameters(t string) []string {
	open := strings.IndexByte(t, '(')
	if open < 0 || !strings.HasSuffix(t, ")") {
		return nil
	}
	inner := t[open+1 : len(t)-1]
	var out []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		switch {
		case quote != 0 && c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '`' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			out = append(out, strings.TrimSpace(inner[start:i]))
			start = i + 1
		}
	}
	if rest := strings.TrimSpace(inner[start:]); rest != "" {
		out = append(out, rest)
	}
	return out
}

// nameUnescaper undoes the escapes the server writes in a quoted name, as the driver does for the names it keys a
// named tuple by: a backslash before a quote or a backslash, and \b \f \n \r \t \0 for those characters.
var nameUnescaper = strings.NewReplacer(`\\`, `\`, "\\`", "`", `\"`, `"`,
	`\b`, "\b", `\f`, "\f", `\n`, "\n", `\r`, "\r", `\t`, "\t", `\0`, "\x00")

// tupleField splits a named tuple's parameter into its name and its type as the driver does; an unnamed one has no
// name. The server writes a name that is not a plain identifier in backquotes, where it may hold a space, a comma,
// or an escape, and a name in double quotes reads the same. A quote that never closes is part of an unquoted name,
// and a first word with a parenthesis, as Decimal(9, 2)'s, is a type.
func tupleField(param string) (string, string) {
	param = strings.TrimSpace(param)
	if param != "" && (param[0] == '`' || param[0] == '"') {
		for i := 1; i < len(param); i++ {
			switch param[i] {
			case '\\':
				i++
			case param[0]:
				t := strings.TrimSpace(param[i+1:])
				if t == "" {
					return "", param
				}
				return nameUnescaper.Replace(param[1:i]), t
			}
		}
	}
	if i := strings.IndexAny(param, " \t\n\r\f\v"); i > 0 && !strings.Contains(param[:i], "(") {
		return param[:i], strings.TrimSpace(param[i:])
	}
	return "", param
}

// quoted are the families written in quotes inside an array, a tuple, or a map.
var quoted = []string{"String", "FixedString", "Enum8", "Enum16", "UUID", "Date", "Date32", "DateTime", "DateTime64",
	"IPv4", "IPv6", "Time", "Time64"}

func format(v any, typeName string, nested bool) string {
	if _, ok := deref(v); !ok {
		return "NULL"
	}
	f := family(typeName)
	text := plain(v, typeName, nested)
	if nested && slices.Contains(quoted, f) {
		return quoteValue(text)
	}
	return text
}

// plain is a value's text without the quotes a nested one may take.
func plain(v any, typeName string, nested bool) string {
	v, ok := deref(v)
	if !ok {
		return "NULL"
	}
	f := family(typeName)
	switch v := v.(type) {
	case chcol.Variant:
		if v.Nil() {
			return "NULL"
		}
		return format(v.Any(), v.Type(), nested)
	case string:
		switch {
		case f == "FixedString":
			return strings.TrimRight(v, "\x00")
		case strings.HasPrefix(f, "Interval"):
			n, _, _ := strings.Cut(v, " ")
			return n
		}
		return v
	case bool:
		return strconv.FormatBool(v)
	case int8:
		return strconv.FormatInt(int64(v), 10)
	case int16:
		return strconv.FormatInt(int64(v), 10)
	case int32:
		return strconv.FormatInt(int64(v), 10)
	case int64:
		return strconv.FormatInt(v, 10)
	case int:
		return strconv.Itoa(v)
	case uint8:
		return strconv.FormatUint(uint64(v), 10)
	case uint16:
		return strconv.FormatUint(uint64(v), 10)
	case uint32:
		return strconv.FormatUint(uint64(v), 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case float32:
		return float(float64(v), 32)
	case float64:
		return float(v, 64)
	case big.Int:
		return v.String()
	case *big.Int:
		return v.String()
	case decimal.Decimal:
		return v.String()
	case time.Time:
		return datetime(v, typeName)
	case time.Duration:
		return clock(v, typeName)
	case net.IP:
		if f == "IPv4" {
			if v4 := v.To4(); v4 != nil {
				return v4.String()
			}
		}
		if addr, ok := netip.AddrFromSlice(v.To16()); ok {
			return addr.String()
		}
		return v.String()
	case netip.Addr:
		return v.String()
	case uuid.UUID:
		return v.String()
	case orb.Point:
		return point(v)
	case orb.Ring:
		return points(v)
	case orb.LineString:
		return points(v)
	case orb.Polygon:
		return list(len(v), func(i int) string { return points(v[i]) })
	case orb.MultiLineString:
		return list(len(v), func(i int) string { return points(v[i]) })
	case orb.MultiPolygon:
		return list(len(v), func(i int) string {
			return list(len(v[i]), func(j int) string { return points(v[i][j]) })
		})
	case *chcol.JSON:
		return jsonText(v)
	case []any:
		return tuple(v, typeName)
	case []chcolumn.MapEntry:
		return mapText(v, typeName)
	case map[string]any:
		if f == "Tuple" {
			return namedTuple(v, typeName)
		}
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		elem := ""
		if params := args(typeName); len(params) > 0 && f == "Array" {
			elem = params[0]
		}
		return list(rv.Len(), func(i int) string { return format(rv.Index(i).Interface(), elem, true) })
	}
	return fmt.Sprint(v)
}

func list(n int, item func(int) string) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = item(i)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func tuple(values []any, typeName string) string {
	params := args(typeName)
	parts := make([]string, len(values))
	for i, v := range values {
		t := ""
		if i < len(params) {
			_, t = tupleField(params[i])
		}
		parts[i] = format(v, t, true)
	}
	return "(" + strings.Join(parts, ",") + ")"
}

// namedTuple writes a named tuple's fields in the order its type declares them.
func namedTuple(values map[string]any, typeName string) string {
	params := args(typeName)
	parts := make([]string, len(params))
	for i, p := range params {
		name, t := tupleField(p)
		parts[i] = format(values[name], t, true)
	}
	return "(" + strings.Join(parts, ",") + ")"
}

// mapText writes a map's entries in the server's order, a key as often as the map holds it.
func mapText(entries []chcolumn.MapEntry, typeName string) string {
	params := args(typeName)
	keyType, valueType := "", ""
	if len(params) == 2 {
		keyType, valueType = params[0], params[1]
	}
	parts := make([]string, len(entries))
	for i, e := range entries {
		parts[i] = format(e.Key, keyType, true) + ":" + format(e.Value, valueType, true)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func point(p orb.Point) string {
	return "(" + float(p[0], 64) + "," + float(p[1], 64) + ")"
}

func points[S ~[]orb.Point](ps S) string {
	return list(len(ps), func(i int) string { return point(ps[i]) })
}

// quoteEscaper escapes a value inside single quotes, as ClickHouse writes one nested in an array or a map.
var quoteEscaper = strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\b", `\b`, "\f", `\f`, "\n", `\n`, "\r", `\r`, "\t", `\t`, "\x00", `\0`)

func quoteValue(s string) string {
	return "'" + quoteEscaper.Replace(s) + "'"
}

// float writes a float as ClickHouse does: the fewest digits that read back, in decimal notation from 1e-6 up to
// 1e21 and in exponent notation beyond, without a plus sign.
func float(f float64, bits int) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	case f == 0 && math.Signbit(f):
		return "-0"
	case f == 0:
		return "0"
	}
	exponent := strconv.FormatFloat(f, 'e', -1, bits)
	mantissa, power, _ := strings.Cut(exponent, "e")
	n, _ := strconv.Atoi(power)
	if n >= -6 && n < 21 {
		return strconv.FormatFloat(f, 'f', -1, bits)
	}
	return mantissa + "e" + strconv.Itoa(n)
}

// precision is a DateTime64's or a Time64's digits after the second, its first parameter.
func precision(typeName string) int {
	params := args(typeName)
	if len(params) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(params[0])
	return n
}

func datetime(t time.Time, typeName string) string {
	switch family(typeName) {
	case "Date", "Date32":
		return t.Format(time.DateOnly)
	case "DateTime64":
		digits := precision(typeName)
		t = unwrapped(t, digits)
		return t.Format(time.DateTime) + fraction(t.Nanosecond(), digits)
	}
	return t.Format(time.DateTime)
}

// unwrapped is a DateTime64 of digits after the second, whose count of ticks the driver multiplies into nanoseconds in 64
// bits: one past the years 1677 to 2262 is another year's. The product keeps the ticks' lowest bits, which are divided
// out, and a tick of more than a nanosecond leaves enough of them for the years that ClickHouse holds.
func unwrapped(t time.Time, digits int) time.Time {
	zeros := 9 - digits
	if zeros <= 0 {
		return t
	}
	// 10^zeros is 2^zeros, which is shifted out, and 5^zeros, which has an inverse in 64 bits.
	five := uint64(1)
	for range zeros {
		five *= 5
	}
	inverse := five
	for range 5 {
		inverse *= 2 - five*inverse
	}
	bits := 64 - zeros
	ticks := uint64(t.UnixNano()) >> zeros * inverse & (1<<bits - 1)
	// A quarter of them stand for the years before 1970.
	count := int64(ticks)
	if ticks >= 3<<(bits-2) {
		count -= 1 << bits
	}
	second := int64(1)
	for range digits {
		second *= 10
	}
	whole, rest := count/second, count%second
	if rest < 0 {
		whole, rest = whole-1, rest+second
	}
	return time.Unix(whole, rest*(int64(time.Second)/second)).In(t.Location())
}

// fraction is the digits of a second's part, as many as the type keeps, after a point; none for none.
func fraction(nanos, digits int) string {
	if digits <= 0 {
		return ""
	}
	s := fmt.Sprintf("%09d", nanos)
	for len(s) < digits {
		s += "0"
	}
	return "." + s[:digits]
}

// clock writes a Time or a Time64: hours, minutes, and seconds, the hours past 24 as they are.
func clock(d time.Duration, typeName string) string {
	sign := ""
	if d < 0 {
		sign, d = "-", -d
	}
	hours := d / time.Hour
	minutes := d % time.Hour / time.Minute
	seconds := d % time.Minute / time.Second
	digits := 0
	if family(typeName) == "Time64" {
		digits = precision(typeName)
	}
	return fmt.Sprintf("%s%02d:%02d:%02d", sign, hours, minutes, seconds) + fraction(int(d%time.Second), digits)
}

// jsonText writes a JSON value as ClickHouse does: its paths as nested objects, keys in order.
func jsonText(j *chcol.JSON) string {
	root := map[string]any{}
	for path, v := range j.ValuesByPath() {
		node := root
		parts := strings.Split(path, ".")
		for _, p := range parts[:len(parts)-1] {
			next, ok := node[p].(map[string]any)
			if !ok {
				next = map[string]any{}
				node[p] = next
			}
			node = next
		}
		node[parts[len(parts)-1]] = v
	}
	var b strings.Builder
	writeJSON(&b, root, "")
	return b.String()
}

func writeJSON(b *strings.Builder, v any, typeName string) {
	v, ok := deref(v)
	if !ok {
		b.WriteString("null")
		return
	}
	switch v := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSONString(b, k)
			b.WriteByte(':')
			writeJSON(b, v[k], "")
		}
		b.WriteByte('}')
		return
	case []chcolumn.MapEntry:
		b.WriteByte('{')
		for i, e := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSONString(b, plain(e.Key, "", false))
			b.WriteByte(':')
			writeJSON(b, e.Value, "")
		}
		b.WriteByte('}')
		return
	case chcol.JSON:
		b.WriteString(jsonText(&v))
		return
	case chcol.Variant:
		if v.Nil() {
			b.WriteString("null")
			return
		}
		writeJSON(b, v.Any(), v.Type())
		return
	case string:
		writeJSONString(b, v)
		return
	case bool:
		b.WriteString(strconv.FormatBool(v))
		return
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		elem := ""
		if params := args(typeName); len(params) > 0 {
			elem = params[0]
		}
		b.WriteByte('[')
		for i := range rv.Len() {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSON(b, rv.Index(i).Interface(), elem)
		}
		b.WriteByte(']')
		return
	}
	text := plain(v, typeName, false)
	switch categoryOf(typeName) {
	case dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER:
		b.WriteString(text)
	default:
		if rv.CanInt() || rv.CanUint() || rv.CanFloat() {
			b.WriteString(text)
			return
		}
		writeJSONString(b, text)
	}
}

// writeJSONString writes a string as ClickHouse's JSON does: a slash escaped, and anything else above the control
// characters as it is.
func writeJSONString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '/':
			b.WriteString(`\/`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

var categories = map[string]dbselectv1.TypeCategory{
	"String": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, "FixedString": dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	"Bool": dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL,
	"Date": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, "Date32": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"DateTime": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, "DateTime64": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"Time": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, "Time64": dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	"JSON": dbselectv1.TypeCategory_TYPE_CATEGORY_JSON, "Object": dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	"Array": dbselectv1.TypeCategory_TYPE_CATEGORY_ARRAY,
	"UUID":  dbselectv1.TypeCategory_TYPE_CATEGORY_UUID,
	"Enum8": dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM, "Enum16": dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM,
	"AggregateFunction": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
}

// categoryOf classifies a type by its family, under Nullable and LowCardinality.
func categoryOf(typeName string) dbselectv1.TypeCategory {
	f := family(typeName)
	if c, ok := categories[f]; ok {
		return c
	}
	for _, prefix := range []string{"Int", "UInt", "Float", "Decimal", "BFloat"} {
		if strings.HasPrefix(f, prefix) {
			return dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
		}
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
}
