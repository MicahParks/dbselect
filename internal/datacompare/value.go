package datacompare

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

// names are the kinds as a sentence names them.
var names = map[engine.DataKind]string{
	engine.KindNumber: "a number", engine.KindFloat: "a float", engine.KindBool: "a boolean", engine.KindText: "text",
	engine.KindBytes: "bytes", engine.KindDate: "a date", engine.KindTime: "a time", engine.KindTimestamp: "a timestamp",
	engine.KindInstant: "a timestamp with a time zone", engine.KindUUID: "a UUID", engine.KindJSON: "JSON",
}

// readable are the kinds a target's kind reads a source's value as, beside its own.
var readable = map[engine.DataKind][]engine.DataKind{
	engine.KindNumber:    {engine.KindFloat, engine.KindBool},
	engine.KindFloat:     {engine.KindNumber},
	engine.KindBool:      {engine.KindNumber},
	engine.KindText:      {engine.KindUUID, engine.KindJSON},
	engine.KindBytes:     {engine.KindUUID},
	engine.KindDate:      {engine.KindTimestamp, engine.KindInstant},
	engine.KindTimestamp: {engine.KindDate, engine.KindInstant},
	engine.KindInstant:   {engine.KindDate, engine.KindTimestamp},
	engine.KindUUID:      {engine.KindText, engine.KindBytes},
	engine.KindJSON:      {engine.KindText},
}

// uuidBytes is how many bytes hold a UUID.
const uuidBytes = 16

// unreadable says why a target's column cannot be compared with a source's, or nothing where it can.
func unreadable(src, dst engine.DataType, oneEngine bool) string {
	switch {
	case src.Kind == engine.KindNone:
		return src.Why
	case dst.Kind == engine.KindNone:
		return dst.Why
	case src.Kind == engine.KindOwn || dst.Kind == engine.KindOwn:
		if oneEngine && src.Kind == dst.Kind && src.Own == dst.Own {
			return ""
		}
		own := src
		if own.Kind != engine.KindOwn {
			own = dst
		}
		return fmt.Sprintf("%s is compared only with the same type of the same database", own.Own)
	case src.Kind == engine.KindWritten:
		return ""
	case src.Kind == engine.KindUUID && dst.Kind == engine.KindBytes && dst.Length != uuidBytes,
		src.Kind == engine.KindBytes && dst.Kind == engine.KindUUID && src.Length != uuidBytes:
		return fmt.Sprintf("a UUID is compared with %d bytes, no other length", uuidBytes)
	case src.Kind == dst.Kind:
		return ""
	}
	for _, k := range readable[dst.Kind] {
		if k == src.Kind {
			return ""
		}
	}
	return fmt.Sprintf("%s has no one form as %s", names[src.Kind], names[dst.Kind])
}

// converter writes one side's values as the target's column keeps them.
type converter struct {
	from, to engine.DataType
	// zoned keeps an instant's offset, where both sides keep one.
	zoned bool
	trim  bool
	json  bool
	// single is a float of 32 bits kept in 64, which holds either its shortest digits, 0.1, or every digit of its
	// value, 0.10000000149011612, by how it was written: both are the source's.
	single bool
}

// valuePair is how a source column's values are compared with a target column's, and written as them.
type valuePair struct {
	source, target converter
	// emptyNull is a pair where one side cannot tell empty text from NULL, so neither does the compare.
	emptyNull bool
	float     bool
}

// of is what reads the values of one side.
func (p *valuePair) of(source bool) *converter {
	if source {
		return &p.source
	}
	return &p.target
}

func pairOf(src, dst engine.DataType) valuePair {
	json := src.Kind == engine.KindJSON || dst.Kind == engine.KindJSON
	trim := dst.Padded || (src.Padded && dst.Kind == engine.KindText)
	zoned := src.Zoned && dst.Zoned
	single := src.Kind == engine.KindFloat && src.Bits == 32 && dst.Kind == engine.KindFloat && dst.Bits != 32
	return valuePair{
		source:    converter{from: src, to: dst, zoned: zoned, trim: trim, json: json, single: single},
		target:    converter{from: dst, to: dst, zoned: zoned, trim: trim, json: json, single: single},
		emptyNull: src.EmptyNull || dst.EmptyNull,
		float:     dst.Kind == engine.KindFloat,
	}
}

