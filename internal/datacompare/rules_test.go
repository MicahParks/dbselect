package datacompare

import (
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

func TestAlike(t *testing.T) {
	number := engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale}
	double := engine.DataType{Kind: engine.KindFloat, Bits: 64}
	text := engine.DataType{Kind: engine.KindText}
	stamp := engine.DataType{Kind: engine.KindTimestamp, Fraction: 6}
	zoned := engine.DataType{Kind: engine.KindInstant, Fraction: 6, Zoned: true}
	clock := engine.DataType{Kind: engine.KindTime, Fraction: 3}
	bytes := engine.DataType{Kind: engine.KindBytes}
	file := engine.DataType{Kind: engine.KindWritten}
	stored := engine.DataType{Kind: engine.KindOwn, Own: "integer"}
	cent, zero, second := Rule{Numbers: new(0.01)}, Rule{Numbers: new(0.0)}, Rule{Dates: new(time.Second)}
	for name, tt := range map[string]struct {
		from, to engine.DataType
		rule     Rule
		src, dst string
		want     bool
	}{
		"no rule":                 {number, number, Rule{}, "1.00", "1.01", false},
		"at the distance":         {number, number, cent, "1.00", "1.01", true},
		"past it by a digit":      {number, number, cent, "1.00", "1.0100000000000000001", false},
		"digits a float has not":  {number, number, Rule{Numbers: new(0.5)}, "9007199254740993", "9007199254740992", false},
		"a float's own error":     {double, double, Rule{Numbers: new(0.1)}, "0.30000000000000004", "0.2", true},
		"no number":               {double, double, cent, "NaN", "1", false},
		"a file's number":         {file, number, cent, "1.005", "1", true},
		"numbers in text":         {text, text, zero, "1.50", "1.5", true},
		"text that is none":       {text, text, zero, "1.50 kg", "1.5", false},
		"a second apart":          {stamp, stamp, second, "2026-01-31 10:00:00.5", "2026-01-31 10:00:01.5", true},
		"past a second":           {stamp, stamp, second, "2026-01-31 10:00:00.5", "2026-01-31 10:00:01.500001", false},
		"another offset":          {zoned, zoned, second, "2026-01-31 10:00:00+02:00", "2026-01-31 08:00:00+00:00", true},
		"times":                   {clock, clock, second, "23:59:59", "23:59:59.9", true},
		"below zero":              {clock, clock, second, "-00:00:00.5", "00:00:00.5", true},
		"centuries apart":         {stamp, stamp, second, "0001-01-01 00:00:00", "9999-01-01 00:00:00", false},
		"case":                    {text, text, Rule{IgnoreCase: true}, "Éa", "éA", true},
		"space":                   {text, text, Rule{TrimSpace: true}, " a\t", "a", true},
		"case, not space":         {text, text, Rule{IgnoreCase: true}, "A ", "a", false},
		"stored numbers":          {stored, stored, cent, "i1", "r1.01", true},
		"stored text":             {stored, stored, Rule{IgnoreCase: true}, "tA", "ta", true},
		"stored bytes":            {stored, stored, Rule{IgnoreCase: true}, "bA", "ba", false},
		"stored classes":          {stored, stored, Rule{IgnoreCase: true}, "tr", "rr", false},
		"bytes are never as text": {bytes, bytes, Rule{IgnoreCase: true}, "A", "a", false},
	} {
		t.Run(name, func(t *testing.T) {
			tagged := tt.to.Kind == engine.KindOwn
			c := Column{Source: &engine.DataColumn{Type: tt.from, Tagged: tagged}, Target: &engine.DataColumn{Type: tt.to, Tagged: tagged}, pair: pairOf(tt.from, tt.to)}
			var a, b []byte
			if same, _ := c.pair.same([]byte(tt.src), []byte(tt.dst), &a, &b); same {
				t.Skip("they are the same with no rule")
			}
			if got := c.alike(tt.rule, []byte(tt.src), []byte(tt.dst), &a, &b); got != tt.want {
				t.Errorf("%s and %s are alike: %v", tt.src, tt.dst, got)
			}
			if c.alike(tt.rule, nil, []byte(tt.dst), &a, &b) || c.alike(tt.rule, []byte(tt.src), nil, &a, &b) {
				t.Error("no value is like one")
			}
		})
	}
	for name, r := range map[string]Rule{"below zero": {Numbers: new(-1.0)}, "a date below zero": {Dates: new(-time.Second)}} {
		if r.check() == nil {
			t.Errorf("%s is let through", name)
		}
	}
}
