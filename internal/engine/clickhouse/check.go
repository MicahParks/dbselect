package clickhouse

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// sent is a value as an INSERT sends it.
type sent struct {
	text string
	// place is the parameter's place in the statement, empty for the column's own.
	place string
	// cut is a value the column keeps less of: digits, or a time of day.
	cut bool
	// lost says so of a value typed by hand, which is refused. It is empty for a number a Float rounds, as it does most.
	lost string
}

// checker checks the values of one type before they are sent. ClickHouse stores a number past what a type holds, a date
// past its ends, and a time that is none as other values, without a word, so what it would change is refused here, and
// what a type cuts is told. A checker with no function and no parts takes any value.
type checker struct {
	typeName string
	null     bool
	check    func(text string, inside bool) (sent, error)
	// parts are what the values within an Array, a Map, or a Tuple are checked by.
	parts []*checker
}

// checkers are what the values of columns of these types are checked by, nil for a type that keeps every text or
// refuses it.
func checkers(ctx context.Context, conn *sql.Conn, types []string) ([]*checker, error) {
	var dates []*dated
	out := make([]*checker, len(types))
	for i, t := range types {
		if c := checkerOf(t, &dates); c.checks() {
			out[i] = c
		}
	}
	return out, limits(ctx, conn, dates)
}

func (c *checker) checks() bool {
	return c.check != nil || c.parts != nil
}

func checkerOf(typeName string, dates *[]*dated) *checker {
	c := &checker{typeName: base(typeName), null: nullable(typeName)}
	f := family(typeName)
	switch f {
	case "Variant", "Dynamic", "JSON", "Nothing":
		c.null = true
	case "Date", "Date32", "DateTime", "DateTime64":
		d := &dated{typeName: c.typeName}
		*dates = append(*dates, d)
		c.check = d.check
	case "Time", "Time64":
		c.check = c.time
	case "Float32", "Float64":
		c.check = c.float
	case "Array", "Map":
		for _, p := range args(typeName) {
			c.parts = append(c.parts, checkerOf(p, dates))
		}
	case "Tuple":
		for _, p := range args(typeName) {
			_, t := tupleField(p)
			c.parts = append(c.parts, checkerOf(t, dates))
		}
	default:
		if strings.HasPrefix(f, "Decimal") {
			c.check = c.decimal
		} else if _, _, ok := bits(f); ok {
			c.check = c.integer
		}
	}
	return c
}

// value checks a column's whole value.
func (c *checker) value(text string) (sent, error) {
	if c.check != nil {
		return c.check(text, false)
	}
	r := &literal{s: text}
	err := r.value(c)
	if r.space(); err == nil && r.at < len(r.s) {
		err = errLiteral
	}
	if err == errLiteral {
		err = fmt.Errorf("%s is not written as ClickHouse writes %s", clipped(text), article(c.typeName))
	}
	if err != nil {
		return sent{}, err
	}
	r.out.WriteString(r.s[r.kept:])
	return sent{text: r.out.String(), cut: r.cut, lost: r.lost}, nil
}

// clipped is text as an error shows it.
func clipped(text string) string {
	const most = 200
	if len(text) <= most {
		return text
	}
	return strings.ToValidUTF8(text[:most], "") + "…"
}

// bits are the size and the sign of an integer type.
func bits(name string) (size int, signed, ok bool) {
	digits, unsigned := strings.CutPrefix(name, "UInt")
	if !unsigned {
		if digits, ok = strings.CutPrefix(name, "Int"); !ok {
			return 0, false, false
		}
	}
	size, err := strconv.Atoi(digits)
	return size, !unsigned, err == nil
}

// integer refuses a whole number past the type's ends, which ClickHouse wraps around. Other text is its own to refuse.
func (c *checker) integer(text string, _ bool) (sent, error) {
	kept := sent{text: text}
	size, signed, _ := bits(family(c.typeName))
	digits := strings.TrimLeft(text, "+-")
	if digits == "" || len(text)-len(digits) > 1 || leading(digits) != len(digits) {
		return kept, nil
	}
	if len(digits) < 3 && (signed || text[0] != '-') {
		return kept, nil
	}
	first, last := new(big.Int), new(big.Int)
	if signed {
		last.Lsh(big.NewInt(1), uint(size-1))
		first.Neg(last)
	} else {
		last.Lsh(big.NewInt(1), uint(size))
	}
	last.Sub(last, big.NewInt(1))
	if size <= 64 {
		if signed {
			if _, err := strconv.ParseInt(text, 10, size); err == nil {
				return kept, nil
			}
		} else if _, err := strconv.ParseUint(strings.TrimPrefix(text, "+"), 10, size); err == nil {
			return kept, nil
		}
	}
	n, ok := new(big.Int).SetString(text, 10)
	if !ok || n.Cmp(first) >= 0 && n.Cmp(last) <= 0 {
		return kept, nil
	}
	return sent{}, fmt.Errorf("%s is not from %s to %s, the numbers %s holds", clipped(text), first, last, article(c.typeName))
}