// keyPairOf is pairOf for a column of the key, which sorts by the moment an instant names.
func keyPairOf(src, dst engine.DataType) valuePair {
	p := pairOf(src, dst)
	p.source.zoned, p.target.zoned = false, false
	return p
}

// null is v where the pair tells it from NULL.
func (p *valuePair) null(v []byte) bool {
	return v == nil || (p.emptyNull && len(v) == 0)
}

// nothing is a source's value the target's column keeps as NULL: a file writes no bytes as \x.
func (p *valuePair) nothing(src []byte) bool {
	return p.null(src) || (p.emptyNull && p.source.from.Kind == engine.KindWritten && p.source.to.Kind == engine.KindBytes &&
		len(src) == 2 && writtenBytes(src))
}

// same reports whether the target's value is what the source's would be kept as, and whether that keeps less than
// the source has. a and b are scratch.
func (p *valuePair) same(src, dst []byte, a, b *[]byte) (same, rounded bool) {
	if none := p.nothing(src); none || p.null(dst) {
		return none && p.null(dst), false
	}
	if bytes.Equal(src, dst) {
		return true, false
	}
	if sign := infinite(src); sign != 0 && p.source.to.Kind == engine.KindNumber {
		return sign == infinite(dst), false
	}
	var ok bool
	if *a, rounded, ok = p.source.convert((*a)[:0], src); !ok {
		return false, false
	}
	if *b, _, ok = p.target.convert((*b)[:0], dst); !ok {
		return false, rounded
	}
	return bytes.Equal(*a, *b), rounded
}

// infinite is the sign of an infinity, which no plain number is: PostgreSQL writes one as Infinity, and SQLite as Inf.
func infinite(v []byte) int {
	switch string(v) {
	case "Inf", "+Inf", "Infinity":
		return 1
	case "-Inf", "-Infinity":
		return -1
	}
	return 0
}

// holds reports a value of the source's that the target's column has a form for. a is scratch.
func (p *valuePair) holds(src []byte, a *[]byte) bool {
	if p.nothing(src) || (p.source.to.Kind == engine.KindText && !p.source.json) {
		return true
	}
	var ok bool
	*a, _, ok = p.source.convert((*a)[:0], src)
	return ok
}

// rounds reports a value of the source's that the target's column keeps less of. a is scratch.
func (p *valuePair) rounds(src []byte, a *[]byte) bool {
	if p.nothing(src) || p.source.from == p.source.to {
		return false
	}
	var rounded, ok bool
	*a, rounded, ok = p.source.convert((*a)[:0], src)
	return ok && rounded
}

// written is the source's value as the target is given it, nil for NULL. A value its kind cannot read is given as
// it is, for the target to take or refuse.
func (p *valuePair) written(src []byte) []byte {
	if p.nothing(src) {
		return nil
	}
	if p.source.json || (p.source.to.Kind == engine.KindBytes && p.source.from.Kind == engine.KindBytes) {
		return src
	}
	as := p.source
	// The zeros a column would fill bytes with are a UUID's own.
	as.trim = as.trim && as.to.Kind != engine.KindBytes
	// Never nil, which is NULL.
	out, _, ok := as.convert([]byte{}, src)
	if !ok {
		return src
	}
	if p.source.to.Kind == engine.KindFloat && p.source.to.Bits == 32 {
		// The shortest text of the greatest float is past it, and MySQL refuses it.
		if f, err := strconv.ParseFloat(string(out), 64); err == nil && math.Abs(f) > math.MaxFloat32 && !math.IsInf(f, 0) {
			if single, err := strconv.ParseFloat(string(out), 32); err == nil {
				return strconv.AppendFloat(nil, single, 'g', -1, 64)
			}
		}
	}
	if p.source.to.Zoned && !p.source.zoned {
		out = appendOffset(out, 0)
	}
	if p.source.keepsForm(src, out) {
		return src
	}
	return out
}

// keepsForm reports a value that its column holds as it is written, where the form it is compared in, out, is another:
// a number without a scale of its own has the zeros it ends in, and a float's zero its sign.
func (c *converter) keepsForm(src, out []byte) bool {
	switch {
	case c.from.Kind == engine.KindFloat && c.to.Kind == engine.KindFloat:
		return string(out) == "0" && string(src) == "-0"
	case c.from.Kind == engine.KindNumber && c.to.Kind == engine.KindNumber && c.to.Scale == engine.AnyScale && c.from.Bits == 0 && c.to.Bits == 0:
		// A number has no negative zero.
		return plainNumber.Match(src) && (src[0] != '-' || string(out) != "0")
	}
	return false
}

