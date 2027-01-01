package clickhouse

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/MicahParks/dbselect/internal/engine"
)

// picked is the type ClickHouse gives a value in a Variant or a Dynamic, and the value it stores, as it is written within
// an Array.
type picked struct {
	typeName, literal string
}

// learns reports a type whose values the server must be asked about: a Variant and a Dynamic have each be of the first of
// their types that reads it, and a JSON's texts likewise, so that a 30 February is a Date in March.
func learns(f string) bool {
	return f == "Variant" || f == "Dynamic" || f == "JSON"
}

// learn asks the server what it stores for the texts of a column, and for each value within them that is a Variant's, a
// Dynamic's, or a JSON's. The format function reads a text as an INSERT does.
func (c *checker) learn(ctx context.Context, conn *sql.Conn, texts []string) error {
	if c.picks != nil {
		return c.ask(ctx, conn, c.typeName, "[v]", slices.DeleteFunc(texts, func(text string) bool { return !c.doubtful(text) }))
	}
	if !c.learns() {
		return nil
	}
	within := map[*checker][]string{}
	for _, text := range texts {
		r := &literal{s: text}
		r.each = func(c *checker, raw string) error {
			if text, err := unquote(raw); c.picks != nil && (err != nil || c.doubtful(text)) && !strings.EqualFold(raw, "NULL") {
				within[c] = append(within[c], raw)
			}
			return nil
		}
		// What does not read as its type is refused as it is checked.
		_ = r.value(c)
	}
	for c, values := range within {
		if err := c.ask(ctx, conn, "Array("+c.typeName+")", "v", values); err != nil {
			return err
		}
	}
	return nil
}

// learns reports a type with a value to learn of at any depth.
func (c *checker) learns() bool {
	return c.picks != nil || slices.ContainsFunc(c.parts, (*checker).learns)
}

// doubtful is a text whose value may be stored as another: in a JSON, which is asked about whole, only one with a date or
// a number of many digits in it, or one of a type that declares some of its paths'.
func (c *checker) doubtful(text string) bool {
	return family(c.typeName) != "JSON" || len(args(c.typeName)) > 0 || doubtful.MatchString(text)
}

var doubtful = regexp.MustCompile(`"\s*[0-9A-Za-z]{0,9},?\s*[0-9]{1,4}[-/ :.][^"]*"|[0-9.]{16}|[0-9][eE]`)

// ask fills picks by what the server makes of values. Each is a whole text of this type, or where typeName is an Array of
// it a value as an Array has it. list is the Array with the value alone.
func (c *checker) ask(ctx context.Context, conn *sql.Conn, typeName, list string, values []string) error {
	clear(c.picks)
	slices.Sort(values)
	values = slices.Compact(values)
	if len(values) == 0 {
		return nil
	}
	typeOf := "'JSON'"
	switch family(c.typeName) {
	case "Variant":
		typeOf = "toString(variantType(" + list + "[1]))"
	case "Dynamic":
		typeOf = "dynamicType(" + list + "[1])"
	}
	rows := make([]string, len(values))
	for i, v := range values {
		if list == "v" {
			v = "[" + v + "]"
		}
		rows[i] = "(" + strconv.Itoa(i) + "," + quoteValue(v) + ")"
	}
	// The rows are in the query's text, which the server else reads no further than 256 KiB.
	ctx = context.WithValue(ctx, settingsKey{}, clickhouse.Settings{"allow_suspicious_variant_types": 1, "max_query_size": math.MaxInt64})
	got, err := conn.QueryContext(ctx, "SELECT n, "+typeOf+", toString("+list+") FROM format(Values, ?, ?)", "n UInt32, v "+typeName, strings.Join(rows, ","))
	if err != nil {
		return err
	}
	defer got.Close()
	for got.Next() {
		var n uint32
		var p picked
		if err := got.Scan(&n, &p.typeName, &p.literal); err != nil {
			return err
		}
		p.literal = p.literal[1 : len(p.literal)-1]
		c.picks[values[n]] = p
	}
	return got.Err()
}

// pick refuses a value that learn found stored as another one, and tells one of which the type it is given keeps less.
// It was asked as given, and text is what that says, without the quotes it has within an Array.
func (c *checker) pick(given, text string) (kept sent, err error) {
	kept = sent{text: text}
	p, ok := c.picks[given]
	if !ok {
		return kept, nil
	}
	if family(p.typeName) == "JSON" {
		stored, err := unquote(p.literal)
		if err != nil {
			return kept, nil
		}
		one, err := c.documents(text, stored)
		kept.add(one)
		return kept, err
	}
	type leaf struct{ typeName, text string }
	of := checkerOf(p.typeName, new(found))
	leaves := func(text string) (out []leaf) {
		r := &literal{s: text}
		r.each = func(c *checker, raw string) error {
			text, err := unquote(raw)
			if err != nil {
				text = raw
			}
			out = append(out, leaf{c.typeName, text})
			return nil
		}
		if r.value(of) != nil {
			return nil
		}
		return out
	}
	from, stored := []leaf{{of.typeName, text}}, leaves(p.literal)
	if len(of.parts) > 0 {
		from = leaves(text)
	}
	if len(from) != len(stored) {
		return kept, nil
	}
	for i, g := range from {
		if g.text == stored[i].text {
			continue
		}
		one, err := c.against(g.typeName, g.text, stored[i].text)
		if err != nil {
			return sent{}, err
		}
		kept.add(one)
	}
	return kept, nil
}

// add tells of a value what one within it tells.
func (s *sent) add(one sent) {
	s.cut = s.cut || one.cut
	if s.lost == "" {
		s.lost = one.lost
	}
}

