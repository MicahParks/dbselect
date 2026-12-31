package parquetfile

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/deprecated"
	"github.com/parquet-go/parquet-go/format"
)

// maxDigits bounds a decimal, whose scale a file could claim to be billions of zeros.
const maxDigits = 1000

// offset ends an instant's text: every one is in UTC.
const offset = " +00:00"

// leafType is how one leaf's values are read.
type leafType struct {
	Column
	// text is a value that is not NULL as a cell's text.
	text func(v parquet.Value) (string, error)
}

func describeLeaf(c *parquet.Column) (leafType, error) {
	t := c.Type()
	out := leafType{Column: Column{Name: c.Name(), Required: c.Required()}}
	kind := t.Kind()
	set := func(typ string, k func(*Column), text func(v parquet.Value) (string, error)) (leafType, error) {
		out.Type, out.text = typ, text
		k(&out.Column)
		return out, nil
	}
	var logical format.LogicalTypeValue
	if lt := t.LogicalType(); lt != nil {
		logical = lt.Value
	}
	switch lt := logical.(type) {
	case *format.StringType:
		return set("STRING", func(c *Column) { c.Kind = kindText }, utf8Text)
	case *format.EnumType:
		return set("ENUM", func(c *Column) { c.Kind = kindText }, utf8Text)
	case *format.JsonType:
		return set("JSON", func(c *Column) { c.Kind = kindJSON }, utf8Text)
	case *format.UUIDType:
		return set("UUID", func(c *Column) { c.Kind = kindUUID }, func(v parquet.Value) (string, error) {
			id, err := uuid.FromBytes(v.ByteArray())
			return id.String(), err
		})
	case *format.DecimalType:
		precision, scale := int(lt.Precision), int(lt.Scale)
		if precision < 1 || precision > maxDigits || scale < 0 || scale > precision {
			return out, damaged(fmt.Sprintf("column %q is a decimal of %d digits, %d of them after the point", c.Name(), precision, scale))
		}
		return set(fmt.Sprintf("DECIMAL(%d,%d)", precision, scale), func(c *Column) {
			c.Kind, c.Precision, c.Scale = kindDecimal, precision, scale
		}, func(v parquet.Value) (string, error) { return decimalText(v, scale) })
	case *format.DateType:
		return set("DATE", func(c *Column) { c.Kind = kindDate }, func(v parquet.Value) (string, error) {
			return dateText(time.Unix(int64(v.Int32())*secondsPerDay, 0).UTC(), time.DateOnly), nil
		})
	case *format.TimeType:
		unit := unitOf(lt.Unit)
		return set("TIME", func(c *Column) { c.Kind = kindTime }, func(v parquet.Value) (string, error) {
			n := v.Int64()
			if kind == parquet.Int32 {
				n = int64(v.Int32())
			}
			if n < 0 || n > int64(24*time.Hour/unit) {
				return "", damaged("a time is past the end of a day")
			}
			at := time.Unix(0, n*int64(unit)).UTC()
			if n == int64(24*time.Hour/unit) {
				return "24:00:00", nil
			}
			return at.Format(time.TimeOnly) + fraction(at.Nanosecond()), nil
		})
	case *format.TimestampType:
		unit := unitOf(lt.Unit)
		name, k := "TIMESTAMP, no zone", kindTimestamp
		if lt.IsAdjustedToUTC {
			name, k = "TIMESTAMP, UTC", kindInstant
		}
		return set(name, func(c *Column) { c.Kind = k }, func(v parquet.Value) (string, error) {
			per := int64(time.Second / unit)
			n := v.Int64()
			return timestampText(time.Unix(floorDiv(n, per), floorMod(n, per)*int64(unit)).UTC()), nil
		})
	case *format.IntType:
		sign, bits := "", 32
		if lt.BitWidth > 32 {
			bits = 64
		}
		if !lt.IsSigned {
			sign = "U"
		}
		return set(fmt.Sprintf("%sINT%d", sign, lt.BitWidth), func(c *Column) {
			c.Kind, c.Bits, c.Unsigned = kindInteger, bits, !lt.IsSigned
		}, func(v parquet.Value) (string, error) {
			switch {
			case kind == parquet.Int32 && lt.IsSigned:
				return strconv.FormatInt(int64(v.Int32()), 10), nil
			case kind == parquet.Int32:
				return strconv.FormatUint(uint64(v.Uint32()), 10), nil
			case lt.IsSigned:
				return strconv.FormatInt(v.Int64(), 10), nil
			}
			return strconv.FormatUint(v.Uint64(), 10), nil
		})
	case *format.Float16Type:
		return set("FLOAT16", func(c *Column) { c.Kind = kindDouble }, func(v parquet.Value) (string, error) {
			return floatText(float64(float16(binary.LittleEndian.Uint16(v.ByteArray()))), 32), nil
		})
	case *format.NullType:
		return set("NULL", func(c *Column) { c.Kind = kindText }, func(parquet.Value) (string, error) { return "", nil })
	case *format.BsonType:
		return set("BSON", func(c *Column) { c.Kind, c.Unknown = kindText, true }, hexText)
	case *format.GeometryType:
		return set("GEOMETRY", func(c *Column) { c.Kind = kindBytes }, hexText)
	case *format.GeographyType:
		return set("GEOGRAPHY", func(c *Column) { c.Kind = kindBytes }, hexText)
	}
	if ct := t.ConvertedType(); ct != nil && *ct == deprecated.Interval {
		return set("INTERVAL", func(c *Column) { c.Kind, c.Unknown = kindText, true }, intervalText)
	}
	switch kind {
	case parquet.Boolean:
		return set("BOOLEAN", func(c *Column) { c.Kind = kindBoolean }, func(v parquet.Value) (string, error) {
			return strconv.FormatBool(v.Boolean()), nil
		})
	case parquet.Int32:
		return set("INT32", func(c *Column) { c.Kind, c.Bits = kindInteger, 32 }, func(v parquet.Value) (string, error) {
			return strconv.FormatInt(int64(v.Int32()), 10), nil
		})
	case parquet.Int64:
		return set("INT64", func(c *Column) { c.Kind, c.Bits = kindInteger, 64 }, func(v parquet.Value) (string, error) {
			return strconv.FormatInt(v.Int64(), 10), nil
		})
	case parquet.Int96:
		return set("INT96, no zone", func(c *Column) { c.Kind = kindTimestamp }, func(v parquet.Value) (string, error) {
			return int96Text(v.Int96()), nil
		})
	case parquet.Float:
		return set("FLOAT", func(c *Column) { c.Kind = kindDouble }, func(v parquet.Value) (string, error) {
			return floatText(float64(v.Float()), 32), nil
		})
	case parquet.Double:
		return set("DOUBLE", func(c *Column) { c.Kind = kindDouble }, func(v parquet.Value) (string, error) {
			return floatText(v.Double(), 64), nil
		})
	case parquet.ByteArray:
		return set("BINARY", func(c *Column) { c.Kind = kindBytes }, hexText)
	case parquet.FixedLenByteArray:
		return set(fmt.Sprintf("BINARY(%d)", t.Length()), func(c *Column) { c.Kind = kindBytes }, hexText)
	}
	return set(t.String(), func(c *Column) { c.Kind, c.Unknown = kindText, true }, hexText)
}

