package trino

import (
	"math"
	"slices"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestTypeOf(t *testing.T) {
	tests := map[string]struct {
		name   string
		base   string
		params []string
		args   []string
		names  []string
	}{
		"a scalar":                    {name: "integer", base: "integer"},
		"the driver's upper case":     {name: "BIGINT", base: "bigint"},
		"a length":                    {name: "varchar(20)", base: "varchar", params: []string{"20"}},
		"a precision and a scale":     {name: "decimal(10, 2)", base: "decimal", params: []string{"10", "2"}},
		"a precision before the zone": {name: "timestamp(6) with time zone", base: "timestamp with time zone", params: []string{"6"}},
		"an interval":                 {name: "INTERVAL DAY(1) TO SECOND(6)", base: "interval day(1) to second(6)"},
		"an array":                    {name: "array(timestamp(6))", base: "array", args: []string{"timestamp"}},
		"a map":                       {name: "MAP(VARCHAR(2), ARRAY(DATE))", base: "map", args: []string{"varchar", "array"}},
		"a row as the catalog writes it": {
			name: `row("x" integer, "a ""b""" varchar)`, base: "row", args: []string{"integer", "varchar"}, names: []string{"x", `a "b"`},
		},
		"a row as the driver writes it": {
			name: "ROW(id INTEGER, at TIMESTAMP(6) WITH TIME ZONE)", base: "row", args: []string{"integer", "timestamp with time zone"}, names: []string{"id", "at"},
		},
		"a row of fields without names": {
			name: "ROW(INTEGER, VARCHAR(1), TIMESTAMP(6) WITH TIME ZONE, INTERVAL DAY TO SECOND)", base: "row",
			args: []string{"integer", "varchar", "timestamp with time zone", "interval day to second"}, names: []string{"", "", "", ""},
		},
		"a field named as a type": {name: "row(date date)", base: "row", args: []string{"date"}, names: []string{"date"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := typeOf(tt.name)
			var args []string
			for _, a := range got.args {
				args = append(args, a.base)
			}
			if got.base != tt.base || !slices.Equal(got.params, tt.params) || !slices.Equal(args, tt.args) || !slices.Equal(got.names, tt.names) {
				t.Errorf("typeOf(%q) = %s %v of %v named %v", tt.name, got.base, got.params, args, got.names)
			}
		})
	}
}

func TestCategoryOf(t *testing.T) {
	tests := map[string]struct {
		name string
		want dbselectv1.TypeCategory
	}{
		"a number":             {name: "decimal(10,2)", want: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
		"text":                 {name: "varchar", want: dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT},
		"a timestamp":          {name: "timestamp(3) with time zone", want: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
		"a row, shown as JSON": {name: "row(x integer)", want: dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
		"an array":             {name: "array(varchar)", want: dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
		"bytes":                {name: "varbinary", want: dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY},
		"a sketch":             {name: "HyperLogLog", want: dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY},
		"an interval":          {name: "interval day to second", want: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := categoryOf(tt.name); got != tt.want {
				t.Errorf("categoryOf(%q) = %s, want %s", tt.name, got, tt.want)
			}
		})
	}
}

func TestFloat(t *testing.T) {
	tests := map[string]struct {
		v    float64
		bits int
		want string
	}{
		"a fraction":             {v: 1.5, bits: 64, want: "1.5"},
		"a whole number":         {v: 100, bits: 64, want: "100.0"},
		"below ten million":      {v: 9999999, bits: 64, want: "9999999.0"},
		"ten million":            {v: 1e7, bits: 64, want: "1.0E7"},
		"large":                  {v: 1.23456789123e18, bits: 64, want: "1.23456789123E18"},
		"a thousandth":           {v: 0.001, bits: 64, want: "0.001"},
		"below a thousandth":     {v: 0.0009, bits: 64, want: "9.0E-4"},
		"small":                  {v: 1.5e-5, bits: 64, want: "1.5E-5"},
		"negative":               {v: -2.25, bits: 64, want: "-2.25"},
		"zero":                   {v: 0, bits: 64, want: "0.0"},
		"negative zero":          {v: math.Copysign(0, -1), bits: 64, want: "-0.0"},
		"not a number":           {v: math.NaN(), bits: 64, want: "NaN"},
		"infinity":               {v: math.Inf(1), bits: 64, want: "Infinity"},
		"negative infinity":      {v: math.Inf(-1), bits: 64, want: "-Infinity"},
		"a real's fewest digits": {v: float64(float32(0.1)), bits: 32, want: "0.1"},
		"a double's":             {v: float64(float32(0.1)), bits: 64, want: "0.10000000149011612"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := float(tt.v, tt.bits); got != tt.want {
				t.Errorf("float(%v, %d) = %q, want %q", tt.v, tt.bits, got, tt.want)
			}
		})
	}
}

func TestMoment(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	at := func(nanos int, loc *time.Location) time.Time {
		return time.Date(2024, 1, 15, 10, 30, 0, nanos, loc)
	}
	tests := map[string]struct {
		v    time.Time
		typ  string
		want string
	}{
		"a date":                           {v: at(0, time.UTC), typ: "date", want: "2024-01-15"},
		"a time of its type's digits":      {v: at(120000000, time.UTC), typ: "time(2)", want: "10:30:00.12"},
		"a time of no digits":              {v: at(0, time.UTC), typ: "time(0)", want: "10:30:00"},
		"a time with its offset":           {v: at(123456000, time.FixedZone("", 19800)), typ: "time(6) with time zone", want: "10:30:00.123456+05:30"},
		"a timestamp":                      {v: at(123000000, time.UTC), typ: "timestamp(3)", want: "2024-01-15 10:30:00.123"},
		"a timestamp's default digits":     {v: at(0, time.UTC), typ: "timestamp", want: "2024-01-15 10:30:00.000"},
		"a timestamp past nanoseconds":     {v: at(123456789, time.UTC), typ: "timestamp(12)", want: "2024-01-15 10:30:00.123456789"},
		"a timestamp in a region":          {v: at(0, newYork), typ: "timestamp(0) with time zone", want: "2024-01-15 10:30:00 America/New_York"},
		"a timestamp in UTC":               {v: at(500000000, time.UTC), typ: "timestamp(1) with time zone", want: "2024-01-15 10:30:00.5 UTC"},
		"a timestamp at an offset":         {v: at(0, time.FixedZone("", -1800)), typ: "timestamp(0) with time zone", want: "2024-01-15 10:30:00 -00:30"},
		"a timestamp at an offset of zero": {v: at(0, time.FixedZone("", 0)), typ: "timestamp(0) with time zone", want: "2024-01-15 10:30:00 UTC"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := moment(tt.v, typeOf(tt.typ)); got != tt.want {
				t.Errorf("moment(%s) = %q, want %q", tt.typ, got, tt.want)
			}
		})
	}
}

func TestText(t *testing.T) {
	tests := map[string]struct {
		v    any
		typ  string
		want string
	}{
		"a boolean":                {v: true, typ: "boolean", want: "true"},
		"an integer":               {v: int64(-7), typ: "bigint", want: "-7"},
		"a decimal":                {v: "12.340", typ: "decimal(5,3)", want: "12.340"},
		"an array":                 {v: []any{int64(1), nil, int64(3)}, typ: "array(integer)", want: "[1,null,3]"},
		"an array of text":         {v: []any{"a\"b", "<c>"}, typ: "array(varchar)", want: `["a\"b","<c>"]`},
		"an array of decimals":     {v: []any{"1.50"}, typ: "array(decimal(3,2))", want: "[1.50]"},
		"an array of doubles":      {v: []any{1.5, math.NaN()}, typ: "array(double)", want: `[1.5,"NaN"]`},
		"an array of bytes":        {v: []any{[]byte{0, 255}}, typ: "array(varbinary)", want: `["\\x00ff"]`},
		"an array of JSON":         {v: []any{`{"a":1}`}, typ: "array(json)", want: `[{"a":1}]`},
		"a map, its keys in order": {v: map[string]any{"b": int64(2), "a": int64(1)}, typ: "map(varchar, integer)", want: `{"a":1,"b":2}`},
		"an array of timestamps": {
			v: []any{time.Date(2024, 1, 15, 10, 30, 0, 123456000, time.UTC)}, typ: "array(timestamp(6))", want: `["2024-01-15 10:30:00.123456"]`,
		},
		"a map of arrays of dates": {
			v: map[string]any{"1": []any{time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)}}, typ: "map(integer, array(date))", want: `{"1":["2024-01-01"]}`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := text(tt.v, typeOf(tt.typ)); got != tt.want {
				t.Errorf("text(%v) = %s, want %s", tt.v, got, tt.want)
			}
		})
	}
}
