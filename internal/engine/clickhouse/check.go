package clickhouse

import (
	"context"
	"database/sql"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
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
	// picks are what a Variant, a Dynamic, or a JSON stores for the values learn asked of, and nil for any other type. zone
	// is the session's.
	picks map[string]picked
	zone  *time.Location
}

// found are the checkers made for some types that the server is asked for: of dates, whose ends it says, and of types whose
// values learn asks about.
type found struct {
	dates []*dated
	picks []*checker
}

// checkers are what the values of columns of these types are checked by, nil for a type that keeps every text or
// refuses it.
func checkers(ctx context.Context, conn *sql.Conn, types []string) ([]*checker, error) {
	var asked found
	out := make([]*checker, len(types))
	for i, t := range types {
		if c := checkerOf(t, &asked); c.checks() {
			out[i] = c
		}
	}
	if len(asked.dates) == 0 && len(asked.picks) == 0 {
		return out, nil
	}
	zone, err := limits(ctx, conn, asked.dates)
	for _, c := range asked.picks {
		c.zone = zone
	}
	return out, err
}

func (c *checker) checks() bool {
	return c.check != nil || c.parts != nil || c.picks != nil
}

func checkerOf(typeName string, asked *found) *checker {
	c := &checker{typeName: base(typeName), null: nullable(typeName)}
	f := family(typeName)
	if learns(f) {
		c.picks = map[string]picked{}
		asked.picks = append(asked.picks, c)
	}
	switch f {
	case "Variant", "Dynamic", "JSON", "Nothing":
		c.null = true
	case "Date", "Date32", "DateTime", "DateTime64":
		d := &dated{typeName: c.typeName}
		asked.dates = append(asked.dates, d)
		c.check = d.check
	case "Time", "Time64":
		c.check = c.time
	case "Float32", "Float64":
		c.check = c.float
	case "BFloat16":
		c.check = c.bfloat
	case "FixedString":
		c.check = c.fixed
	case "Array", "Map":
		for _, p := range args(typeName) {
			c.parts = append(c.parts, checkerOf(p, asked))
		}
	case "Tuple":
		for _, p := range args(typeName) {
			_, t := tupleField(p)
			c.parts = append(c.parts, checkerOf(t, asked))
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
	if c.picks != nil {
		kept, err := c.pick(text, text)
		kept.text = text
		return kept, err
	}
	if c.check != nil {
		return c.check(text, false)
	}
	r := &literal{s: text}
	err := r.value(c)
	if r.space(); err == nil && r.at < len(r.s) {
		err = errLiteral
	}
	if err == errLiteral {
		err = fmt.Errorf("%s is not written as ClickHouse writes %s", engine.Clip(text), article(c.typeName))
	}
	if err != nil {
		return sent{}, err
	}
	r.out.WriteString(r.s[r.kept:])
	return sent{text: r.out.String(), cut: r.cut, lost: r.lost}, nil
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
	return sent{}, fmt.Errorf("%s is not from %s to %s, the numbers %s holds", engine.Clip(text), first, last, article(c.typeName))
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
	if engine.PastScale(text, scale(c.typeName)) {
		kept.cut, kept.lost = true, fmt.Sprintf("%s has more decimals than %s keeps", engine.Clip(text), article(c.typeName))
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

// float refuses a number the type holds only as infinity, and tells one that reads back with other digits.
func (c *checker) float(text string, _ bool) (sent, error) {
	kept := sent{text: text}
	size := 64
	if c.typeName == "Float32" {
		size = 32
	}
	rounded, past := engine.Float(text, size)
	if past {
		return sent{}, fmt.Errorf("%s is past the largest number a %s holds", engine.Clip(text), c.typeName)
	}
	kept.cut = rounded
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
