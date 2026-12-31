package convert

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

func TestExpressions(t *testing.T) {
	column := func(name string, from, to engine.DataKind) *Column {
		c := &Column{Source: name, Target: strings.ToUpper(name), holds: engine.ColumnType{Kind: to}, to: engine.DataColumn{Type: engine.DataType{Kind: to, Scale: 4, Fraction: 6}}}
		c.from = carried{t: engine.ColumnType{Kind: from}, column: engine.DataColumn{Type: engine.DataType{Kind: from, Scale: 4, Fraction: 6}}}
		c.values = datacompare.ValuesOf(c.from.column.Type, c.to.Type)
		return c
	}
	columns := map[string]*Column{
		"n": column("n", engine.KindNumber, engine.KindNumber), "label": column("label", engine.KindText, engine.KindText),
		"live": column("live", engine.KindBool, engine.KindBool), "bit": column("bit", engine.KindBool, engine.KindNumber),
		"day": column("day", engine.KindDate, engine.KindDate), "at": column("at", engine.KindTimestamp, engine.KindTimestamp),
	}
	names := []string{"n", "label", "live", "bit", "day", "at"}
	target := engine.ConvertExpressions{
		Now: "NOW()", UTC: "UTC()", Today: "TODAY()", UUID: "UUID()", True: "TRUE", False: "FALSE", Length: "LEN(%s)", Concat: "||",
		Text: engine.Literal, Bytes: func(v []byte) string { return "X'" + hex.EncodeToString(v) + "'" }, Date: "DATE %s", Moment: "TIMESTAMP %s",
	}
	for name, tt := range map[string]struct {
		text        string
		backslashes bool
		// want is empty for a check with no translation.
		want string
	}{
		"a range":                    {text: "((n >= 0) AND (n < 1000))", want: `("N" >= 0 AND "N" < 1000)`},
		"PostgreSQL's casts":         {text: "((n >= (0)::numeric) AND ((label)::text <> ''::text))", want: `("N" >= 0 AND "LABEL" <> '')`},
		"PostgreSQL's list":          {text: "((label)::text = ANY ((ARRAY['a'::character varying, 'it''s'::character varying])::text[]))", want: `"LABEL" IN ('a', 'it''s')`},
		"SQL Server's names":         {text: "([label]=N'b' OR [label]='a')", want: `("LABEL" = 'b' OR "LABEL" = 'a')`},
		"MySQL's escaped quotes":     {text: checkEscapes.Replace("(`label` in (_utf8mb4\\'it\\\\\\'s\\',_utf8mb4\\'a\\'))"), backslashes: true, want: `"LABEL" IN ('it''s', 'a')`},
		"a length and a truth":       {text: "((length(label) > 0) OR live)", want: `((LEN("LABEL")) > 0 OR "LIVE" = TRUE)`},
		"a boolean kept as a number": {text: "bit = true", want: `"BIT" = 1`},
		"not in":                     {text: "n NOT IN (1, 2)", want: `NOT ("N" IN (1, 2))`},
		"between dates":              {text: "day BETWEEN '2026-01-01'::date AND '2026-12-31'", want: `"DAY" BETWEEN DATE '2026-01-01' AND DATE '2026-12-31'`},
		"null":                       {text: "label IS NOT NULL OR n IS NULL", want: `("LABEL" IS NOT NULL OR "N" IS NULL)`},
		"arithmetic":                 {text: "n * 2 + 1 <= 10", want: `(("N" * 2) + 1) <= 10`},
		"a negative number":          {text: "n > -5", want: `"N" > -5`},
		"bare names in any case":     {text: "LABEL = UPPER(Label)", want: `"LABEL" = UPPER("LABEL")`},
		"a division":                 {text: "n / 2 > 1"},
		"a pattern":                  {text: "label LIKE 'a%'"},
		"a regular expression":       {text: "label ~ '^[0-9]+$'"},
		"a function of its own":      {text: "check_it(label)"},
		"a column it has not":        {text: "other > 1"},
		"days added to a date":       {text: "day + 1 > '2026-01-01'"},
		"a second statement":         {text: "n > 0); DROP TABLE x; --"},
		"text with no end":           {text: "label = 'a"},
		"a prefix it knows not":      {text: "label = q'[a]'"},
	} {
		t.Run(name, func(t *testing.T) {
			w := &writer{e: target, quote: func(parts ...string) string { return `"` + strings.Join(parts, `"."`) + `"` }, column: func(name string) *Column { return columns[name] }}
			got := ""
			if e := parse(tt.text, names, tt.backslashes); e != nil {
				if got = w.condition(e); w.failed != "" {
					got = ""
				}
			}
			if got != tt.want {
				t.Errorf("%s\nis  %s\nnot %s", tt.text, got, tt.want)
			}
		})
	}

	for name, tt := range map[string]struct{ text, column, want string }{
		"text":               {text: "'x'::character varying", column: "label", want: "'x'"},
		"a number":           {text: "((5))", column: "n", want: "5"},
		"a boolean":          {text: "true", column: "live", want: "TRUE"},
		"a bit":              {text: "((1))", column: "live", want: "TRUE"},
		"now":                {text: "CURRENT_TIMESTAMP(6)", column: "at", want: "NOW()"},
		"now in UTC":         {text: "getutcdate()", column: "at", want: "UTC()"},
		"now for a date":     {text: "SYSDATE", column: "day", want: "TODAY()"},
		"a date":             {text: "DATE '2026-01-31'", column: "day", want: "DATE '2026-01-31'"},
		"a moment":           {text: "'2026-01-31 10:00:00'", column: "at", want: "TIMESTAMP '2026-01-31 10:00:00'"},
		"a converted one":    {text: "(CONVERT([date],'2026-01-31'))", column: "day", want: "DATE '2026-01-31'"},
		"more than it keeps": {text: "0.123456789", column: "n"},
		"no number":          {text: "'x'", column: "n"},
	} {
		t.Run("default "+name, func(t *testing.T) {
			w := &writer{e: target}
			got := ""
			if e := parse(tt.text, nil, false); e != nil {
				if got = columns[tt.column].defaulted(w, e); w.failed != "" {
					got = ""
				}
			}
			if got != tt.want {
				t.Errorf("%s is %q, not %q", tt.text, got, tt.want)
			}
		})
	}
}

func TestCascades(t *testing.T) {
	c := cascades{}
	for i, tt := range []struct {
		from, to string
		want     bool
	}{{"a", "b", true}, {"b", "c", true}, {"a", "a", false}, {"c", "a", false}, {"a", "c", false}, {"d", "c", true}, {"d", "b", false}} {
		if got := c.add(tt.from, tt.to); got != tt.want {
			t.Errorf("%d: a delete from %s to %s is %t", i, tt.from, tt.to, got)
		}
	}
}

func TestLone(t *testing.T) {
	for text, want := range map[string]bool{
		`"\u0041"`: false, `"\u0000"`: true, `"\\u0000"`: false, `"\ud83d\ude00"`: false, `"\ud83d"`: true, `"\ude00"`: true, `"\ud83dx"`: true, `"\ud83d\n"`: true,
	} {
		if got := lone([]byte(text)); got != want {
			t.Errorf("%s is %t", text, got)
		}
	}
}