var plainNumber = regexp.MustCompile(`^-?\d+(\.\d+)?$`)

// Writer turns a column's value as ReadData reads it into what its Write takes, nil for NULL.
func Writer(t engine.DataType) func(value []byte) []byte {
	p := pairOf(t, t)
	return p.written
}

// convert appends v to out in the one form its kind has, as the target's column keeps it. rounded is a value the
// column keeps less of; ok is false for a value its kind cannot read.
func (c *converter) convert(out, v []byte) (_ []byte, rounded, ok bool) {
	switch c.to.Kind {
	case engine.KindNumber:
		return c.number(out, v)
	case engine.KindFloat:
		return c.float(out, v)
	case engine.KindBool:
		return c.bool(out, v)
	case engine.KindDate, engine.KindTimestamp, engine.KindInstant:
		return c.moment(out, v)
	case engine.KindTime:
		return c.time(out, v)
	case engine.KindUUID:
		out, ok = appendUUID(out, v, c.from.Kind == engine.KindBytes)
		return out, false, ok
	case engine.KindBytes:
		if c.from.Kind == engine.KindWritten {
			start := len(out)
			if out, ok = appendWrittenBytes(out, v, c.to.Length == uuidBytes); ok && c.trim {
				out = append(out[:start], bytes.TrimRight(out[start:], "\x00")...)
			}
			return out, false, ok
		}
		if c.from.Kind == engine.KindUUID {
			if out, ok = appendUUIDBytes(out, v); !ok {
				return out, false, false
			}
			if c.trim {
				out = bytes.TrimRight(out, "\x00")
			}
			return out, false, true
		}
		if c.trim {
			v = bytes.TrimRight(v, "\x00")
		}
		return append(out, v...), false, true
	}
	if c.from.Region && c.to.Region {
		return c.region(out, v)
	}
	if c.json {
		out, ok = appendJSON(out, v)
		return out, false, ok
	}
	if c.from.Kind == engine.KindUUID {
		out, ok = appendUUID(out, v, false)
		return out, false, ok
	}
	if c.trim {
		v = bytes.TrimRight(v, " ")
	}
	return append(out, v...), false, true
}

func appendUUIDBytes(out, v []byte) ([]byte, bool) {
	text, ok := appendUUID(nil, v, false)
	if !ok {
		return out, false
	}
	for _, part := range bytes.Split(text, []byte("-")) {
		out, _ = hex.AppendDecode(out, part)
	}
	return out, true
}

func writtenBytes(v []byte) bool {
	return len(v) >= 2 && (v[0] == '\\' || v[0] == '0') && (v[1] == 'x' || v[1] == 'X')
}

// appendWrittenBytes appends the bytes a file writes as \x or 0x and their hex, and where a column is of a UUID's
// bytes, as one.
func appendWrittenBytes(out, v []byte, uuid bool) ([]byte, bool) {
	if !writtenBytes(v) {
		if uuid {
			return appendUUIDBytes(out, v)
		}
		return out, false
	}
	out, err := hex.AppendDecode(out, v[2:])
	return out, err == nil
}

func (c *converter) bool(out, v []byte) (_ []byte, rounded, ok bool) {
	if c.from.Kind == engine.KindWritten {
		switch strings.ToLower(string(bytes.TrimSpace(v))) {
		case "true", "t", "yes", "y", "1":
			return append(out, "true"...), false, true
		case "false", "f", "no", "n", "0":
			return append(out, "false"...), false, true
		}
		return out, false, false
	}
	switch string(v) {
	case "t", "true", "TRUE", "1":
		return append(out, "true"...), false, true
	case "f", "false", "FALSE", "0":
		return append(out, "false"...), false, true
	}
	start := len(out)
	out, _, ok = appendNumber(out, v, engine.AnyScale)
	if !ok {
		return out, false, false
	}
	n := string(out[start:])
	if n == "0" {
		return append(out[:start], "false"...), false, true
	}
	return append(out[:start], "true"...), n != "1", true
}