// article is a type with the article it is read with.
func article(typeName string) string {
	if strings.ContainsRune("AEI", rune(typeName[0])) {
		return "an " + typeName
	}
	return "a " + typeName
}

// decimal tells a number with more decimals than the type keeps, which ClickHouse cuts off.
func (c *checker) decimal(text string, _ bool) (sent, error) {
	kept := sent{text: text}
	if digits, point, ok := numberParts(text); ok && len(digits)-point > scale(c.typeName) {
		kept.cut, kept.lost = true, fmt.Sprintf("%s has more decimals than %s keeps", clipped(text), article(c.typeName))
	}
	return kept, nil
}

// scale is how many decimals a Decimal keeps: the second of a Decimal(P, S)'s numbers, and the one of a Decimal64(S).
func scale(typeName string) int {
	params := args(typeName)
	if family(typeName) == "Decimal" {
		if len(params) < 2 {
			return 0
		}
		params = params[1:]
	}
	if len(params) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(params[0])
	return n
}

// numberParts are a decimal number's digits with no zero at either end, and how many of them stand before its point.
func numberParts(text string) (digits string, point int, ok bool) {
	s := strings.TrimLeft(text, "+-")
	if at := strings.IndexAny(s, "eE"); at >= 0 {
		exponent, err := strconv.Atoi(s[at+1:])
		if err != nil {
			return "", 0, false
		}
		point, s = exponent, s[:at]
	}
	whole, rest, _ := strings.Cut(s, ".")
	if s = whole + rest; s == "" || leading(s) != len(s) {
		return "", 0, false
	}
	point += len(whole)
	digits = strings.TrimLeft(s, "0")
	point -= len(s) - len(digits)
	if digits = strings.TrimRight(digits, "0"); digits == "" {
		return "", 0, true
	}
	return digits, point, true
}

// float refuses a number the type holds only as infinity, and tells one that reads back with other digits.
func (c *checker) float(text string, _ bool) (sent, error) {
	kept := sent{text: text}
	size, sure := 64, 15
	if c.typeName == "Float32" {
		size, sure = 32, 6
	}
	if len(text) <= sure && !strings.ContainsAny(text, "eE") {
		return kept, nil
	}
	digits, point, ok := numberParts(text)
	if !ok {
		return kept, nil
	}
	f, err := strconv.ParseFloat(text, size)
	if math.IsInf(f, 0) {
		return sent{}, fmt.Errorf("%s is past the largest number a %s holds", clipped(text), c.typeName)
	}
	if err != nil {
		return kept, nil
	}
	got, at, _ := numberParts(strconv.FormatFloat(f, 'e', -1, size))
	kept.cut = got != digits || at != point
	return kept, nil
}

// time refuses hours and minutes alone, which ClickHouse takes for minutes and seconds, and minutes and seconds past
// 59, which it carries over, and tells digits of a second that the type does not keep.
func (c *checker) time(text string, _ bool) (sent, error) {
	kept := sent{text: text}
	if !strings.Contains(text, ":") {
		return kept, nil
	}
	whole, digits, _ := strings.Cut(text, ".")
	parts := strings.Split(strings.TrimPrefix(whole, "-"), ":")
	for i, p := range parts {
		if p == "" || leading(p) != len(p) || len(p) > 3 {
			return kept, nil
		}
		if i > 0 && integer(p) > 59 {
			return sent{}, fmt.Errorf("%s is no time", text)
		}
	}
	if len(parts) == 2 {
		return sent{}, fmt.Errorf("%s does not say whether it is hours or minutes: write it as 10:20:00", text)
	}
	if len(strings.TrimRight(digits, "0")) > precision(c.typeName) {
		kept.cut, kept.lost = true, fmt.Sprintf("%s has more digits of a second than %s keeps", text, article(c.typeName))
	}
	return kept, nil
}

// cuts counts the values of an import that their column keeps less of.
type cuts struct {
	count, first uint64
}

func (c *cuts) add(row uint64) {
	if c.count == 0 {
		c.first = row
	}
	c.count++
}

// cutValues are the columns with values cut, in the import's order.
func cutValues(columns, types []string, counted []cuts) []*dbselectv1.CutValues {
	var out []*dbselectv1.CutValues
	for i, c := range counted {
		if c.count > 0 {
			out = append(out, dbselectv1.CutValues_builder{Column: &columns[i], DataType: &types[i], Count: &c.count, FirstRow: &c.first}.Build())
		}
	}
	return out
}
