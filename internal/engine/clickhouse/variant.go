package clickhouse

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/MicahParks/dbselect/internal/engine"
)

// picked is the type ClickHouse gives a text in a Variant or a Dynamic, and the text of the value it stores.
type picked struct {
	typeName, text string
}

// learn asks the server what it stores for texts in a Variant or a Dynamic, which has each be of the first of its types
// that reads it: a 30 February is a Date in March. The format function reads a text as an INSERT does.
func (c *checker) learn(ctx context.Context, conn *sql.Conn, texts []string) error {
	clear(c.picks)
	if c.picks == nil || len(texts) == 0 {
		return nil
	}
	typeOf := "variantType"
	if family(c.typeName) == "Dynamic" {
		typeOf = "dynamicType"
	}
	rows := make([]string, len(texts))
	for i, text := range texts {
		rows[i] = "(" + strconv.Itoa(i) + "," + quoteValue(text) + ")"
	}
	ctx = context.WithValue(ctx, settingsKey{}, clickhouse.Settings{"allow_suspicious_variant_types": 1})
	got, err := conn.QueryContext(ctx, "SELECT n, toString("+typeOf+"(v)), toString(v) FROM format(Values, ?, ?)", "n UInt32, v "+c.typeName, strings.Join(rows, ","))
	if err != nil {
		return err
	}
	defer got.Close()
	for got.Next() {
		var n uint32
		var p picked
		var text sql.NullString
		if err := got.Scan(&n, &p.typeName, &text); err != nil {
			return err
		}
		p.text = text.String
		c.picks[texts[n]] = p
	}
	return got.Err()
}

// pick refuses a text that learn found stored as another value, and tells one of which the type it is given keeps less.
func (c *checker) pick(text string, _ bool) (sent, error) {
	kept := sent{text: text}
	p, ok := c.picks[text]
	if !ok {
		return kept, nil
	}
	as := func(why string) string {
		return fmt.Sprintf("%s is %s in this %s, %s: ClickHouse would store %s", engine.Clip(text), article(p.typeName), family(c.typeName), why, engine.Clip(p.text))
	}
	switch f := family(p.typeName); {
	case f == "Date" || f == "Date32" || f == "DateTime" || f == "DateTime64":
		given, err := written(text)
		if err != nil {
			return sent{}, err
		}
		stored, err := written(p.text)
		if err != nil {
			return sent{}, err
		}
		if f == "Date" || f == "Date32" {
			if given.zoned || !given.day.Equal(stored.day) {
				return sent{}, fmt.Errorf("%s", as("which holds another day"))
			}
			if given.fine || !given.at.Equal(given.day) {
				kept.cut, kept.lost = true, as("which keeps no time of day")
			}
			return kept, nil
		}
		at := stored.at
		if given.zoned {
			zone := c.zone
			if params := args(p.typeName); len(params) > 0 && strings.HasPrefix(params[len(params)-1], "'") {
				zone = location(params[len(params)-1])
			}
			if zone == nil {
				return sent{}, fmt.Errorf("%s names a zone, and the one ClickHouse stores it in is not known here: write the time without it", engine.Clip(text))
			}
			at = time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), at.Nanosecond(), zone).UTC()
		}
		switch lost := given.at.Sub(at); {
		case lost < 0 || lost >= time.Second:
			return sent{}, fmt.Errorf("%s", as("which holds another time"))
		case lost > 0 || given.fine:
			kept.cut, kept.lost = true, as("which keeps fewer digits of a second")
		}
	case strings.HasPrefix(f, "Decimal") || strings.Contains(f, "Float"):
		digits, point, ok := engine.NumberParts(text)
		if stored, at, _ := engine.NumberParts(p.text); ok && (digits != stored || point != at) {
			kept.cut = true
			if !strings.Contains(f, "Float") {
				kept.lost = as("which keeps fewer decimals")
			}
		}
	case f == "Time" || f == "Time64":
		return checkerOf(p.typeName, new([]*dated)).check(text, true)
	}
	return kept, nil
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
