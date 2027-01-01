package parquetfile

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/parquet-go/parquet-go"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// maxPrecision is the most digits most readers of Parquet hold in a decimal.
const maxPrecision = 38

// columnType is what a column is written as. Text is always possible: every type gives way to it.
type columnType struct {
	kind             dbselectv1.ParquetKind
	precision, scale int
	bits             int
	unsigned         bool
	// nanos is a time that keeps nine digits of a second, which a column turns to only where a value has them.
	nanos bool
	// open is a decimal whose digits the database did not say: its scale grows with its values.
	open bool
	// exact is a column that may hold what its type does not say, so a value must read back as the same text.
	exact bool
	// inUTC is an instant whose text names no offset, since its type says that its zone is UTC.
	inUTC bool
}

// declared is what a result's column is written as by its type's name, and whether that loses its type: a column of
// text loses nothing.
type declared struct {
	columnType
	// plain is a column of text in the database too.
	plain bool
	// nested is an object or an array that the engine writes as JSON.
	nested bool
}

var (
	arguments = regexp.MustCompile(`\(([^)]*)\)`)
	wrapped   = regexp.MustCompile(`^(?:nullable|lowcardinality)\((.*)\)$`)
)

// loose is an engine whose column holds a value of any type, whatever it is declared as.
func loose(engine dbselectv1.Engine) bool {
	switch engine {
	case dbselectv1.Engine_ENGINE_SQLITE, dbselectv1.Engine_ENGINE_MONGODB, dbselectv1.Engine_ENGINE_DYNAMODB:
		return true
	}
	return false
}

func typeOf(engine dbselectv1.Engine, c *dbselectv1.ResultColumn) declared {
	out := declaredType(engine, c)
	if loose(engine) && out.kind != kindText {
		out.exact = true
	}
	return out
}

