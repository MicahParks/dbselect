package datacompare

import (
	"bytes"
	"math"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

// check refuses a rule no two values can be compared by.
func (r Rule) check() error {
	if n := r.Numbers; n != nil && (math.IsNaN(*n) || math.IsInf(*n, 0) || *n < 0) || r.Dates != nil && *r.Dates < 0 {
		return specError("%s: a distance is a number from zero up", r.Target)
	}
	return nil
}

// some reports a rule that says anything.
func (r Rule) some() bool {
	return r.Numbers != nil || r.Dates != nil || r.IgnoreCase || r.TrimSpace
}

// keepKeys has the key's columns compared as they are written, since both sides are read in its order.
func (t *Table) keepKeys() {
	for i := range t.rules {
		if slices.Contains(t.keys, i) {
			t.rules[i] = Rule{}
		}
	}
}

// alike reports two values that differ as the pair keeps them and are the same by its rule. a and b are scratch.
func (c *Column) alike(r Rule, src, dst []byte, a, b *[]byte) bool {
	p := &c.pair
	if !r.some() || p.nothing(src) || p.null(dst) {
		return false
	}
	var ok bool
	if *a, _, ok = p.source.convert((*a)[:0], src); !ok {
		return false
	}
	if *b, _, ok = p.target.convert((*b)[:0], dst); !ok {
		return false
	}
	x, y := *a, *b
	float := p.source.from.Kind == engine.KindFloat || p.target.to.Kind == engine.KindFloat
	text := p.source.to.Kind == engine.KindText
	if c.Source.Tagged && c.Target.Tagged {
		// SQLite's own, whose class is told by the first letter.
		if len(x) == 0 || len(y) == 0 || x[0] == 'b' || y[0] == 'b' {
			return false
		}
		float, text = x[0] == 'r' || y[0] == 'r', x[0] == 't' && y[0] == 't'
		x, y = x[1:], y[1:]
	}
	if r.Numbers != nil {
		if near, numbers := numbersWithin(x, y, *r.Numbers, float); numbers {
			return near
		}
	}
	if r.Dates != nil {
		if near, moments := momentsWithin(x, y, *r.Dates); moments {
			return near
		}
	}
	if !text {
		return false
	}
	if r.TrimSpace {
		x, y = bytes.TrimSpace(x), bytes.TrimSpace(y)
	}
	if r.IgnoreCase {
		x, y = bytes.ToLower(x), bytes.ToLower(y)
	}
	return bytes.Equal(x, y)
}

// numbersWithin reports two numbers no farther apart than a distance, by every digit they have. A float is allowed its
// own error at the distance itself: 0.1 apart is 0.30000000000000004 less 0.2 too.
func numbersWithin(a, b []byte, distance float64, float bool) (near, numbers bool) {
	x, _, okX := appendNumber(nil, a, engine.AnyScale)
	y, _, okY := appendNumber(nil, b, engine.AnyScale)
	if !okX || !okY {
		return false, false
	}
	if float && distance > 0 {
		m, errM := strconv.ParseFloat(string(x), 64)
		n, errN := strconv.ParseFloat(string(y), 64)
		if errM == nil && errN == nil {
			return math.Abs(m-n) <= distance+max(math.Abs(m), math.Abs(n))*1e-15, true
		}
	}
	m, okM := new(big.Rat).SetString(string(x))
	n, okN := new(big.Rat).SetString(string(y))
	most, okD := new(big.Rat).SetString(strconv.FormatFloat(distance, 'g', -1, 64))
	if !okM || !okN || !okD {
		return false, false
	}
	return m.Abs(m.Sub(m, n)).Cmp(most) <= 0, true
}

// momentsWithin reports two dates, or two times of a day, no farther apart than a distance.
func momentsWithin(a, b []byte, distance time.Duration) (near, moments bool) {
	x, offsetX, okX := parseMoment(a)
	y, offsetY, okY := parseMoment(b)
	if okX && okY {
		// Sub stops at the longest duration there is, 292 years, which no distance in seconds is meant to reach.
		apart := x.Add(-time.Duration(offsetX) * time.Second).Sub(y.Add(-time.Duration(offsetY) * time.Second))
		return max(apart, -apart) <= distance && apart != math.MinInt64, true
	}
	m, okM := span(a)
	n, okN := span(b)
	if !okM || !okN {
		return false, false
	}
	return max(m-n, n-m) <= distance, true
}

// span is a time as the time converter writes one: 15:04:05.999, and past a day or below zero as MySQL has them.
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
