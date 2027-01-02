package convert

import (
	"encoding/hex"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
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
		"raw": column("raw", engine.KindBytes, engine.KindBytes),
	}
	names := []string{"n", "label", "live", "bit", "day", "at", "raw"}
	target := engine.ConvertExpressions{
		Now: "NOW()", UTC: "UTC()", Today: "TODAY()", UUID: "UUID()", True: "TRUE", False: "FALSE", Length: "LEN(%s)", Concat: "||",
		Text: engine.Literal, Bytes: func(v []byte) string { return "X'" + hex.EncodeToString(v) + "'" }, Date: "DATE %s", Moment: "TIMESTAMP %s",
	}
	for name, tt := range map[string]struct {
		text        string
		backslashes bool
		// from is the source's engine, and to the target's.
		from, to dbselectv1.Engine
		// want is empty for a check with no translation.
		want string
	}{
		"a range":                    {text: "((n >= 0) AND (n < 1000))", want: `("N" >= 0 AND "N" < 1000)`},
		"PostgreSQL's casts":         {text: "((n >= (0)::numeric) AND ((label)::text <> ''::text))", want: `("N" >= 0 AND "LABEL" <> '')`},
		"PostgreSQL's list":          {text: "((label)::text = ANY ((ARRAY['a'::character varying, 'it''s'::character varying])::text[]))", want: `"LABEL" IN ('a', 'it''s')`},
		"SQL Server's names":         {text: "([label]=N'b' OR [label]='a')", want: `("LABEL" = 'b' OR "LABEL" = 'a')`},
		"MySQL's escaped quotes":     {text: "(`label` in (_utf8mb4'it\\'s',_utf8mb4'a'))", backslashes: true, want: `"LABEL" IN ('it''s', 'a')`},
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
		"a negated negative":         {text: "n > -(-5)", want: `"N" > -(-5)`},
		"a day of a moment":          {text: "((at)::date = '2026-01-01'::date)"},
		"a number rounded":           {text: "((n)::integer <= 100)"},
		"a literal rounded":          {text: "n <= (1.5)::integer"},
		"a literal cut":              {text: "label = 'open'::character varying(2)"},
		"SQL Server's literal cut":   {text: "[n]>CONVERT([decimal],(1.5))"},
		"SQL Server's literal":       {text: "[n]>CONVERT([decimal](9,2),(1.5))", want: `"N" > 1.5`},
		"text cut":                   {text: "(label)::character(1) = 'a'"},
		"a moment as it is":          {text: "(at)::timestamp without time zone > '2026-01-01 00:00:00'::timestamp without time zone", want: `"AT" > TIMESTAMP '2026-01-01 00:00:00'`},
		"text in order":              {text: "label >= 'a' AND label <= 'z'"},
		"text between":               {text: "label BETWEEN 'a' AND 'z'"},
		"text after none":            {text: "label > ''", want: `"LABEL" > ''`},
		"text beside a number":       {text: "label = 5"},
		"a day beside a moment":      {text: "day <= at"},
		"no text in Oracle":          {text: "label IN ('', 'open')", to: dbselectv1.Engine_ENGINE_ORACLE},
		"no text from Oracle":        {text: "label <> ''", from: dbselectv1.Engine_ENGINE_ORACLE},
		"text joined in Oracle":      {text: "label || 'a' = 'ba'", to: dbselectv1.Engine_ENGINE_ORACLE},
		"text joined":                {text: "label || 'a' = 'ba'", want: `("LABEL" || 'a') = 'ba'`},
		"numbers joined":             {text: "n || 'a' = '5a'"},
		"MySQL's length":             {text: "length(label) < 5", from: dbselectv1.Engine_ENGINE_MYSQL},
		"MySQL's characters":         {text: "char_length(label) < 5", from: dbselectv1.Engine_ENGINE_MYSQL, want: `(LEN("LABEL")) < 5`},
		"SQL Server's length":        {text: "len([label])<(5)", from: dbselectv1.Engine_ENGINE_SQLSERVER, want: `(LEN(RTRIM("LABEL"))) < 5`},
		"its length in Oracle":       {text: "len([label])<(5)", to: dbselectv1.Engine_ENGINE_ORACLE},
		"a number's length":          {text: "length(n) < 5"},
		"a length of bytes":          {text: "length(raw) < 5"},
		"SQLite's letters":           {text: "label = lower(label)", to: dbselectv1.Engine_ENGINE_SQLITE},
		"a prefix it knows not":      {text: "label = q'[a]'"},
	} {
		t.Run(name, func(t *testing.T) {
			w := &writer{e: target, source: tt.from, target: tt.to, quote: func(parts ...string) string { return `"` + strings.Join(parts, `"."`) + `"` }, column: func(name string) *Column { return columns[name] }}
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
		"now made a date":    {text: "(now())::date", column: "day", want: "TODAY()"},
		"now cut short":      {text: "(now())::time without time zone", column: "at"},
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

// TestExpressionsSpelled writes a check for an engine where another login may make an operator or a function of any name.
func TestExpressionsSpelled(t *testing.T) {
	of := engine.DataType{Kind: engine.KindNumber, Scale: 4}
	n := &Column{Source: "n", Target: "n", holds: engine.ColumnType{Kind: engine.KindNumber}, to: engine.DataColumn{Type: of}, values: datacompare.ValuesOf(of, of)}
	n.from = carried{t: n.holds, column: n.to}
	quote := func(parts ...string) string { return strings.Join(parts, ".") }
	w := &writer{quote: quote, column: func(string) *Column { return n }, e: engine.ConvertExpressions{Text: engine.Literal, Spelled: engine.Dialect{Quote: quote, Builtin: "sys"}}}
	for name, tt := range map[string]struct{ text, want string }{
		"a comparison": {text: "n + 1 >= 0", want: "(n OPERATOR(sys.+) 1) OPERATOR(sys.>=) 0"},
		"a range":      {text: "n BETWEEN 1 AND 2", want: "(n OPERATOR(sys.>=) 1 AND n OPERATOR(sys.<=) 2)"},
		"a list":       {text: "n IN (1, 2)", want: "(n OPERATOR(sys.=) 1 OR n OPERATOR(sys.=) 2)"},
		"a function":   {text: "abs(n) = 1", want: "sys.ABS(n) OPERATOR(sys.=) 1"},
		"SQL's own":    {text: "COALESCE(n, 1) = 1", want: "COALESCE(n, 1) OPERATOR(sys.=) 1"},
		"NULLIF":       {text: "NULLIF(n, 1) > 0", want: "CASE WHEN n OPERATOR(sys.=) 1 THEN NULL ELSE n END OPERATOR(sys.>) 0"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := w.condition(parse(tt.text, []string{"n"}, false)); got != tt.want || w.failed != "" {
				t.Errorf("%s\nis  %s\nnot %s %s", tt.text, got, tt.want, w.failed)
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

func TestTwice(t *testing.T) {
	for text, want := range map[string]bool{
		`{"a": 1, "a": 2}`: true, `{"a": 1, "\u0061": 2}`: true, `{"a": {"a": 1}, "b": "a"}`: false, `[{"a": 1}, {"a": 1}]`: false,
		`{"a": [{"b": 1, "b": 2}]}`: true, `{"a": ["a", "a"], "b": {}}`: false, `{"a": [], "a": 1}`: true, `"a"`: false,
	} {
		if got := engine.NameTwice([]byte(text)); got != want {
			t.Errorf("%s is %t", text, got)
		}
	}
}

func TestBlankIsEmpty(t *testing.T) {
	c := &Column{Nullable: true, holds: engine.ColumnType{Kind: engine.KindText, Fixed: true, Length: 3, EmptyNull: true}, to: engine.DataColumn{Type: engine.DataType{Kind: engine.KindText, EmptyNull: true}}}
	c.from = carried{t: engine.ColumnType{Kind: engine.KindText, Fixed: true}, column: engine.DataColumn{Type: engine.DataType{Kind: engine.KindText, Padded: true}}}
	c.values = datacompare.ValuesOf(c.from.column.Type, c.to.Type)
	if _, issue := c.judge(nil, []byte("   ")); issue != IssueEmpty {
		t.Errorf("blanks to a fixed length are %q", words[issue])
	}
}

func TestLone(t *testing.T) {
	for text, want := range map[string]bool{
		`"\u0041"`: false, `"\u0000"`: true, `"\\u0000"`: false, `"\ud83d\ude00"`: false, `"\ud83d"`: true, `"\ude00"`: true, `"\ud83dx"`: true, `"\ud83d\n"`: true,
	} {
		if got := lone([]byte(text), true); got != want {
			t.Errorf("%s is %t", text, got)
		}
	}
}

// A row that begins with empty values is held as it was read, the first of a table too: nil is NULL.
func TestRowsHoldEmpty(t *testing.T) {
	r := &rows{}
	r.add([][]byte{{}, nil, []byte("a"), {}})
	for i, want := range []bool{false, true, false, false} {
		if got := r.values[0][i] == nil; got != want {
			t.Errorf("value %d is NULL: %v", i, got)
		}
	}
}
