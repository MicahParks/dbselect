package enginetest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Parameters is a database for the suite of bound values.
type Parameters struct {
	DB engine.DB
	// From follows a SELECT list of values alone: Oracle's FROM dual.
	From string
	// Table is a table of one text column, v, as the engine's SQL names it. The suite writes rows of its own to it,
	// in a transaction it rolls back where the engine holds one, and deletes them.
	Table string
	// Decimal, Exponent, True, Date, DateTime, and Zoned are what a result shows of 12345678901234567890.123456789,
	// 1.5e3, true, 2026-01-31, 2026-01-31 14:30:00, and 2026-01-31 14:30:00.25+02:00. An empty Zoned is an engine
	// that refuses an offset.
	Decimal, Exponent, True, Date, DateTime, Zoned string
	// AutoNeedsType is an engine that types no lone value by itself, so a refusal of one says to choose a type.
	AutoNeedsType bool
	// EmptyIsNull is an engine whose empty text is NULL.
	EmptyIsNull bool
	// Strict is an engine that compares no text with a number.
	Strict bool
	// Explains is an engine whose EXPLAIN takes the values, and its ANALYZE too but where AnalyzeRefuses is what the
	// refusal says.
	Explains       bool
	AnalyzeRefuses string
	// Limit is a query of no more than :n rows of the table.
	Limit string
}

const (
	auto     = dbselectv1.ParameterType_PARAMETER_TYPE_AUTO
	text     = dbselectv1.ParameterType_PARAMETER_TYPE_TEXT
	number   = dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER
	boolean  = dbselectv1.ParameterType_PARAMETER_TYPE_BOOLEAN
	date     = dbselectv1.ParameterType_PARAMETER_TYPE_DATE
	dateTime = dbselectv1.ParameterType_PARAMETER_TYPE_DATE_TIME
)

// hostile is a value that would end a statement and begin another, were it written into one.
const hostile = `x'; DELETE FROM t; -- ") $1 ? :a \' \`

// short is one that a column of 20 characters holds.
const short = `x'; DROP TABLE t;--`

// Param is a placeholder's value.
func Param(name string, t dbselectv1.ParameterType, value string) *dbselectv1.QueryParameter {
	return dbselectv1.QueryParameter_builder{Name: &name, Type: &t, Text: &value}.Build()
}

func nullParam(name string, t dbselectv1.ParameterType) *dbselectv1.QueryParameter {
	return dbselectv1.QueryParameter_builder{Name: &name, Type: &t, IsNull: proto.Bool(true)}.Build()
}

// null is how the suite writes a NULL cell.
const null = "NULL"