func declaredType(engine dbselectv1.Engine, c *dbselectv1.ResultColumn) declared {
	name := strings.ToLower(strings.TrimSpace(c.GetDataType()))
	for {
		inner := wrapped.FindStringSubmatch(name)
		if inner == nil {
			break
		}
		name = inner[1]
	}
	var args []int
	inUTC := false
	if m := arguments.FindStringSubmatch(name); m != nil {
		inUTC = strings.Contains(m[1], "'utc'") || strings.Contains(m[1], "'etc/utc'")
		for arg := range strings.SplitSeq(m[1], ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil {
				args = append(args, n)
			}
		}
		name = strings.Join(strings.Fields(strings.Replace(name, m[0], " ", 1)), " ")
	}
	unsigned := false
	if rest, ok := strings.CutPrefix(name, "unsigned "); ok {
		name, unsigned = rest, true
	}
	if rest, ok := strings.CutSuffix(name, " unsigned"); ok {
		name, unsigned = rest, true
	}
	is := func(kind dbselectv1.ParquetKind) declared { return declared{columnType: columnType{kind: kind}} }
	integer := func(bits int, unsigned bool) declared {
		return declared{columnType: columnType{kind: kindInteger, bits: bits, unsigned: unsigned}}
	}
	double := func(bits int) declared {
		return declared{columnType: columnType{kind: kindDouble, bits: bits}}
	}
	decimal := func(precision, scale int) declared {
		if precision < 1 || precision > maxPrecision || scale < 0 || scale > precision {
			return declared{columnType: columnType{kind: kindDecimal, precision: maxPrecision, open: true}}
		}
		return declared{columnType: columnType{kind: kindDecimal, precision: precision, scale: scale}}
	}
	clickHouse, oracle := engine == dbselectv1.Engine_ENGINE_CLICKHOUSE, engine == dbselectv1.Engine_ENGINE_ORACLE
	if clickHouse {
		switch name {
		case "int8", "int16", "int32", "uint8", "uint16":
			return integer(32, false)
		case "uint32":
			return integer(32, true)
		case "datetime", "datetime64":
			if inUTC {
				return declared{columnType: columnType{kind: kindInstant, inUTC: true}}
			}
			return is(kindTimestamp)
		case "int128", "int256", "uint128", "uint256":
			return decimal(0, 0)
		}
	}
	switch name {
	case "tinyint", "smallint", "mediumint", "int2", "short", "byte", "year", "smallserial":
		return integer(32, false)
	case "int", "integer", "int4", "serial":
		if engine == dbselectv1.Engine_ENGINE_SQLITE {
			return integer(64, false)
		}
		return integer(32, unsigned)
	case "bigint", "int8", "int64", "long", "bigserial":
		return integer(64, unsigned)
	case "uint64", "unsigned_long":
		return integer(64, true)
	case "oid", "xid", "cid":
		return integer(32, true)
	case "decimal", "numeric", "dec", "number", "decfloat", "int128":
		precision, scale := int(c.GetPrecision()), int(c.GetScale())
		if precision == 0 && len(args) > 0 && name != "decfloat" {
			precision = args[0]
			if len(args) > 1 {
				scale = args[1]
			}
		}
		if engine == dbselectv1.Engine_ENGINE_SQLITE {
			precision = 0
		}
		if oracle && scale == 0 && precision > 0 && precision <= 18 {
			return integer(64, false)
		}
		return decimal(precision, scale)
	case "money":
		if engine == dbselectv1.Engine_ENGINE_SQLSERVER {
			return decimal(19, 4)
		}
	case "smallmoney":
		return decimal(10, 4)
	case "real", "float4", "float32", "binary_float", "half_float":
		if engine == dbselectv1.Engine_ENGINE_SQLITE {
			return double(64)
		}
		return double(32)
	case "float":
		switch engine {
		case dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB, dbselectv1.Engine_ENGINE_FIREBIRD, dbselectv1.Engine_ENGINE_ELASTICSEARCH, dbselectv1.Engine_ENGINE_OPENSEARCH:
			return double(32)
		case dbselectv1.Engine_ENGINE_ORACLE:
			return decimal(0, 0)
		}
		return double(64)
	case "double", "double precision", "float8", "float64", "binary_double", "scaled_float":
		return double(64)
	case "boolean", "bool":
		return is(kindBoolean)
	case "bit":
		if engine == dbselectv1.Engine_ENGINE_SQLSERVER {
			return is(kindBoolean)
		}
	case "date", "date32":
		switch engine {
		case dbselectv1.Engine_ENGINE_ORACLE:
			return is(kindTimestamp)
		case dbselectv1.Engine_ENGINE_MONGODB:
			return is(kindInstant)
		case dbselectv1.Engine_ENGINE_ELASTICSEARCH, dbselectv1.Engine_ENGINE_OPENSEARCH:
			return declared{columnType: columnType{kind: kindText}}
		}
		return is(kindDate)
	case "time", "time without time zone":
		return is(kindTime)
	case "timestamp", "timestamp without time zone", "datetime", "datetime2", "datetime64", "smalldatetime":
		if engine == dbselectv1.Engine_ENGINE_SQLSERVER && name == "timestamp" {
			return is(kindBytes)
		}
		return is(kindTimestamp)
	case "timestamp with time zone", "timestamp with local time zone", "timestamptz", "datetimeoffset":
		return is(kindInstant)
	case "uuid", "uniqueidentifier":
		return is(kindUUID)
	case "json", "jsonb":
		return is(kindJSON)
	}
	switch c.GetCategory() {
	case dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM:
		return declared{columnType: columnType{kind: kindText}, plain: true}
	case dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY:
		return is(kindBytes)
	case dbselectv1.TypeCategory_TYPE_CATEGORY_JSON:
		out := is(kindJSON)
		out.nested = true
		return out
	}
	return declared{columnType: columnType{kind: kindText}}
}

