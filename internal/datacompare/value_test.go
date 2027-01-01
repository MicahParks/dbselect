package datacompare

import (
	"bytes"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
)

func TestSame(t *testing.T) {
	number := engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale}
	cents := engine.DataType{Kind: engine.KindNumber, Scale: 2}
	loose := engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale, Bits: 64}
	double := engine.DataType{Kind: engine.KindFloat, Bits: 64}
	single := engine.DataType{Kind: engine.KindFloat, Bits: 32}
	boolean := engine.DataType{Kind: engine.KindBool}
	text := engine.DataType{Kind: engine.KindText}
	char := engine.DataType{Kind: engine.KindText, Padded: true}
	varchar2 := engine.DataType{Kind: engine.KindText, EmptyNull: true}
	raw := engine.DataType{Kind: engine.KindBytes, Length: 16}
	binary := engine.DataType{Kind: engine.KindBytes, Length: 4, Padded: true}
	id := engine.DataType{Kind: engine.KindUUID}
	doc := engine.DataType{Kind: engine.KindJSON}
	date := engine.DataType{Kind: engine.KindDate}
	stamp := engine.DataType{Kind: engine.KindTimestamp, Fraction: 6}
	second := engine.DataType{Kind: engine.KindTimestamp}
	datetime := engine.DataType{Kind: engine.KindTimestamp, Fraction: engine.FractionDatetime}
	minute := engine.DataType{Kind: engine.KindTimestamp, Fraction: engine.FractionMinute}
	instant := engine.DataType{Kind: engine.KindInstant, Fraction: 6}
	zoned := engine.DataType{Kind: engine.KindInstant, Fraction: 7, Zoned: true}
	clock := engine.DataType{Kind: engine.KindTime, Fraction: 3}
	ticks := engine.DataType{Kind: engine.KindTime, Fraction: 7}
	precise := engine.DataType{Kind: engine.KindTimestamp, Fraction: 7}

	file := engine.DataType{Kind: engine.KindWritten}

	tests := map[string]struct {
		from, to engine.DataType
		src, dst string
		same     bool
		rounded  bool
		written  string
	}{
		"a number's zeros say nothing":               {from: number, to: number, src: "1.50", dst: "1.5", same: true, written: "1.50"},
		"a number's zeros in a column of cents":      {from: number, to: cents, src: "1.500", dst: "1.5", same: true, written: "1.5"},
		"a float's negative zero":                    {from: double, to: double, src: "-0", dst: "0", same: true, written: "-0"},
		"a number with an exponent":                  {from: number, to: number, src: "1.5E+3", dst: "1500", same: true, written: "1500"},
		"a number with a negative exponent":          {from: number, to: number, src: "15e-4", dst: ".0015", same: true, written: "0.0015"},
		"negative zero":                              {from: number, to: number, src: "-0.00", dst: "0", same: true, written: "0"},
		"a number rounds half away from zero":        {from: number, to: cents, src: "-1.235", dst: "-1.24", same: true, rounded: true, written: "-1.24"},
		"a number that rounds to a new digit":        {from: number, to: cents, src: "99.999", dst: "100.00", same: true, rounded: true, written: "100"},
		"a number not as it rounds":                  {from: number, to: cents, src: "1.234", dst: "1.24", rounded: true, written: "1.23"},
		"a number of 30 digits":                      {from: number, to: number, src: "123456789012345678901234567890", dst: "123456789012345678901234567891", written: "123456789012345678901234567890"},
		"a number as a loose column's float":         {from: number, to: loose, src: "0.12345678901234567890", dst: "0.12345678901234568", same: true, rounded: true, written: "0.12345678901234568"},
		"a float of 32 bits in 64, its digits":       {from: single, to: double, src: "0.10000000149011612", dst: "0.1", same: true, written: "0.1"},
		"a float of 32 bits in 64, its value":        {from: single, to: double, src: "0.1", dst: "0.10000000149011612", same: true, written: "0.1"},
		"a float of 32 bits in 64, another":          {from: single, to: double, src: "0.1", dst: "0.100000001", written: "0.1"},
		"a loose column's float as a number":         {from: loose, to: number, src: "0.10000000000000001", dst: "0.1", same: true, written: "0.1"},
		"an instant for a column that keeps offsets": {from: instant, to: zoned, src: "2026-01-31 10:00:00+00", dst: "2026-01-31 12:00:00 +02:00", same: true, written: "2026-01-31 10:00:00 +00:00"},
		"a number as a boolean":                      {from: number, to: boolean, src: "0", dst: "f", same: true, written: "false"},
		"a number over one as a boolean":             {from: number, to: boolean, src: "2", dst: "t", same: true, rounded: true, written: "true"},
		"a boolean as a number":                      {from: boolean, to: number, src: "t", dst: "1", same: true, written: "1"},
		"a number as a float":                        {from: number, to: double, src: "0.1000", dst: "0.1", same: true, written: "0.1"},
		"a double as a single":                       {from: double, to: single, src: "0.1", dst: "0.10000000149011612", same: true, rounded: true, written: "0.1"},
		"a single read as a double":                  {from: single, to: single, src: "0.10000000149011612", dst: "0.1", same: true, written: "0.1"},
		"text":                                       {from: text, to: text, src: "a", dst: "A", written: "a"},
		"padded text":                                {from: char, to: text, src: "ab   ", dst: "ab", same: true, written: "ab"},
		"text's own trailing space":                  {from: text, to: text, src: "ab ", dst: "ab", written: "ab "},
		"empty text in Oracle":                       {from: text, to: varchar2, src: "", dst: "\x00NULL", same: true, written: "\x00NULL"},
		"NULL where Oracle's side is the source":     {from: varchar2, to: text, src: "\x00NULL", dst: "", same: true, written: "\x00NULL"},
		"NULL and empty text":                        {from: text, to: text, src: "\x00NULL", dst: "", written: "\x00NULL"},
		"bytes a column fills with zeros":            {from: raw, to: binary, src: "\x01\x02", dst: "\x01\x02\x00\x00", same: true, written: "\x01\x02"},
		"bytes keep their zeros elsewhere":           {from: binary, to: raw, src: "\x01\x02\x00\x00", dst: "\x01\x02", written: "\x01\x02\x00\x00"},
		"a UUID in another case":                     {from: id, to: id, src: "6F9619FF-8B86-D011-B42D-00C04FC964FF", dst: "6f9619ff-8b86-d011-b42d-00c04fc964ff", same: true, written: "6f9619ff-8b86-d011-b42d-00c04fc964ff"},
		"a UUID as 16 bytes":                         {from: id, to: raw, src: "6f9619ff-8b86-d011-b42d-00c04fc964ff", dst: "\x6f\x96\x19\xff\x8b\x86\xd0\x11\xb4\x2d\x00\xc0\x4f\xc9\x64\xff", same: true, written: "\x6f\x96\x19\xff\x8b\x86\xd0\x11\xb4\x2d\x00\xc0\x4f\xc9\x64\xff"},
		"16 bytes as a UUID":                         {from: raw, to: id, src: "\x6f\x96\x19\xff\x8b\x86\xd0\x11\xb4\x2d\x00\xc0\x4f\xc9\x64\xff", dst: "6f9619ff-8b86-d011-b42d-00c04fc964ff", same: true, written: "6f9619ff-8b86-d011-b42d-00c04fc964ff"},
		"JSON in another order":                      {from: doc, to: doc, src: `{"b": 1.0, "a": [1e2]}`, dst: `{"a":[100],"b":1}`, same: true, written: `{"b": 1.0, "a": [1e2]}`},
		"JSON kept as text":                          {from: doc, to: text, src: `{"a": 1}`, dst: `{"a":2}`, written: `{"a": 1}`},
		"a date as a timestamp":                      {from: date, to: stamp, src: "2026-01-31", dst: "2026-01-31 00:00:00", same: true, written: "2026-01-31 00:00:00"},
		"a timestamp as a date":                      {from: stamp, to: date, src: "2026-01-31 10:00:00", dst: "2026-01-31", same: true, rounded: true, written: "2026-01-31"},
		"a timestamp's T and zeros":                  {from: stamp, to: stamp, src: "2026-01-31T10:00:00.500", dst: "2026-01-31 10:00:00.5", same: true, written: "2026-01-31 10:00:00.5"},
		"a timestamp rounds into the next year":      {from: stamp, to: second, src: "2026-12-31 23:59:59.5", dst: "2027-01-01 00:00:00", same: true, rounded: true, written: "2027-01-01 00:00:00"},
		"a timestamp as SQL Server's datetime":       {from: stamp, to: datetime, src: "2026-01-31 10:00:00.005", dst: "2026-01-31 10:00:00.007", same: true, rounded: true, written: "2026-01-31 10:00:00.007"},
		"a datetime is itself":                       {from: datetime, to: datetime, src: "2026-01-31 10:00:00.997", dst: "2026-01-31 10:00:00.997", same: true, written: "2026-01-31 10:00:00.997"},
		"a timestamp as a smalldatetime":             {from: stamp, to: minute, src: "2026-01-31 10:00:30", dst: "2026-01-31 10:01:00", same: true, rounded: true, written: "2026-01-31 10:01:00"},
		"an instant in two zones":                    {from: zoned, to: instant, src: "2026-01-31 12:00:00 +02:00", dst: "2026-01-31 10:00:00+00", same: true, written: "2026-01-31 10:00:00"},
		"two zoned columns tell their offsets":       {from: zoned, to: zoned, src: "2026-01-31 12:00:00 +02:00", dst: "2026-01-31 10:00:00 +00:00", written: "2026-01-31 12:00:00 +02:00"},
		"a time":                                     {from: ticks, to: clock, src: "10:00:00.1234", dst: "10:00:00.123", same: true, rounded: true, written: "10:00:00.123"},
		"the end of a day is not its start":          {from: clock, to: clock, src: "24:00:00", dst: "00:00:00", written: "24:00:00"},
		"a span longer than a day":                   {from: clock, to: clock, src: "24:45:00.000", dst: "24:45:00", same: true, written: "24:45:00"},
		"a span of three digits, below zero":         {from: clock, to: clock, src: "-838:59:59", dst: "838:59:59", written: "-838:59:59"},
		"a time that would round to the next day":    {from: ticks, to: clock, src: "23:59:59.9999999", dst: "23:59:59.999", same: true, rounded: true, written: "23:59:59.999"},
		"the end of time":                            {from: precise, to: stamp, src: "9999-12-31 23:59:59.9999999", dst: "9999-12-31 23:59:59.999999", same: true, rounded: true, written: "9999-12-31 23:59:59.999999"},
		"the end of time as a datetime":              {from: precise, to: datetime, src: "9999-12-31 23:59:59.9999999", dst: "9999-12-31 23:59:59.997", same: true, rounded: true, written: "9999-12-31 23:59:59.997"},
		"a day's end in a timestamp":                 {from: stamp, to: stamp, src: "2026-01-31 24:00:00", dst: "2026-02-01 00:00:00", same: true, written: "2026-02-01 00:00:00"},
		"JSON with more after it":                    {from: doc, to: doc, src: `{"a":1}`, dst: `{"a":1}}`, written: `{"a":1}`},
		"a date no calendar has is left as written":  {from: date, to: date, src: "0000-00-00", dst: "2026-01-31", written: "0000-00-00"},
		"a file's number":                            {from: file, to: cents, src: " 1.50", dst: "1.5", same: true, written: "1.5"},
		"a file's number, more than a column keeps":  {from: file, to: cents, src: "1.005", dst: "1.01", same: true, rounded: true, written: "1.01"},
		"a file's float":                             {from: file, to: double, src: "1e3", dst: "1000", same: true, written: "1000"},
		"a file's text is as it stands":              {from: file, to: text, src: "1.50", dst: "1.5", written: "1.50"},
		"a file's empty text in Oracle":              {from: file, to: varchar2, src: "", dst: "\x00NULL", same: true, written: "\x00NULL"},
		"a file's boolean":                           {from: file, to: boolean, src: "Yes", dst: "t", same: true, written: "true"},
		"a file's bytes":                             {from: file, to: raw, src: `\x00ff`, dst: "\x00\xff", same: true, written: "\x00\xff"},
		"a file's empty bytes in Oracle":             {from: file, to: engine.DataType{Kind: engine.KindBytes, EmptyNull: true}, src: `\x`, dst: "\x00NULL", same: true, written: "\x00NULL"},
		"a file's UUID for 16 bytes":                 {from: file, to: engine.DataType{Kind: engine.KindBytes, Length: 16}, src: "00000000-0000-0000-0000-0000000000ff", dst: strings.Repeat("\x00", 15) + "\xff", same: true, written: strings.Repeat("\x00", 15) + "\xff"},
		"a file's moment with an offset":             {from: file, to: instant, src: "2026-01-31T12:00:00+02:00", dst: "2026-01-31 10:00:00+00", same: true, written: "2026-01-31 10:00:00"},
		"a file's date":                              {from: file, to: stamp, src: "2026-01-31", dst: "2026-01-31 00:00:00", same: true, written: "2026-01-31 00:00:00"},
		"a word in a column of numbers":              {from: number, to: number, src: "n/a", dst: "0", written: "n/a"},
	}
	value := func(s string) []byte {
		if s == "\x00NULL" {
			return nil
		}
		return []byte(s)
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if why := unreadable(tt.from, tt.to, false); why != "" {
				t.Fatal(why)
			}
			p := pairOf(tt.from, tt.to)
			var a, b []byte
			same, rounded := p.same(value(tt.src), value(tt.dst), &a, &b)
			if same != tt.same || rounded != tt.rounded {
				t.Errorf("same = %v, rounded = %v; %q and %q", same, rounded, a, b)
			}
			if got := p.rounds(value(tt.src), &a); got != tt.rounded {
				t.Errorf("rounds = %v", got)
			}
			written := p.written(value(tt.src))
			if got := string(written); (written == nil) != (tt.written == "\x00NULL") || (written != nil && got != tt.written) {
				t.Errorf("written = %q, want %q", got, tt.written)
			}
			// What is written is what the target then holds.
			if tt.written != "n/a" && tt.written != "0000-00-00" {
				if again, _ := p.same(value(tt.src), written, &a, &b); !again {
					t.Errorf("%q is not the same as %q once written", tt.src, written)
				}
			}
		})
	}
}