func (c *converter) number(out, v []byte) (_ []byte, rounded, ok bool) {
	if c.from.Kind == engine.KindBool {
		start := len(out)
		if out, rounded, ok = c.bool(out, v); !ok {
			return out, false, false
		}
		if string(out[start:]) == "true" {
			return append(out[:start], '1'), rounded, true
		}
		return append(out[:start], '0'), rounded, true
	}
	if bits := c.from.Bits; bits != 0 {
		// A float is the shortest number that reads back as it, whatever digits its column showed.
		if _, err := strconv.ParseInt(string(v), 10, 64); err != nil {
			if f, err := strconv.ParseFloat(string(v), bits); err == nil {
				v = strconv.AppendFloat(nil, f, 'g', -1, bits)
			}
		}
	}
	start := len(out)
	out, rounded, ok = appendNumber(out, v, c.to.Scale)
	if !ok || c.to.Bits == 0 {
		return out, rounded, ok
	}
	// A column that keeps a 64-bit integer or a float.
	if _, err := strconv.ParseInt(string(out[start:]), 10, 64); err == nil {
		return out, rounded, true
	}
	f, err := strconv.ParseFloat(string(out[start:]), c.to.Bits)
	if err != nil {
		return out, rounded, true
	}
	whole := string(out[start:])
	out, _, ok = appendNumber(out[:start], strconv.AppendFloat(nil, f, 'g', -1, c.to.Bits), engine.AnyScale)
	return out, rounded || string(out[start:]) != whole, ok
}

func (c *converter) float(out, v []byte) (_ []byte, rounded, ok bool) {
	if c.from.Kind == engine.KindWritten {
		// Go reads more as a number than a file writes as one: 0x10, 1_000.
		if v = bytes.TrimSpace(v); bytes.ContainsAny(v, "xXpP_") {
			return out, false, false
		}
	}
	f, err := strconv.ParseFloat(string(v), 64)
	if err != nil {
		return out, false, false
	}
	bits := c.to.Bits
	if bits == 0 {
		bits = 64
	}
	switch {
	case math.IsNaN(f):
		return append(out, "NaN"...), false, true
	case math.IsInf(f, 1):
		return append(out, "Infinity"...), false, true
	case math.IsInf(f, -1):
		return append(out, "-Infinity"...), false, true
	case f == 0:
		return append(out, '0'), false, true
	}
	kept := f
	if bits == 32 {
		// Read at the size it was written at: 0.1 is one float at 32 bits and another at 64.
		n, err := strconv.ParseFloat(string(v), 32)
		if err != nil {
			// Past the greatest of 32 bits: as an infinity it would be another value.
			return out, false, false
		}
		kept = n
	}
	if c.single {
		n := float32(f)
		if short, err := strconv.ParseFloat(strconv.FormatFloat(float64(n), 'g', -1, 32), 64); err == nil && (float64(n) == f || short == f) {
			kept, bits = float64(n), 32
		}
	}
	start := len(out)
	out = strconv.AppendFloat(out, kept, 'g', -1, bits)
	switch c.from.Kind {
	case engine.KindNumber, engine.KindWritten:
		was, _, wasOK := appendNumber(nil, v, engine.AnyScale)
		is, _, isOK := appendNumber(nil, out[start:], engine.AnyScale)
		rounded = wasOK && isOK && !bytes.Equal(was, is)
	case engine.KindFloat:
		rounded = c.to.Bits == 32 && c.from.Bits != 32 && kept != f
	}
	return out, rounded, true
}

// maxExponent bounds the digits a number written with an exponent is spelled out to.
const maxExponent = 5000