func (t columnType) node() parquet.Node {
	unit := parquet.Microsecond
	if t.nanos {
		unit = parquet.Nanosecond
	}
	switch t.kind {
	case kindInteger:
		if t.unsigned {
			return parquet.Uint(t.bits)
		}
		return parquet.Int(t.bits)
	case kindDecimal:
		return parquet.Decimal(t.scale, t.precision, t.decimalType())
	case kindDouble:
		if t.bits == 32 {
			return parquet.Leaf(parquet.FloatType)
		}
		return parquet.Leaf(parquet.DoubleType)
	case kindBoolean:
		return parquet.Leaf(parquet.BooleanType)
	case kindDate:
		return parquet.Date()
	case kindTime:
		return parquet.TimeAdjusted(unit, false)
	case kindTimestamp:
		return parquet.TimestampAdjusted(unit, false)
	case kindInstant:
		return parquet.Timestamp(unit)
	case kindUUID:
		return parquet.UUID()
	case kindJSON:
		return parquet.JSON()
	case kindBytes:
		return parquet.Leaf(parquet.ByteArrayType)
	}
	return parquet.Encoded(parquet.String(), &parquet.RLEDictionary)
}

func (t columnType) decimalType() parquet.Type {
	switch {
	case t.precision <= 9:
		return parquet.Int32Type
	case t.precision <= 18:
		return parquet.Int64Type
	}
	return parquet.FixedLenByteArrayType(decimalBytes(t.precision))
}

// decimalBytes is the fewest bytes a signed number of so many digits fits in.
func decimalBytes(precision int) int {
	return int(math.Ceil((float64(precision)*math.Log2(10) + 1) / 8))
}

// value reads a cell's text as the type's value, false where the type does not hold it.
func (t columnType) value(text string) (parquet.Value, bool) {
	v, ok := t.parse(text)
	if ok && t.exact && !t.same(text, v) {
		return parquet.Value{}, false
	}
	return v, ok
}

func (t columnType) parse(text string) (parquet.Value, bool) {
	no := parquet.Value{}
	switch t.kind {
	case kindInteger:
		switch {
		case t.unsigned && t.bits == 32:
			n, err := strconv.ParseUint(text, 10, 32)
			return parquet.Int32Value(int32(uint32(n))), err == nil //nolint:gosec // the same bits, as an unsigned integer is stored
		case t.unsigned:
			n, err := strconv.ParseUint(text, 10, 64)
			return parquet.Int64Value(int64(n)), err == nil //nolint:gosec // the same bits, as an unsigned integer is stored
		case t.bits == 32:
			n, err := strconv.ParseInt(text, 10, 32)
			return parquet.Int32Value(int32(n)), err == nil //nolint:gosec // parsed as 32 bits
		}
		n, err := strconv.ParseInt(text, 10, 64)
		return parquet.Int64Value(n), err == nil
	case kindDecimal:
		return t.decimal(text)
	case kindDouble:
		f, err := strconv.ParseFloat(text, t.bits)
		if err != nil || strings.ContainsAny(text, "xX_") {
			return no, false
		}
		if t.bits == 32 {
			return parquet.FloatValue(float32(f)), true
		}
		return parquet.DoubleValue(f), true
	case kindBoolean:
		switch strings.ToLower(text) {
		case "t", "true", "1":
			return parquet.BooleanValue(true), true
		case "f", "false", "0":
			return parquet.BooleanValue(false), true
		}
	case kindDate:
		if at, ok := parseTime(text, false); ok && !strings.Contains(text, ":") {
			return parquet.Int32Value(int32(at.Unix() / secondsPerDay)), at.Unix()%secondsPerDay == 0 && at.Unix()/secondsPerDay >= math.MinInt32 && at.Unix()/secondsPerDay <= math.MaxInt32 //nolint:gosec // the bounds are beside it
		}
	case kindTime:
		if m := clock.FindStringSubmatch(text); m != nil {
			nanos, ok := clockNanos(m[1:])
			if ok && t.nanos {
				return parquet.Int64Value(nanos), true
			}
			return parquet.Int64Value(nanos / 1000), ok && nanos%1000 == 0
		}
	case kindTimestamp, kindInstant:
		at, ok := parseTime(text, t.kind == kindInstant && !t.inUTC)
		if !ok {
			return no, false
		}
		if t.nanos {
			return parquet.Int64Value(at.UnixNano()), at.Year() > 1677 && at.Year() < 2262
		}
		return parquet.Int64Value(at.UnixMicro()), at.Nanosecond()%1000 == 0 && at.Year() > -290_308 && at.Year() < 294_247
	case kindUUID:
		id, err := uuid.Parse(text)
		return parquet.FixedLenByteArrayValue(id[:]), err == nil && len(text) == 36
	case kindJSON:
		return parquet.ByteArrayValue([]byte(text)), json.Valid([]byte(text))
	case kindBytes:
		digits, ok := strings.CutPrefix(text, `\x`)
		b, err := hex.DecodeString(digits)
		return parquet.ByteArrayValue(b), ok && err == nil
	default:
		return parquet.ByteArrayValue([]byte(text)), utf8.ValidString(text)
	}
	return no, false
}