const secondsPerDay = 24 * 60 * 60

func unitOf(u format.TimeUnit) time.Duration {
	switch u.Value.(type) {
	case *format.MilliSeconds:
		return time.Millisecond
	case *format.NanoSeconds:
		return time.Nanosecond
	}
	return time.Microsecond
}

func floorDiv(n, by int64) int64 {
	if q := n / by; n%by >= 0 {
		return q
	} else {
		return q - 1
	}
}

func floorMod(n, by int64) int64 { return n - floorDiv(n, by)*by }

func utf8Text(v parquet.Value) (string, error) {
	b := v.ByteArray()
	if !utf8.Valid(b) {
		return "", damaged("a text is not UTF-8")
	}
	return string(b), nil
}

func hexText(v parquet.Value) (string, error) {
	return `\x` + hex.EncodeToString(v.ByteArray()), nil
}

func decimalText(v parquet.Value, scale int) (string, error) {
	switch v.Kind() {
	case parquet.Int32:
		return scaled(strconv.FormatInt(int64(v.Int32()), 10), scale), nil
	case parquet.Int64:
		return scaled(strconv.FormatInt(v.Int64(), 10), scale), nil
	}
	b := v.ByteArray()
	if len(b) > maxDigits/2 {
		return "", damaged("a decimal is longer than its column says")
	}
	n := new(big.Int).SetBytes(b)
	if len(b) > 0 && b[0]&0x80 != 0 {
		n.Sub(n, new(big.Int).Lsh(big.NewInt(1), uint(len(b)*8)))
	}
	return scaled(n.String(), scale), nil
}

