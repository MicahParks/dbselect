package oracle

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// asked builds what DBMS_DEBUG is asked for a path in which every name is a variable's and every type unknown.
func askedFor(path string) (string, error) {
	parts, err := steps(path)
	if err != nil {
		return "", err
	}
	first := known{name: parts[0].name, path: written(parts[0].name), asks: written(parts[0].name)}
	v, err := find([]known{first}, path)
	if err != nil {
		return "", err
	}
	if v, err = (&debugRun{}).walk(nil, v, path); err != nil { //nolint:staticcheck // No type is looked up.
		return "", err
	}
	return v.asks, nil
}

func TestDebugPath(t *testing.T) {
	for path, want := range map[string]string{
		"total":                           "TOTAL",
		` rec . b `:                       "REC.B",
		`"Odd One"`:                       `"Odd One"`,
		"m(7)":                            "M(7)",
		"m(-7)":                           "M(-7)",
		"sm('k1')":                        "SM('k1')",
		"sm('it''s')":                     "SM('it''s')",
		"recs(3).a":                       "RECS(3).A",
		`recs(3)."x y"(1)`:                `RECS(3)."x y"(1)`,
		":new.sal":                        `":NEW.SAL"`,
		`:old."Odd"`:                      `":OLD.Odd"`,
		"":                                "",
		":x":                              "",
		":new":                            "",
		":new.a.b":                        "",
		":new.a(1)":                       "",
		":n'w.a":                          "",
		`":NEW.SAL"`:                      "",
		`r.":X"`:                          "",
		"r.:x":                            "",
		"nn(1)(2)":                        "",
		"nn(1) (2)":                       "",
		"nn(1)/**/(2)":                    "",
		"nn(1,2)":                         "",
		"nn(f(1))":                        "",
		"nn(i)":                           "",
		"nn(1+1)":                         "",
		"nn(1":                            "",
		"nn()":                            "",
		"nn('a' || 'b')":                  "",
		"nn(q'[a]')":                      "",
		"nn(-'a')":                        "",
		"nn(99999999999)":                 "",
		"a + b":                           "",
		"a;":                              "",
		"a := 1":                          "",
		"a.":                              "",
		".a":                              "",
		"1":                               "",
		"'a'":                             "",
		"a b":                             "",
		"a\x1fb":                          "",
		"sm('\x1e')":                      "",
		`"a""b"`:                          "",
		`""`:                              "",
		"é":                               `"É"`,
		"a.b(1).c(2)(3)":                  "",
		strings.Repeat("a", longestAsk+1): "",
	} {
		t.Run(path[:min(len(path), 30)], func(t *testing.T) {
			got, err := askedFor(path)
			if err == nil && !mayAsk(got) {
				got, err = "", engine.ErrDebugPath
			}
			if got != want || (want == "") != errors.Is(err, engine.ErrDebugPath) {
				t.Errorf("asked for %q (%v), want %q", got, err, want)
			}
		})
	}
}

// outside is a name's text without what stands in quotes.
var outside = regexp.MustCompile(`"[^"]*"|'(?:[^']|'')*'`)

// FuzzDebugPath holds what a typed path becomes to what does not end the server's process.
func FuzzDebugPath(f *testing.F) {
	for _, seed := range []string{"total", ":new.sal", `":NEW.SAL"`, "nn(1)(2)", "sm('a')('b')", `r."a:b"`, "a(1).b(2)", ":x", "a(':')", `a("b")`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, path string) {
		got, err := askedFor(path)
		if err != nil {
			if !errors.Is(err, engine.ErrDebugPath) {
				t.Fatalf("%q: %v", path, err)
			}
			return
		}
		if !mayAsk(got) {
			return
		}
		bare := outside.ReplaceAllString(got, "")
		if strings.ContainsAny(bare, ":;\"' \t\r\n+-*/|=") && !regexp.MustCompile(`^[^:;"' \t\r\n+*/|=]*$`).MatchString(strings.ReplaceAll(bare, "(-", "(")) {
			t.Fatalf("%q asks for %q", path, got)
		}
		if strings.Contains(strings.ReplaceAll(bare, " ", ""), ")(") {
			t.Fatalf("%q asks for an element of an element: %q", path, got)
		}
	})
}

// TestDebugLiterals is the only text of the customer's that an assignment holds: one literal.
func TestDebugLiterals(t *testing.T) {
	text := func(s string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(s)}.Build() }
	const (
		textual = dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
		numeric = dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
		logical = dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL
		binary  = dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
		other   = dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
	)
	for name, tt := range map[string]struct {
		category dbselectv1.TypeCategory
		value    *dbselectv1.Cell
		want     []string
	}{
		"null":            {textual, dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build(), []string{"NULL"}},
		"text":            {textual, text("it's; x := 1"), []string{"'it''s; x := 1'"}},
		"number":          {numeric, text(" -1.5e3 "), []string{"-1.5e3"}},
		"no number":       {numeric, text("1; x := 2"), nil},
		"past a NUMBER":   {numeric, text("1e126"), nil},
		"an expression":   {numeric, text("1+1"), nil},
		"true":            {logical, text("yes"), []string{"TRUE"}},
		"no truth":        {logical, text("x"), nil},
		"bytes":           {binary, text(`\xAB01`), []string{"'AB01'"}},
		"no bytes":        {binary, text("AB0"), nil},
		"unknown, number": {other, text("7"), []string{"'7'", "7"}},
		"unknown, text":   {other, text("a'b"), []string{"'a''b'"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := literalsOf(tt.category, tt.value)
			if !slices.Equal(got, tt.want) || (tt.want == nil) != errors.Is(err, engine.ErrDebugValue) {
				t.Errorf("got %q (%v), want %q", got, err, tt.want)
			}
		})
	}
}