// TestHolds says which of a file's values a column has a form for.
func TestHolds(t *testing.T) {
	tests := map[string]struct {
		to       engine.DataKind
		yes, not []string
	}{
		"a number":  {to: engine.KindNumber, yes: []string{"1", "-1.5", "+2", "1e3", " 7 "}, not: []string{"", "abc", "1,204", "0x10", "1_000", "NaN", "1 2"}},
		"a float":   {to: engine.KindFloat, yes: []string{"1", ".5", "1e3", "NaN", "-Infinity"}, not: []string{"", "0x10", "1_000", "one"}},
		"a boolean": {to: engine.KindBool, yes: []string{"TRUE", "f", "no", "1"}, not: []string{"", "2", "maybe"}},
		"a date":    {to: engine.KindDate, yes: []string{"2026-01-31", "2026-01-31 10:00:00"}, not: []string{"", "31/01/2026", "2026-02-30", "1500-02-29 01:02:03", "2026"}},
		"a time":    {to: engine.KindTime, yes: []string{"10:00", "10:00:00.5"}, not: []string{"", "noon"}},
		"a UUID":    {to: engine.KindUUID, yes: []string{"6F9619FF-8B86-D011-B42D-00C04FC964FF", "6f9619ff8b86d011b42d00c04fc964ff"}, not: []string{"", "6f9619ff"}},
		"JSON":      {to: engine.KindJSON, yes: []string{`{"a": 1}`, "1", "null"}, not: []string{"", "{a: 1}", "word"}},
		"bytes":     {to: engine.KindBytes, yes: []string{`\x`, `\x00FF`, "0xab"}, not: []string{"", "ab", `\x0`}},
		"text":      {to: engine.KindText, yes: []string{"", "anything"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p := pairOf(engine.DataType{Kind: engine.KindWritten}, engine.DataType{Kind: tt.to, Scale: engine.AnyScale})
			var scratch []byte
			for _, v := range tt.yes {
				if !p.holds([]byte(v), &scratch) {
					t.Errorf("%q is held by no column", v)
				}
			}
			for _, v := range tt.not {
				if p.holds([]byte(v), &scratch) {
					t.Errorf("%q is held as %q", v, scratch)
				}
			}
		})
	}
}

