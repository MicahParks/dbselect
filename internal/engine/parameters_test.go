package engine

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const text = dbselectv1.ParameterType_PARAMETER_TYPE_TEXT

func param(name string, t dbselectv1.ParameterType, value string) *dbselectv1.QueryParameter {
	return dbselectv1.QueryParameter_builder{Name: &name, Type: &t, Text: &value}.Build()
}

// dollars is a binder of $1, a number of which stands in a cast.
var dollars = Binder{
	Syntax: sqlsplit.PostgreSQL,
	Mark: func(n int, v Value) (string, any, error) {
		mark := "$" + strconv.Itoa(n)
		if v.Type == number {
			mark = "CAST(" + mark + " AS int)"
		}
		return mark, v.Text, nil
	},
	Mistyped: []string{"mistyped"},
	Unread:   []string{"unread"},
}

func only(sql string) sqlsplit.Item {
	return sqlsplit.Items([]sqlsplit.Statement{{SQL: sql, Length: len([]rune(sql))}}, sqlsplit.PostgreSQL)[0]
}

func TestBind(t *testing.T) {
	each := dollars
	each.Each = true
	params := []*dbselectv1.QueryParameter{param("a", text, "x'; --"), param("b", number, "7"), param("unused", text, "")}
	for name, tt := range map[string]struct {
		sql    string
		binder Binder
		params []*dbselectv1.QueryParameter
		want   string
		args   []any
		places []int
	}{
		"none":             {"SELECT ':a', b::int", dollars, params, "SELECT ':a', b::int", nil, nil},
		"no parameters":    {"SELECT :a", dollars, nil, "SELECT :a", nil, nil},
		"one without any":  {"SELECT :a, :c", dollars, params, "SELECT $1, :c", []any{"x'; --"}, []int{0}},
		"in their order":   {"SELECT :b, :a", dollars, params, "SELECT CAST($1 AS int), $2", []any{"7", "x'; --"}, []int{0, 1}},
		"named twice":      {"SELECT :a, :b, :a", dollars, params, "SELECT $1, CAST($2 AS int), $1", []any{"x'; --", "7"}, []int{0, 1, 0}},
		"twice, one a use": {"SELECT :a, :b, :a", each, params, "SELECT $1, CAST($2 AS int), $3", []any{"x'; --", "7", "x'; --"}, []int{0, 1, 2}},
		"beside others":    {"SELECT 'né', :a || 'é'", dollars, params, "SELECT 'né', $1 || 'é'", []any{"x'; --"}, []int{0}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ExecParams{Parameters: tt.params}.Bind(only(tt.sql), tt.binder)
			if err != nil {
				t.Fatal(err)
			}
			if got.SQL != tt.want || !slices.Equal(got.Args, tt.args) || !slices.Equal(got.Places, tt.places) {
				t.Errorf("Bind = %q, %v, %v", got.SQL, got.Args, got.Places)
			}
		})
	}
}

// An error's position is moved to the text as it was written, and its hint says what a placeholder has to do with it.
func TestBoundSend(t *testing.T) {
	const sql = "SELECT :first, :second FROM t WHERE x"
	params := []*dbselectv1.QueryParameter{param("first", auto, "1"), param("second", number, "2"), param("t", auto, "t")}
	bare, bound := "SELECT $1, CAST($2 AS int) FROM t WHERE x", "SELECT :first, :second FROM t WHERE x"
	for name, tt := range map[string]struct {
		sql      string
		code     string
		position int
		want     int
		hint     string
	}{
		"before":            {sql, "", 1, 1, ""},
		"at the first":      {sql, "unread", strings.Index(bare, "$1") + 1, strings.Index(bound, ":first") + 1, "stopped at :first"},
		"within the second": {sql, "", strings.Index(bare, "$2") + 1, strings.Index(bound, ":second") + 1, ""},
		"after both":        {sql, "", strings.Index(bare, "x") + 1, strings.Index(bound, "x") + 1, ""},
		"no position":       {sql, "mistyped", 0, 0, "the type of :first:"},
		"every one typed":   {"SELECT :second", "mistyped", 0, 0, "another type"},
		"a name":            {"SELECT 1 FROM :t", "", 15, 15, ":t stands where a name goes"},
		"a definition":      {"CREATE VIEW v AS SELECT :first", "", 0, 0, "takes no parameters"},
	} {
		t.Run(name, func(t *testing.T) {
			b, err := ExecParams{Parameters: params}.Bind(only(tt.sql), dollars)
			if err != nil {
				t.Fatal(err)
			}
			var got *dbselectv1.QueryError
			send := b.Send(func(e *dbselectv1.ExecuteQueryResponse) error {
				got = e.GetFailed().GetError()
				return nil
			})
			if err := Fail(send, 0, dbselectv1.QueryError_builder{Code: &tt.code, Position: proto.Uint32(uint32(tt.position))}.Build()); err != nil && !errors.Is(err, ErrStop) {
				t.Fatal(err)
			}
			if int(got.GetPosition()) != tt.want || (tt.hint == "") != (got.GetHint() == "") || !strings.Contains(got.GetHint(), tt.hint) {
				t.Errorf("position = %d, hint = %q; want %d, %q", got.GetPosition(), got.GetHint(), tt.want, tt.hint)
			}
		})
	}
}