// appendNumber appends a number in plain digits, with no zero that says nothing, rounded half away from zero to
// scale digits after the point.
func appendNumber(out, v []byte, scale int) (_ []byte, rounded, ok bool) {
	v = bytes.TrimSpace(v)
	negative := false
	if len(v) > 0 && (v[0] == '-' || v[0] == '+') {
		negative, v = v[0] == '-', v[1:]
	}
	exponent := 0
	if e := bytes.IndexAny(v, "eE"); e >= 0 {
		var err error
		if exponent, err = strconv.Atoi(string(v[e+1:])); err != nil || exponent > maxExponent || exponent < -maxExponent {
			return out, false, false
		}
		v = v[:e]
	}
	whole, fraction, _ := bytes.Cut(v, []byte("."))
	if len(whole)+len(fraction) == 0 || !digits(whole) || !digits(fraction) {
		return out, false, false
	}
	if exponent != 0 {
		all := append(append(make([]byte, 0, len(whole)+len(fraction)+max(exponent, -exponent)), whole...), fraction...)
		point := len(whole) + exponent
		switch {
		case point <= 0:
			whole, fraction = nil, append(bytes.Repeat([]byte("0"), -point), all...)
		case point >= len(all):
			whole, fraction = append(all, bytes.Repeat([]byte("0"), point-len(all))...), nil
		default:
			whole, fraction = all[:point], all[point:]
		}
	}
	whole = bytes.TrimLeft(whole, "0")
	fraction = bytes.TrimRight(fraction, "0")
	if scale != engine.AnyScale && len(fraction) > scale {
		up := fraction[scale] >= '5'
		kept := make([]byte, 0, len(whole)+scale+1)
		kept = append(append(append(kept, '0'), whole...), fraction[:scale]...)
		if up {
			for i := len(kept) - 1; ; i-- {
				if kept[i] != '9' {
					kept[i]++
					break
				}
				kept[i] = '0'
			}
		}
		at := len(kept) - scale
		whole, fraction = bytes.TrimLeft(kept[:at], "0"), bytes.TrimRight(kept[at:], "0")
		rounded = true
	}
	if len(whole)+len(fraction) == 0 {
		return append(out, '0'), rounded, true
	}
	if negative {
		out = append(out, '-')
	}
	if len(whole) == 0 {
		out = append(out, '0')
	}
	out = append(out, whole...)
	if len(fraction) > 0 {
		out = append(append(out, '.'), fraction...)
	}
	return out, rounded, true
}