// TestOrdered holds the bytes a file's rows sort by to the order a merge reads its keys in.
func TestOrdered(t *testing.T) {
	values := map[engine.DataKind][]string{
		engine.KindNumber: {"0", "1", "-1", "10", "9", "-10", "-9", "1.5", "1.25", "1.255", "-1.5", "-1.25", "-1.255", "0.5", "-0.5", "0.05", "123456789012345678901234567890", "-123456789012345678901234567890"},
		engine.KindFloat:  {"0", "1", "-1", "1e+100", "-1e+100", "1e-10", "-1e-10", "NaN", "Infinity", "-Infinity", "2.5"},
		engine.KindText:   {"", "a", "a\x00", "a\x00b", "a\x01", "ab", "b", "\xff", "é", "A"},
	}
	for kind, all := range values {
		c := Column{Target: &engine.DataColumn{Type: engine.DataType{Kind: kind}}}
		for _, a := range all {
			for _, b := range all {
				x, y := appendOrdered(nil, kind, []byte(a)), appendOrdered(nil, kind, []byte(b))
				if got, want := bytes.Compare(x, y), c.compareKeys([]byte(a), []byte(b)); got != want {
					t.Errorf("%q against %q sorts as %d, and not %d", a, b, got, want)
				}
				if a != b && bytes.HasPrefix(x, y) {
					t.Errorf("%q begins with %q", a, b)
				}
			}
		}
	}
}