// bind runs one statement with its values and returns its rows, each its cells, and its refusal.
func bind(t *testing.T, console engine.Console, p engine.ExecParams) (rows [][]string, done *dbselectv1.StatementDone, refused *dbselectv1.QueryError) {
	t.Helper()
	p.AskParameters = true
	if p.MaxRows == 0 {
		p.MaxRows = 100
	}
	err := console.Execute(t.Context(), p, func(e *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case e.HasFailed():
			refused = e.GetFailed().GetError()
		case e.HasDone():
			done = e.GetDone()
		case e.HasRows():
			for _, r := range e.GetRows().GetRows() {
				var cells []string
				for _, c := range r.GetCells() {
					if c.GetIsNull() {
						cells = append(cells, null)
						continue
					}
					cells = append(cells, c.GetText())
				}
				rows = append(rows, cells)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %v", p.SQL, err)
	}
	return rows, done, refused
}

// BindsParameters checks that a value of every type, NULL among them, reaches the database as a parameter and comes
// back as it was, and that a run is refused whole for a value it lacks.
func BindsParameters(t *testing.T, c Parameters) {
	console, err := c.DB.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()

	typed := map[string]struct {
		param *dbselectv1.QueryParameter
		want  string
		none  bool
	}{
		"text":          {param: Param("v", text, hostile), want: hostile},
		"text in UTF-8": {param: Param("v", text, "naïve 名前 🚆"), want: "naïve 名前 🚆"},
		"text of lines": {param: Param("v", text, "a\nb\tc"), want: "a\nb\tc"},
		"a number":      {param: Param("v", number, "42"), want: "42"},
		"a big number":  {param: Param("v", number, "9223372036854775807"), want: "9223372036854775807"},
		"a decimal":     {param: Param("v", number, " -12345678901234567890.123456789 "), want: "-" + c.Decimal},
		"an exponent":   {param: Param("v", number, "1.5e3"), want: c.Exponent},
		"a boolean":     {param: Param("v", boolean, "true"), want: c.True},
		"a date":        {param: Param("v", date, "2026-01-31"), want: c.Date},
		"a time":        {param: Param("v", dateTime, "2026-01-31T14:30"), want: c.DateTime},
		"with a zone":   {param: Param("v", dateTime, "2026-01-31 14:30:00.25+02"), want: c.Zoned, none: c.Zoned == ""},
		"NULL":          {param: nullParam("v", text), want: null},
		"NULL number":   {param: nullParam("v", number), want: null},
		"NULL date":     {param: nullParam("v", date), want: null},
	}
	if c.EmptyIsNull {
		typed["empty"] = typed["NULL"]
	} else {
		typed["empty"] = struct {
			param *dbselectv1.QueryParameter
			want  string
			none  bool
		}{param: Param("v", text, ""), want: ""}
	}
	if !c.AutoNeedsType {
		typed["auto"] = struct {
			param *dbselectv1.QueryParameter
			want  string
			none  bool
		}{param: Param("v", auto, hostile), want: hostile}
	}
	for name, tt := range typed {
		t.Run(name, func(t *testing.T) {
			rows, done, refused := bind(t, console, engine.ExecParams{SQL: "SELECT ':v' AS a, :v AS b" + c.From, Parameters: []*dbselectv1.QueryParameter{tt.param}})
			if tt.none {
				if refused == nil {
					t.Fatalf("rows = %q, want a refusal", rows)
				}
				return
			}
			if refused != nil {
				t.Fatalf("refused: %v", refused)
			}
			if len(rows) != 1 || rows[0][0] != ":v" || rows[0][1] != tt.want {
				t.Errorf("rows = %q, want %q", rows, tt.want)
			}
			if got := done.GetParameters(); !slices.Equal(got, []string{"v"}) {
				t.Errorf("done names %q", got)
			}
		})
	}

	t.Run("order and repeats", func(t *testing.T) {
		rows, _, refused := bind(t, console, engine.ExecParams{
			SQL:        "SELECT :b AS c1, :a AS c2, :b AS c3 -- :c" + strings.Replace(c.From, " FROM", "\nFROM", 1),
			Parameters: []*dbselectv1.QueryParameter{Param("a", text, "one"), Param("b", text, "two"), Param("unused", number, "3")},
		})
		if refused != nil || len(rows) != 1 || !slices.Equal(rows[0], []string{"two", "one", "two"}) {
			t.Errorf("rows = %q, refused = %v", rows, refused)
		}
	})

	t.Run("beside a number", func(t *testing.T) {
		as := auto
		if c.Strict {
			as = number
		}
		sql := "SELECT n FROM (SELECT 1 AS n" + c.From + " UNION ALL SELECT 2 AS n" + c.From + ") q WHERE n = :n"
		for _, value := range []string{"1", "2"} {
			rows, _, refused := bind(t, console, engine.ExecParams{SQL: sql, Parameters: []*dbselectv1.QueryParameter{Param("n", as, value)}})
			if refused != nil || len(rows) != 1 || rows[0][0] != value {
				t.Errorf("%s: rows = %q, refused = %v", value, rows, refused)
			}
		}
	})

	t.Run("a write", func(t *testing.T) {
		tx, transactional := console.(engine.Transactor)
		written := []*dbselectv1.QueryParameter{Param("v", text, short), Param("w", text, "second")}
		if _, done, refused := bind(t, console, engine.ExecParams{SQL: "INSERT INTO " + c.Table + " (v) VALUES (:v)", Parameters: written}); refused != nil || transactional && done.GetRowsAffected() != 1 {
			t.Fatalf("insert: done = %v, refused = %v", done, refused)
		}
		rows, _, refused := bind(t, console, engine.ExecParams{SQL: "SELECT v FROM " + c.Table + " WHERE v = :v", Parameters: written})
		if refused != nil || len(rows) != 1 || rows[0][0] != short {
			t.Errorf("rows = %q, refused = %v", rows, refused)
		}
		if transactional {
			if _, done, refused := bind(t, console, engine.ExecParams{SQL: "UPDATE " + c.Table + " SET v = :w WHERE v = :v", Parameters: written}); refused != nil || done.GetRowsAffected() != 1 {
				t.Errorf("update: done = %v, refused = %v", done, refused)
			}
			if _, done, refused := bind(t, console, engine.ExecParams{SQL: "DELETE FROM " + c.Table + " WHERE v = :w", Parameters: written}); refused != nil || done.GetRowsAffected() != 1 {
				t.Errorf("delete: done = %v, refused = %v", done, refused)
			}
			if err := tx.Commit(t.Context()); err != nil {
				t.Error(err)
			}
		}
	})

	if c.Limit != "" {
		t.Run("a number of rows", func(t *testing.T) {
			if _, _, refused := bind(t, console, engine.ExecParams{SQL: c.Limit, Parameters: []*dbselectv1.QueryParameter{Param("n", auto, "3")}}); refused != nil {
				t.Errorf("refused: %v", refused)
			}
		})
	}

	t.Run("refused whole", func(t *testing.T) {
		sql := "INSERT INTO " + c.Table + " (v) VALUES ('refused run'); SELECT :a AS a, :b AS b, :c AS c" + c.From
		for _, confirm := range []bool{false, true} {
			err := console.Execute(t.Context(), engine.ExecParams{
				SQL: sql, MaxRows: 1, AskParameters: true, ConfirmWrites: confirm,
				Parameters: []*dbselectv1.QueryParameter{Param("a", text, "1"), Param("c", number, "one")},
			}, func(e *dbselectv1.ExecuteQueryResponse) error {
				t.Errorf("sent %v", e)
				return nil
			})
			var needed *engine.ParametersNeeded
			if !errors.As(err, &needed) || !slices.Equal(needed.Missing, []string{"b"}) || !slices.Equal(needed.Unreadable, []string{"c"}) {
				t.Errorf("err = %v", err)
			}
		}
		rows, _, refused := bind(t, console, engine.ExecParams{SQL: "SELECT v FROM " + c.Table + " WHERE v = 'refused run'"})
		if refused != nil || len(rows) != 0 {
			t.Errorf("rows = %q, refused = %v", rows, refused)
		}
	})

	t.Run("a name", func(t *testing.T) {
		_, _, refused := bind(t, console, engine.ExecParams{SQL: "SELECT 1 AS a FROM :t WHERE 1 = 1", Parameters: []*dbselectv1.QueryParameter{Param("t", auto, "people")}})
		if refused == nil || !strings.Contains(refused.GetHint(), ":t stands where a name goes") {
			t.Errorf("refused = %v", refused)
		}
	})

	if c.AutoNeedsType {
		t.Run("no type", func(t *testing.T) {
			_, _, refused := bind(t, console, engine.ExecParams{SQL: "SELECT :v AS v" + c.From, Parameters: []*dbselectv1.QueryParameter{Param("v", auto, "1")}})
			if refused == nil || !strings.Contains(refused.GetHint(), "need the type of :v") {
				t.Errorf("refused = %v", refused)
			}
		})
	}

	if c.Explains {
		for name, mode := range map[string]dbselectv1.ExplainMode{
			"plan":    dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN,
			"analyze": dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE,
		} {
			t.Run(name, func(t *testing.T) {
				_, done, refused := bind(t, console, engine.ExecParams{
					SQL: "SELECT v FROM " + c.Table + " WHERE v = :v", Explain: mode,
					Parameters: []*dbselectv1.QueryParameter{Param("v", text, hostile)},
				})
				if mode == dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE && c.AnalyzeRefuses != "" {
					if refused == nil || !strings.Contains(refused.GetMessage(), c.AnalyzeRefuses) {
						t.Errorf("done = %v, refused = %v", done, refused)
					}
					return
				}
				if refused != nil || done.GetPlan().GetRoot() == nil {
					t.Errorf("done = %v, refused = %v", done, refused)
				}
			})
		}
	}
	if console.Lost() {
		t.Error("the console lost its connection")
	}
}