// scaled puts a point before the last scale digits.
func scaled(digits string, scale int) string {
	if scale == 0 {
		return digits
	}
	digits, negative := strings.CutPrefix(digits, "-")
	if short := scale + 1 - len(digits); short > 0 {
		digits = strings.Repeat("0", short) + digits
	}
	at := len(digits) - scale
	digits = digits[:at] + "." + digits[at:]
	if negative {
		return "-" + digits
	}
	return digits
}

// dateText writes a time by layout, a year before the first as PostgreSQL does.
func dateText(t time.Time, layout string) string {
	if t.Year() > 0 {
		return t.Format(layout)
	}
	return fmt.Sprintf("%04d", 1-t.Year()) + t.Format(strings.TrimPrefix(layout, "2006")) + " BC"
}

func timestampText(t time.Time) string {
	return dateText(t, time.DateTime+fractionLayout(t.Nanosecond()))
}

// fraction is a second's part after its point, to the last digit that is not zero.
func fraction(nanos int) string {
	if nanos == 0 {
		return ""
	}
	return "." + strings.TrimRight(fmt.Sprintf("%09d", nanos), "0")
}

func fractionLayout(nanos int) string {
	if nanos == 0 {
		return ""
	}
	return ".999999999"
}

// julianEpoch is 1970-01-01 as a Julian day, which an INT96 counts from.
const julianEpoch = 2_440_588

func int96Text(v deprecated.Int96) string {
	// Spark writes a time past its day, or before it.
	nanos := int64(uint64(v[1])<<32 | uint64(v[0])) //nolint:gosec // the bits of a signed integer
	days := int64(int32(v[2])) - julianEpoch        //nolint:gosec // the bits of a signed integer
	return timestampText(time.Unix(days*secondsPerDay+floorDiv(nanos, int64(time.Second)), floorMod(nanos, int64(time.Second))).UTC())
}

func floatText(f float64, bits int) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return strconv.FormatFloat(f, 'g', -1, bits)
}

func float16(b uint16) float32 {
	sign, exponent, mantissa := uint32(b>>15)<<31, int(b>>10&0x1f), uint32(b&0x3ff)
	switch exponent {
	case 0:
		f := float32(mantissa) / (1 << 24)
		if sign != 0 {
			return -f
		}
		return f
	case 0x1f:
		return math.Float32frombits(sign | 0xff<<23 | mantissa<<13)
	}
	return math.Float32frombits(sign | uint32(exponent+127-15)<<23 | mantissa<<13)
}

// intervalText is an interval as ISO 8601 writes a duration.
func intervalText(v parquet.Value) (string, error) {
	b := v.ByteArray()
	if len(b) != 12 {
		return "", damaged("an interval is not 12 bytes")
	}
	months, days, millis := binary.LittleEndian.Uint32(b), binary.LittleEndian.Uint32(b[4:]), binary.LittleEndian.Uint32(b[8:])
	return fmt.Sprintf("P%dM%dDT%d%sS", months, days, millis/1000, fraction(int(millis%1000)*int(time.Millisecond))), nil
}