func TestUnreadable(t *testing.T) {
	array := engine.DataType{Kind: engine.KindOwn, Own: "integer[]"}
	tests := map[string]struct {
		from, to engine.DataType
		one      bool
		ok       bool
	}{
		"an array with its own type":         {from: array, to: array, one: true, ok: true},
		"an array across databases":          {from: array, to: array},
		"an array and another":               {from: array, to: engine.DataType{Kind: engine.KindOwn, Own: "text[]"}, one: true},
		"a number and text":                  {from: engine.DataType{Kind: engine.KindNumber}, to: engine.DataType{Kind: engine.KindText}},
		"a file and a number":                {from: engine.DataType{Kind: engine.KindWritten}, to: engine.DataType{Kind: engine.KindNumber}, ok: true},
		"a file and an array":                {from: engine.DataType{Kind: engine.KindWritten}, to: array},
		"a UUID and 20 bytes":                {from: engine.DataType{Kind: engine.KindUUID}, to: engine.DataType{Kind: engine.KindBytes, Length: 20}},
		"a column the engine cannot compare": {from: engine.DataType{Why: "no"}, to: array, one: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if why := unreadable(tt.from, tt.to, tt.one); (why == "") != tt.ok {
				t.Errorf("unreadable = %q", why)
			}
		})
	}
}

func TestCompareKeys(t *testing.T) {
	number, float := engine.KindNumber, engine.KindFloat
	tests := map[string]struct {
		kind engine.DataKind
		a, b string
		want int
	}{
		"more digits":        {number, "9", "10", -1},
		"negatives":          {number, "-10", "-9", -1},
		"signs":              {number, "-1", "0", -1},
		"fractions":          {number, "1.5", "1.25", 1},
		"negative fractions": {number, "-1.5", "-1.25", -1},
		"a fraction or none": {number, "1", "1.1", -1},
		"alike":              {number, "12.5", "12.5", 0},
		"floats":             {float, "1e10", "2", 1},
		"NaN is last":        {float, "NaN", "Infinity", 1},
		"text by its bytes":  {engine.KindText, "Z", "a", -1},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c := Column{Target: &engine.DataColumn{Type: engine.DataType{Kind: tt.kind}}}
			if got := c.compareKeys([]byte(tt.a), []byte(tt.b)); got != tt.want {
				t.Errorf("compareKeys(%s, %s) = %d", tt.a, tt.b, got)
			}
		})
	}
}