// same reports whether a value reads back as its text, but for how a boolean or a number of the same value is
// written.
func (t columnType) same(text string, v parquet.Value) bool {
	switch t.kind {
	case kindDate, kindTime, kindTimestamp:
		return t.text(v) == text
	case kindDouble:
		// A text such as inf is no number of a column's that may hold text.
		return strings.IndexFunc(text, func(r rune) bool { return r >= '0' && r <= '9' }) >= 0
	}
	return true
}

func (t columnType) text(v parquet.Value) string {
	switch t.kind {
	case kindDate:
		return dateText(time.Unix(int64(v.Int32())*secondsPerDay, 0).UTC(), time.DateOnly)
	case kindTime:
		n := v.Int64()
		if !t.nanos {
			n *= 1000
		}
		at := time.Unix(0, n).UTC()
		return at.Format(time.TimeOnly) + fraction(at.Nanosecond())
	}
	if t.nanos {
		return timestampText(time.Unix(0, v.Int64()).UTC())
	}
	return timestampText(time.UnixMicro(v.Int64()).UTC())
}

var plainDecimal = regexp.MustCompile(`^(-?)(\d*)(?:\.(\d*))?$`)

// digitsOf is a plain decimal's digits before its point and after it, none where text is not one.
func digitsOf(text string) (sign, whole, part string, ok bool) {
	m := plainDecimal.FindStringSubmatch(text)
	if m == nil || m[2] == "" && m[3] == "" {
		return "", "", "", false
	}
	return m[1], strings.TrimLeft(m[2], "0"), strings.TrimRight(m[3], "0"), true
}

func (t columnType) decimal(text string) (parquet.Value, bool) {
	sign, whole, part, ok := digitsOf(text)
	if !ok || len(part) > t.scale || len(whole) > t.precision-t.scale {
		return parquet.Value{}, false
	}
	digits := sign + "0" + whole + part + strings.Repeat("0", t.scale-len(part))
	if t.precision <= 18 {
		n, err := strconv.ParseInt(digits, 10, 64)
		if t.precision <= 9 {
			return parquet.Int32Value(int32(n)), err == nil //nolint:gosec // nine digits fit
		}
		return parquet.Int64Value(n), err == nil
	}
	n, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return parquet.Value{}, false
	}
	b := make([]byte, decimalBytes(t.precision))
	if n.Sign() < 0 {
		n.Add(n, new(big.Int).Lsh(big.NewInt(1), uint(len(b)*8)))
	}
	return parquet.FixedLenByteArrayValue(n.FillBytes(b)), true
}

var (
	clock   = regexp.MustCompile(`^(\d\d):(\d\d):(\d\d)(?:\.(\d{1,9}))?$`)
	instant = regexp.MustCompile(`^(\d{4,6})-(\d\d)-(\d\d)(?:[ T](\d\d):(\d\d)(?::(\d\d)(?:\.(\d{1,9}))?)?(?: ?(Z|UTC|[+-]\d\d(?::?\d\d)?(?::\d\d)?))?)?( BC)?$`)
)