// against refuses a text that the type it is given in this Variant, Dynamic, or JSON stores as another value, and tells
// one of which the type keeps less.
func (c *checker) against(typeName, text, stored string) (kept sent, err error) {
	as := func(why string) string {
		return fmt.Sprintf("%s is %s in this %s, %s: ClickHouse would store %s", engine.Clip(text), article(typeName), family(c.typeName), why, engine.Clip(stored))
	}
	switch f := family(typeName); {
	case f == "Date" || f == "Date32" || f == "DateTime" || f == "DateTime64":
		given, err := written(text)
		if err != nil {
			return sent{}, err
		}
		stored, err := written(stored)
		if err != nil {
			return sent{}, err
		}
		if f == "Date" || f == "Date32" {
			if given.zoned || !given.day.Equal(stored.day) {
				return sent{}, errors.New(as("which holds another day"))
			}
			if given.fine || !given.at.Equal(given.day) {
				kept.cut, kept.lost = true, as("which keeps no time of day")
			}
			return kept, nil
		}
		at := stored.at
		if given.zoned {
			zone := c.zone
			if params := args(typeName); len(params) > 0 && strings.HasPrefix(params[len(params)-1], "'") {
				zone = location(params[len(params)-1])
			}
			if zone == nil {
				return sent{}, fmt.Errorf("%s names a zone, and the one ClickHouse stores it in is not known here: write the time without it", engine.Clip(text))
			}
			at = time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), at.Nanosecond(), zone).UTC()
		}
		switch lost := given.at.Sub(at); {
		case lost < 0 || lost >= time.Second:
			return sent{}, errors.New(as("which holds another time"))
		case lost > 0 || given.fine:
			kept.cut, kept.lost = true, as("which keeps fewer digits of a second")
		}
	case strings.Contains(f, "Float"):
		digits, point, ok := engine.NumberParts(text)
		if stored, at, read := engine.NumberParts(stored); ok && (!read || digits != stored || point != at) {
			if !read || stored == "" {
				return sent{}, errors.New(as("which holds no number of that size"))
			}
			kept.cut = true
		}
	case strings.HasPrefix(f, "Decimal"):
		digits, point, ok := engine.NumberParts(text)
		if stored, at, _ := engine.NumberParts(stored); ok && (digits != stored || point != at) {
			kept.cut, kept.lost = true, as("which keeps fewer decimals")
		}
	case f == "Time" || f == "Time64":
		return checkerOf(typeName, new(found)).check(text, true)
	}
	return kept, nil
}

// documents compares a JSON with what ClickHouse stores for it, by its paths, which a name with a point in it is two of.
// The type keeps no NULL and no empty object, and not the paths it is declared to skip.
func (c *checker) documents(given, stored string) (kept sent, err error) {
	from, to := paths(given), paths(stored)
	for _, path := range slices.Sorted(maps.Keys(from)) {
		was, now := from[path], to[path]
		if now.text == "" || was == now {
			continue
		}
		var typeName string
		switch {
		case was.number && !now.number:
			// The type keeps a number's text in a String.
			if was.text == now.text {
				continue
			}
			typeName = "Decimal"
		case now.number:
			if typeName = "Float64"; !sameFloat(was.text, now.text) {
				typeName = "Decimal"
			}
			if _, past := engine.Float(was.text, 64); past {
				return sent{}, fmt.Errorf("%s, in %s, is past the largest number ClickHouse holds there", engine.Clip(was.text), path)
			}
		case len(now.text) == len(time.DateOnly):
			typeName = "Date"
		default:
			typeName = "DateTime64"
		}
		one, err := c.against(typeName, was.text, now.text)
		if err != nil {
			return sent{}, err
		}
		kept.add(one)
	}
	return kept, nil
}

// sameFloat reports two numbers that a Float64 or a Float32 holds as one.
func sameFloat(a, b string) bool {
	x, _ := strconv.ParseFloat(a, 64)
	y, _ := strconv.ParseFloat(b, 64)
	return x == y || float32(x) == float32(y)
}

// scalar is a text or a number in a JSON.
type scalar struct {
	text   string
	number bool
}

// paths are a JSON's texts and numbers by their paths, none for one that is no JSON.
func paths(document string) map[string]scalar {
	d := json.NewDecoder(strings.NewReader(document))
	d.UseNumber()
	var value any
	if d.Decode(&value) != nil {
		return nil
	}
	out := map[string]scalar{}
	var walk func(path string, value any)
	walk = func(path string, value any) {
		switch v := value.(type) {
		case string:
			out[path] = scalar{text: v}
		case json.Number:
			out[path] = scalar{text: v.String(), number: true}
		case []any:
			for i, item := range v {
				walk(path+"["+strconv.Itoa(i)+"]", item)
			}
		case map[string]any:
			for name, item := range v {
				walk(strings.TrimPrefix(path+"."+name, "."), item)
			}
		}
	}
	walk("", value)
	return out
}

// bfloat refuses a number a BFloat16 holds only as infinity, and tells one it stores with other digits: it is a Float32
// without the last 16 bits.
func (c *checker) bfloat(text string, _ bool) (sent, error) {
	kept := sent{text: text}
	rounded, past := engine.Float(text, 32)
	if past {
		return sent{}, fmt.Errorf("%s is past the largest number %s holds", engine.Clip(text), article(c.typeName))
	}
	f, err := strconv.ParseFloat(text, 32)
	kept.cut = rounded || err == nil && math.Float32bits(float32(f))<<16 != 0 && !math.IsNaN(f)
	return kept, nil
}