func TestValueOf(t *testing.T) {
	for name, tt := range map[string]struct {
		kind  dbselectv1.ParameterType
		after string
		value string
		want  Value
		bad   bool
	}{
		"text as typed":           {text, "", " a ", Value{Type: text, Text: " a "}, false},
		"auto":                    {auto, "", "7", Value{Type: auto, Text: "7"}, false},
		"auto for a row count":    {auto, "LIMIT", " 7 ", Value{Type: number, Text: "7", Precision: 1, After: "LIMIT"}, false},
		"a word for a row count":  {auto, "LIMIT", "all", Value{Type: auto, Text: "all", After: "LIMIT"}, false},
		"a number":                {number, "", " +007.50 ", Value{Type: number, Text: "7.50", Precision: 3, Scale: 2}, false},
		"below one":               {number, "", "-.5", Value{Type: number, Text: "-0.5", Precision: 1, Scale: 1}, false},
		"zero":                    {number, "", "0", Value{Type: number, Text: "0", Precision: 1}, false},
		"an exponent":             {number, "", "1.5E3", Value{Type: number, Text: "1.5E3", Exponent: true}, false},
		"no number":               {number, "", "1,5", Value{}, true},
		"nothing":                 {number, "", "", Value{}, true},
		"infinity":                {number, "", "inf", Value{}, true},
		"a hexadecimal":           {number, "", "0x10", Value{}, true},
		"true":                    {boolean, "", "TRUE", Value{Type: boolean, Text: "TRUE", Bool: true}, false},
		"yes":                     {boolean, "", "yes", Value{}, true},
		"a day":                   {date, "", " 2024-02-29 ", Value{Type: date, Text: "2024-02-29"}, false},
		"no day":                  {date, "", "2026-02-29", Value{}, true},
		"a day's first moment":    {dateTime, "", "2026-01-31", Value{Type: dateTime, Text: "2026-01-31 00:00:00"}, false},
		"minutes":                 {dateTime, "", "2026-01-31T14:30", Value{Type: dateTime, Text: "2026-01-31 14:30:00"}, false},
		"a fraction and UTC":      {dateTime, "", "2026-01-31 14:30:05.125Z", Value{Type: dateTime, Text: "2026-01-31 14:30:05.125+00:00", Fraction: 3, Zone: true}, false},
		"an offset, shortened":    {dateTime, "", "2026-01-31 14:30:05 -0330", Value{Type: dateTime, Text: "2026-01-31 14:30:05-03:30", Zone: true}, false},
		"an offset past any":      {dateTime, "", "2026-01-31 14:30:05+25", Value{}, true},
		"an hour past any":        {dateTime, "", "2026-01-31 25:00", Value{}, true},
		"a statement for a date":  {date, "", "2026-01-31'; DROP TABLE t; --", Value{}, true},
		"a statement, for a time": {dateTime, "", "2026-01-31 14:30:00'--", Value{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := valueOf(param("p", tt.kind, tt.value), sqlsplit.Placeholder{Name: "p", After: tt.after})
			if tt.bad {
				if !errors.Is(err, ErrParameterValue) || !strings.Contains(err.Error(), ":p") {
					t.Fatalf("valueOf = %+v, %v", got, err)
				}
				if tt.value != "" && strings.Contains(err.Error(), tt.value) {
					t.Errorf("the refusal holds the value: %v", err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("valueOf = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

// A run that asks for no parameters, as a tool of the MCP server's does not, looks for none.
func TestPickAsksForParameters(t *testing.T) {
	const sql = "SELECT :a; DELETE FROM t WHERE b = :b"
	for name, tt := range map[string]struct {
		p       ExecParams
		missing []string
		writes  bool
		ok      bool
	}{
		"not asking":           {ExecParams{SQL: sql}, nil, false, true},
		"asking":               {ExecParams{SQL: sql, AskParameters: true}, []string{"a", "b"}, false, false},
		"one given":            {ExecParams{SQL: sql, AskParameters: true, Parameters: []*dbselectv1.QueryParameter{param("b", text, "")}}, []string{"a"}, false, false},
		"values before writes": {ExecParams{SQL: sql, AskParameters: true, ConfirmWrites: true}, []string{"a", "b"}, false, false},
		"writes with values":   {ExecParams{SQL: sql, AskParameters: true, ConfirmWrites: true, Parameters: []*dbselectv1.QueryParameter{param("a", text, ""), param("b", text, "")}}, nil, true, false},
		"writes, not asking":   {ExecParams{SQL: sql, ConfirmWrites: true}, nil, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := tt.p.Statements(sqlsplit.PostgreSQL)
			var needed *ParametersNeeded
			var writes *WritesNeedConfirming
			if errors.As(err, &needed) != (tt.missing != nil) || needed != nil && !slices.Equal(needed.Missing, tt.missing) || errors.As(err, &writes) != tt.writes || (err == nil) != tt.ok {
				t.Errorf("err = %v", err)
			}
			if writes != nil && len(tt.p.Parameters) > 0 && !slices.Equal(writes.Parameters[0], []string{"b"}) {
				t.Errorf("the write's parameters = %q", writes.Parameters)
			}
		})
	}
}