func clockNanos(m []string) (int64, bool) {
	hour, minute, second := number(m[0]), number(m[1]), number(m[2])
	if hour > 23 || minute > 59 || second > 59 {
		return 0, false
	}
	nanos := number((m[3] + "000000000")[:9])
	return (int64(hour)*3600+int64(minute)*60+int64(second))*int64(time.Second) + int64(nanos), true
}

func number(digits string) int {
	n, _ := strconv.Atoi(digits)
	return n
}

// parseTime reads a date, or a date and a time, which zoned says must name its offset, or must not.
func parseTime(text string, zoned bool) (time.Time, bool) {
	m := instant.FindStringSubmatch(text)
	if m == nil || (m[8] != "") != zoned {
		return time.Time{}, false
	}
	year, month, day := number(m[1]), number(m[2]), number(m[3])
	if m[9] != "" {
		year = 1 - year
	}
	var nanos int64
	if m[4] != "" {
		second := m[6]
		if second == "" {
			second = "00"
		}
		var ok bool
		if nanos, ok = clockNanos([]string{m[4], m[5], second, m[7]}); !ok {
			return time.Time{}, false
		}
	}
	at := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if at.Year() != year || int(at.Month()) != month || at.Day() != day {
		return time.Time{}, false
	}
	// In two steps: a time of a day is far below what a Duration holds, a date is not.
	at = at.Add(time.Duration(nanos))
	if zone := m[8]; zone != "" && zone != "Z" && zone != "UTC" {
		digits := strings.ReplaceAll(zone[1:], ":", "") + "0000"
		shift := time.Duration(number(digits[:2]))*time.Hour + time.Duration(number(digits[2:4]))*time.Minute + time.Duration(number(digits[4:6]))*time.Second
		if zone[0] == '+' {
			shift = -shift
		}
		at = at.Add(shift)
	}
	return at, true
}

// span is what a column's values so far need of a wider type.
type span struct {
	whole, part         int
	firstYear, lastYear int
	any                 bool
}

func (s *span) add(t columnType, text string) {
	switch t.kind {
	case kindInteger, kindDecimal:
		_, whole, part, _ := digitsOf(text)
		s.whole, s.part = max(s.whole, len(whole)), max(s.part, len(part))
	case kindTimestamp, kindInstant:
		year := number(text[:min(4, len(text))])
		if !s.any {
			s.firstYear, s.lastYear = year, year
		}
		s.firstYear, s.lastYear = min(s.firstYear, year), max(s.lastYear, year)
		s.any = true
	}
}

// widened is the type that holds text as well as the values before it, which so far spans.
func (t columnType) widened(text string, so span) columnType {
	plain := columnType{kind: kindText, inUTC: t.inUTC}
	switch t.kind {
	case kindInteger, kindDecimal:
		_, whole, part, ok := digitsOf(text)
		if !ok {
			return plain
		}
		if t.kind == kindInteger && part == "" {
			if _, err := strconv.ParseInt(text, 10, 64); err == nil && !t.unsigned {
				return columnType{kind: kindInteger, bits: 64, exact: t.exact}
			}
		}
		scale := max(so.part, len(part))
		if max(so.whole, len(whole))+scale > maxPrecision {
			return plain
		}
		return columnType{kind: kindDecimal, precision: maxPrecision, scale: scale, open: true, exact: t.exact}
	case kindTimestamp, kindInstant:
		wide := t
		wide.nanos = !t.nanos
		if _, ok := wide.value(text); !ok {
			return plain
		}
		if wide.nanos && (!so.any || so.firstYear > 1678 && so.lastYear < 2261) {
			return wide
		}
	case kindTime:
		if !t.nanos {
			wide := t
			wide.nanos = true
			if _, ok := wide.value(text); ok {
				return wide
			}
		}
	}
	return plain
}