func digits(v []byte) bool {
	for _, c := range v {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// compareNumbers compares two numbers as appendNumber writes them.
func compareNumbers(a, b []byte) int {
	an, bn := a[0] == '-', b[0] == '-'
	switch {
	case an && !bn:
		return -1
	case bn && !an:
		return 1
	case an:
		a, b = b[1:], a[1:]
	}
	aw, af, _ := bytes.Cut(a, []byte("."))
	bw, bf, _ := bytes.Cut(b, []byte("."))
	if len(aw) != len(bw) {
		if len(aw) < len(bw) {
			return -1
		}
		return 1
	}
	if c := bytes.Compare(aw, bw); c != 0 {
		return c
	}
	return bytes.Compare(af, bf)
}

// moment reads a date and a time: 2026-01-31, a space or a T, 15:04:05.999, and an offset or a Z.
func (c *converter) moment(out, v []byte) (_ []byte, rounded, ok bool) {
	t, offset, ok := parseMoment(v)
	if !ok {
		return out, false, false
	}
	if offset != 0 && (!c.zoned || c.to.Kind != engine.KindInstant) {
		t, offset = t.Add(-time.Duration(offset)*time.Second), 0
	}
	if c.to.Kind == engine.KindDate {
		h, m, s := t.Clock()
		return t.AppendFormat(out, time.DateOnly), h+m+s+t.Nanosecond() != 0, true
	}
	kept := roundTime(t, lastMoment, c.to.Fraction)
	if y := kept.Year(); y < 1 || y > 9999 {
		return out, false, false
	}
	out = kept.AppendFormat(out, "2006-01-02 15:04:05.999999999")
	if c.zoned && c.to.Kind == engine.KindInstant {
		out = appendOffset(out, offset)
	}
	return out, !kept.Equal(t), true
}

// region rounds a time's fraction to the digits its column keeps, and leaves its zone as it is written.
func (c *converter) region(out, v []byte) (_ []byte, rounded, ok bool) {
	point := bytes.IndexByte(v, '.')
	if c.to.Fraction >= 9 || point < 0 || len(v) < point+10 {
		return append(out, v...), false, true
	}
	zone := point + 10
	kept := v[point+1+c.to.Fraction : zone]
	if len(bytes.Trim(kept, "0")) == 0 {
		return append(out, v...), false, true
	}
	if t, err := time.Parse("2006-01-02 15:04:05.999999999", string(v[:zone])); err == nil {
		out = roundTime(t, lastMoment, c.to.Fraction).AppendFormat(out, "2006-01-02 15:04:05.000000000")
		return append(out, v[zone:]...), true, true
	}
	return out, false, false
}

func appendOffset(out []byte, seconds int) []byte {
	sign := byte('+')
	if seconds < 0 {
		sign, seconds = '-', -seconds
	}
	return fmt.Appendf(append(out, ' ', sign), "%02d:%02d", seconds/3600, seconds/60%60)
}

// lastMoment is the last a date's four digits name, and lastClock the last of a day.
var (
	lastMoment = time.Date(9999, 12, 31, 23, 59, 59, 999_999_999, time.UTC)
	lastClock  = time.Date(1, 1, 1, 23, 59, 59, 999_999_999, time.UTC)
)

// roundTime is t as a column that keeps the fraction has it. One that would round past last is cut instead, since
// the end of a day and the end of time are written as the last moment before them.
func roundTime(t, last time.Time, fraction int) time.Time {
	unit := time.Second
	switch {
	case fraction == engine.FractionMinute:
		unit = time.Minute
	case fraction == engine.FractionDatetime:
		// SQL Server shows its 300ths of a second by their milliseconds: .000, .003, .007.
		ticks := (int64(t.Nanosecond())*3 + 5_000_000) / 10_000_000
		kept := t.Truncate(time.Second).Add(time.Duration((ticks*10+1)/3) * time.Millisecond)
		if kept.After(last) && !t.After(last) {
			return last.Truncate(time.Second).Add(997 * time.Millisecond)
		}
		return kept
	case fraction >= 9:
		return t
	default:
		for range fraction {
			unit /= 10
		}
	}
	if kept := t.Round(unit); !kept.After(last) || t.After(last) {
		return kept
	}
	return t.Truncate(unit)
}

// parseMoment is the wall clock v names, as UTC, and the offset it is written with.
func parseMoment(v []byte) (t time.Time, offset int, ok bool) {
	if len(v) < 10 || v[4] != '-' || v[7] != '-' {
		return t, 0, false
	}
	year, ok1 := number(v[:4])
	month, ok2 := number(v[5:7])
	day, ok3 := number(v[8:10])
	if !ok1 || !ok2 || !ok3 || month < 1 || month > 12 || day < 1 || day > 31 {
		return t, 0, false
	}
	var clock time.Duration
	if rest := v[10:]; len(rest) > 0 {
		if rest[0] != ' ' && rest[0] != 'T' {
			return t, 0, false
		}
		if clock, rest, ok = parseClock(rest[1:]); !ok {
			return t, 0, false
		}
		if offset, ok = parseOffset(rest); !ok {
			return t, 0, false
		}
	}
	midnight := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if midnight.Day() != day {
		return t, 0, false
	}
	return midnight.Add(clock), offset, true
}

func number(v []byte) (int, bool) {
	n := 0
	for _, c := range v {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, len(v) > 0
}

// parseClock reads 15:04:05.999999999, its seconds and their fraction left out or not, and returns what follows. A
// day's end may be 24:00:00.
func parseClock(v []byte) (time.Duration, []byte, bool) {
	if len(v) < 5 {
		return 0, nil, false
	}
	hours, ok := number(v[:2])
	if !ok || hours > 24 {
		return 0, nil, false
	}
	d, rest, ok := parseMinutes(v[2:])
	if !ok || (hours == 24 && d != 0) {
		return 0, nil, false
	}
	return time.Duration(hours)*time.Hour + d, rest, true
}

// parseMinutes reads what follows a clock's hours: :04, :04:05, or :04:05.999999999.
func parseMinutes(v []byte) (time.Duration, []byte, bool) {
	if len(v) < 3 || v[0] != ':' {
		return 0, nil, false
	}
	minutes, ok := number(v[1:3])
	if !ok || minutes > 59 {
		return 0, nil, false
	}
	d := time.Duration(minutes) * time.Minute
	v = v[3:]
	if len(v) == 0 || v[0] != ':' {
		return d, v, true
	}
	if len(v) < 3 {
		return 0, nil, false
	}
	seconds, ok := number(v[1:3])
	if !ok || seconds > 60 {
		return 0, nil, false
	}
	d += time.Duration(seconds) * time.Second
	v = v[3:]
	if len(v) == 0 || v[0] != '.' {
		return d, v, true
	}
	unit := time.Second / 10
	i := 1
	for ; i < len(v) && v[i] >= '0' && v[i] <= '9'; i++ {
		d += time.Duration(v[i]-'0') * unit
		unit /= 10
	}
	return d, v[i:], true
}

// span reads a time of day, 24:00:00 its end, or a span as MySQL keeps one: up to 838 hours, and below zero.
func span(v []byte) (time.Duration, bool) {
	negative := len(v) > 0 && v[0] == '-'
	if negative {
		v = v[1:]
	}
	at := bytes.IndexByte(v, ':')
	if at < 2 || at > 3 {
		return 0, false
	}
	hours, ok := number(v[:at])
	d, rest, clock := parseMinutes(v[at:])
	if !ok || !clock || len(rest) > 0 {
		return 0, false
	}
	if d += time.Duration(hours) * time.Hour; negative {
		d = -d
	}
	return d, true
}

// parseOffset reads nothing, Z, UTC, +02, +0200, +02:00, or +02:00:00, after a space or not, in seconds.
func parseOffset(v []byte) (int, bool) {
	v = bytes.TrimLeft(v, " ")
	if len(v) == 0 || string(v) == "Z" || string(v) == "UTC" {
		return 0, true
	}
	sign := 1
	switch v[0] {
	case '-':
		sign = -1
	case '+':
	default:
		return 0, false
	}
	text := bytes.ReplaceAll(v[1:], []byte(":"), nil)
	if len(text) < 2 || len(text)%2 != 0 || len(text) > 6 {
		return 0, false
	}
	seconds, unit := 0, 3600
	for i := 0; i < len(text); i += 2 {
		n, ok := number(text[i : i+2])
		if !ok {
			return 0, false
		}
		seconds += n * unit
		unit /= 60
	}
	return sign * seconds, true
}

// time writes what span reads, with two digits of hours at least.
func (c *converter) time(out, v []byte) (_ []byte, rounded, ok bool) {
	d, ok := span(v)
	if !ok {
		return out, false, false
	}
	midnight := lastClock.Truncate(24 * time.Hour)
	t := midnight.Add(max(d, -d))
	kept := roundTime(t, lastClock, c.to.Fraction)
	rounded = !kept.Equal(t)
	whole := int(kept.Sub(midnight) / time.Hour)
	if d < 0 && !kept.Equal(midnight) {
		out = append(out, '-')
	}
	if whole < 10 {
		out = append(out, '0')
	}
	out = strconv.AppendInt(out, int64(whole), 10)
	return kept.AppendFormat(out, ":04:05.999999999"), rounded, true
}

// appendUUID appends a UUID in lower case with its hyphens, read from its 16 bytes or its text.
func appendUUID(out, v []byte, raw bool) ([]byte, bool) {
	var id [uuidBytes]byte
	if raw {
		if len(v) != uuidBytes {
			return out, false
		}
		copy(id[:], v)
	} else {
		text := bytes.Trim(v, "{} ")
		if len(text) == 36 {
			text = bytes.ReplaceAll(text, []byte("-"), nil)
		}
		if len(text) != 2*uuidBytes {
			return out, false
		}
		if _, err := hex.Decode(id[:], text); err != nil {
			return out, false
		}
	}
	for i, b := range id {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = hex.AppendEncode(out, []byte{b})
	}
	return out, true
}

// appendJSON appends JSON with its keys in order, no space, and each number in plain digits, so two texts of one
// value are alike.
func appendJSON(out, v []byte) ([]byte, bool) {
	decoder := json.NewDecoder(bytes.NewReader(v))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return out, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return out, false
	}
	text, err := json.Marshal(plainNumbers(value))
	if err != nil {
		return out, false
	}
	return append(out, text...), true
}

func plainNumbers(v any) any {
	switch v := v.(type) {
	case json.Number:
		if text, _, ok := appendNumber(nil, []byte(v), engine.AnyScale); ok {
			return json.Number(text)
		}
	case []any:
		for i := range v {
			v[i] = plainNumbers(v[i])
		}
	case map[string]any:
		for k := range v {
			v[k] = plainNumbers(v[k])
		}
	}
	return v
}

// compareKeys compares two values of the pair, a column of the key, as convert writes them.
func (c *Column) compareKeys(a, b []byte) int {
	if c.Target.Compare != nil {
		return c.Target.Compare(a, b)
	}
	switch c.Target.Type.Kind {
	case engine.KindNumber:
		return compareNumbers(a, b)
	case engine.KindFloat:
		x, _ := strconv.ParseFloat(string(a), 64)
		y, _ := strconv.ParseFloat(string(b), 64)
		switch {
		case x < y || (math.IsNaN(y) && !math.IsNaN(x)):
			return -1
		case x > y || (math.IsNaN(x) && !math.IsNaN(y)):
			return 1
		}
		return 0
	}
	return bytes.Compare(a, b)
}
