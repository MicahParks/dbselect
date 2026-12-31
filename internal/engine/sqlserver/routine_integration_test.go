package sqlserver

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const routineSource = dbselectv1.RoutinePart_ROUTINE_PART_SOURCE

var dropRoutines = []string{
	`DECLARE @drop NVARCHAR(MAX) = N'';
SELECT @drop += N'DROP ' + CASE WHEN type = 'P' THEN N'PROCEDURE' WHEN type = 'U' THEN N'TABLE' ELSE N'FUNCTION' END + N' routines.' + QUOTENAME(name) + N';'
FROM sys.objects WHERE schema_id = SCHEMA_ID('routines') AND type IN ('P', 'FN', 'IF', 'TF', 'U') ORDER BY CASE WHEN type = 'U' THEN 1 ELSE 0 END;
EXEC (@drop);`,
	"DROP TYPE IF EXISTS routines.list",
	"DROP TYPE IF EXISTS routines.[a phone]",
	"DROP SCHEMA IF EXISTS routines",
}

func routinesDB(t *testing.T, url string) *DB {
	t.Helper()
	db := openAs(t, url, "dbselect")
	run := func(statements ...string) {
		t.Helper()
		for _, statement := range statements {
			// As the server's own batches: the console's splitter has its own tests.
			if _, err := db.db.Exec(statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
	}
	run(dropRoutines...)
	t.Cleanup(func() { run(dropRoutines...) })
	run(
		"CREATE SCHEMA routines",
		"CREATE TABLE routines.log (id INT IDENTITY PRIMARY KEY, note NVARCHAR(100) NOT NULL)",
		"CREATE TYPE routines.list AS TABLE (i INT)",
		"CREATE TYPE routines.[a phone] FROM NVARCHAR(20)",
		`-- adds two, a PROCEDURE
CREATE PROCEDURE routines.[add a]]b] @a INT, @b INT = 10, @sum INT = 0 OUTPUT AS
BEGIN
  SET @sum = @a + @b + ISNULL(@sum, 1000); /* sums */
  RETURN 7;
END`,
		"EXEC sys.sp_addextendedproperty @name = N'MS_Description', @value = N'it''s a sum', @level0type = N'SCHEMA', @level0name = N'routines', @level1type = N'PROCEDURE', @level1name = N'add a]b'",
		`CREATE PROCEDURE routines.types @i BIGINT OUTPUT, @d DECIMAL(10, 2) OUTPUT, @at DATETIME2(3) OUTPUT, @s NVARCHAR(MAX) OUTPUT,
  @v VARBINARY(8) OUTPUT, @on BIT OUTPUT, @id UNIQUEIDENTIFIER OUTPUT, @phone routines.[a phone] OUTPUT, @x XML OUTPUT, @f FLOAT OUTPUT, @day DATE OUTPUT, @word VARCHAR(10) = abc OUTPUT AS
SELECT @i = @i + 1, @d = @d * 2, @at = DATEADD(MINUTE, 1, @at), @s = @s + N'!', @v = @v + 0xff, @on = 1 - @on, @phone = @phone + N'0'`,
		`CREATE PROCEDURE routines.several @n INT AS
BEGIN
  PRINT 'begins';
  SELECT TOP (@n) value AS i FROM (VALUES (1), (2), (3)) t (value) ORDER BY value;
  INSERT INTO routines.log (note) VALUES (N'one'), (N'two');
  RAISERROR ('nearly %d', 10, 1, 5) WITH NOWAIT;
  UPDATE routines.log SET note = UPPER(note);
  SELECT note, id - id AS zero FROM routines.log ORDER BY id;
END`,
		`CREATE PROCEDURE routines.talks AS
BEGIN
  SELECT 1 AS first;
  DECLARE @i INT = 0;
  WHILE @i < 200 BEGIN SET @i += 1; PRINT CONCAT('line ', @i); END;
  SELECT 2 AS second;
END`,
		`CREATE PROCEDURE routines.fails AS
BEGIN
  PRINT 'before';
  INSERT INTO routines.log (note) VALUES (N'kept');
  INSERT INTO routines.log (note) VALUES (NULL);
  THROW 50001, 'no such luck', 3;
END`,
		`CREATE PROCEDURE routines.leaves_open AS BEGIN TRANSACTION; INSERT INTO routines.log (note) VALUES (N'lost')`,
		`CREATE PROCEDURE routines.takes_table @rows routines.list READONLY, @n INT = 3 AS SELECT COUNT(*) + @n AS n FROM @rows`,
		`CREATE PROCEDURE routines.gives_cursor @c CURSOR VARYING OUTPUT AS SET @c = CURSOR FOR SELECT 1 AS i; OPEN @c`,
		`CREATE PROCEDURE routines.logs @note NVARCHAR(100) AS INSERT INTO routines.log (note) VALUES (@note)`,
		`CREATE PROCEDURE routines.hidden @a INT WITH ENCRYPTION AS SELECT @a AS a`,
		`CREATE PROCEDURE routines.sleeps AS WAITFOR DELAY '00:00:20'`,
		`CREATE FUNCTION routines.scalar(@a NVARCHAR(50), @b INT = 4) RETURNS NVARCHAR(100) AS BEGIN RETURN @a + CAST(@b AS NVARCHAR(10)) END`,
		`CREATE FUNCTION routines.inline(@n INT) RETURNS TABLE AS RETURN (SELECT value AS i, N'row ' + CAST(value AS NVARCHAR(10)) AS t FROM (VALUES (1), (2), (3)) v (value) WHERE value <= @n)`,
		`CREATE FUNCTION routines.multi() RETURNS @out TABLE (i INT, d DECIMAL(5, 1)) AS BEGIN INSERT INTO @out VALUES (1, 2.5); RETURN END`,
		`CREATE FUNCTION routines.divides(@by INT) RETURNS INT AS BEGIN RETURN 1 / @by END`,
		`CREATE FUNCTION routines.divided(@by INT) RETURNS TABLE AS RETURN (SELECT 1 / @by AS i)`,
		`CREATE PROCEDURE routines.was AS SELECT 1 AS one`,
		`EXEC sp_rename 'routines.was', 'renamed'`,
	)
	return db
}

func logged(t *testing.T, db *DB) uint64 {
	t.Helper()
	n, err := db.Count(t.Context(), "routines", "log", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRoutines(t *testing.T) { eachServer(t, testRoutines) }

func testRoutines(t *testing.T, year, url string) {
	db := routinesDB(t, url)
	routine := func(t *testing.T, id string) *dbselectv1.RoutineDetails {
		t.Helper()
		return enginetest.RoutineByID(t, db, "routines", id)
	}
	clear := func(t *testing.T) {
		t.Helper()
		if _, err := db.db.ExecContext(t.Context(), "TRUNCATE TABLE routines.log"); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("read", func(t *testing.T) {
		catalog, err := db.Catalog(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		all, err := db.Routines(t.Context(), "routines")
		if err != nil {
			t.Fatal(err)
		}
		at := slices.IndexFunc(catalog, func(s *dbselectv1.Schema) bool { return s.GetName() == "routines" })
		listed := catalog[at].GetRoutines()
		if len(listed) != len(all) || len(all) != 17 {
			t.Errorf("the catalog lists %d routines, and %d were read", len(listed), len(all))
		}
		for _, r := range listed {
			one, err := db.Routine(t.Context(), "routines", r.GetId())
			if err != nil {
				t.Errorf("%s: %v", r.GetId(), err)
				continue
			}
			if !proto.Equal(one, routine(t, r.GetId())) {
				t.Errorf("read alone it is %v", one)
			}
		}
		for _, id := range []string{"none", ""} {
			if _, err := db.Routine(t.Context(), "routines", id); !errors.Is(err, engine.ErrRoutineNotFound) {
				t.Errorf("a routine that is not there: %v", err)
			}
		}
		r := routine(t, "add a]b")
		if !strings.HasPrefix(r.GetSource(), "-- adds two, a PROCEDURE\nCREATE PROCEDURE routines.[add a]]b]") || !strings.Contains(r.GetSource(), "/* sums */") ||
			r.GetComment() != "it's a sum" || r.GetKind() != dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE {
			t.Errorf("it is %v", r)
		}
		a := r.GetArguments()
		if a[0].GetHasDefault() || a[0].GetName() != "@a" || a[1].GetDefaultValue() != "10" || a[1].GetMode() != dbselectv1.ArgumentMode_ARGUMENT_MODE_IN ||
			a[2].GetMode() != dbselectv1.ArgumentMode_ARGUMENT_MODE_INOUT || a[2].GetDefaultValue() != "0" {
			t.Errorf("it takes %v", a)
		}
		if a := routine(t, "types").GetArguments(); a[7].GetDataType() != "[routines].[a phone]" || a[7].GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT || a[1].GetDataType() != "decimal(10,2)" {
			t.Errorf("types takes %v", a)
		}
		if r := routine(t, "hidden"); r.GetSource() != "" || !strings.Contains(r.GetUnreadable(), "encrypted") || r.GetUneditable() == "" {
			t.Errorf("the encrypted one is %v", r)
		}
		if got := routine(t, "inline").GetReturnType(); got != "TABLE(i int, t nvarchar(14))" {
			t.Errorf("inline returns %s", got)
		}
		if got := routine(t, "scalar").GetReturnType(); got != "nvarchar(100)" {
			t.Errorf("scalar returns %s", got)
		}
		if got := routine(t, "renamed").GetSource(); got != "CREATE PROCEDURE [routines].[renamed] AS SELECT 1 AS one" {
			t.Errorf("a renamed one's source is %s", got)
		}
	})

	t.Run("unreadable", func(t *testing.T) {
		if _, err := db.db.ExecContext(t.Context(), "GRANT EXECUTE ON routines.[add a]]b] TO dbselect_plain"); err != nil {
			t.Fatal(err)
		}
		plain := openAs(t, url, "dbselect_plain")
		r := enginetest.RoutineByID(t, plain, "routines", "add a]b")
		if r.GetSource() != "" || !strings.Contains(r.GetUnreadable(), "VIEW DEFINITION") || len(r.GetArguments()) != 3 {
			t.Errorf("it is %v", r)
		}
		ran := enginetest.MustCall(t, plain, r, map[int]string{0: "1", 1: "2", 2: "3"})
		if ran.Outputs["@sum"] != "6" {
			t.Errorf("it returned %q", ran.Outputs)
		}
	})

	t.Run("run", func(t *testing.T) {
		for name, tt := range map[string]struct {
			id       string
			values   map[int]string
			output   map[string]string
			unshown  bool
			results  []string
			messages []string
			logged   uint64
		}{
			"defaults":       {id: "add a]b", values: map[int]string{0: "1"}, output: map[string]string{"": "7", "@sum": "11"}},
			"values":         {id: "add a]b", values: map[int]string{0: "1", 1: "2", 2: "3"}, output: map[string]string{"": "7", "@sum": "6"}},
			"NULL":           {id: "add a]b", values: map[int]string{0: "1", 1: "2", 2: enginetest.Null}, output: map[string]string{"": "7", "@sum": "1003"}},
			"a bare default": {id: "types", output: map[string]string{"": "0", "@i": enginetest.Null, "@d": enginetest.Null, "@at": enginetest.Null, "@s": enginetest.Null, "@v": enginetest.Null, "@on": enginetest.Null, "@id": enginetest.Null, "@phone": enginetest.Null, "@x": enginetest.Null, "@f": enginetest.Null, "@day": enginetest.Null, "@word": "abc"}},
			"every type": {
				id: "types",
				values: map[int]string{
					0: "9007199254740993", 1: "1.25", 2: "2026-01-02 03:04:05.678", 3: "Olé 日本 '; DROP TABLE routines.log; --", 4: `\x00ab`, 5: "0",
					6: "0E984725-C51C-4BF4-9960-E1C80E27ABA0", 7: "555", 8: "<a>1</a>", 9: "0.1", 10: "2026-02-03", 11: "w",
				},
				output: map[string]string{
					"": "0", "@i": "9007199254740994", "@d": "2.50", "@at": "2026-01-02 03:05:05.678", "@s": "Olé 日本 '; DROP TABLE routines.log; --!", "@v": `\x00abff`, "@on": "1",
					"@id": "0E984725-C51C-4BF4-9960-E1C80E27ABA0", "@phone": "5550", "@x": "<a>1</a>", "@f": "0.1", "@day": "2026-02-03", "@word": "w",
				},
			},
			"several results":  {id: "several", values: map[int]string{0: "2"}, output: map[string]string{"": "0"}, results: []string{"1\n2", "ONE|0\nTWO|0"}, messages: []string{"begins", "nearly 5"}, logged: 2},
			"a table argument": {id: "takes_table", output: map[string]string{"": "0"}, results: []string{"3"}},
			"a cursor":         {id: "gives_cursor", output: map[string]string{"": "0"}, unshown: true},
			"not spliced":      {id: "logs", values: map[int]string{0: "'); DROP TABLE routines.log; --"}, output: map[string]string{"": "0"}, logged: 1},
			"encrypted":        {id: "hidden", values: map[int]string{0: "5"}, output: map[string]string{"": "0"}, results: []string{"5"}},
			"a scalar":         {id: "scalar", values: map[int]string{0: "x"}, output: map[string]string{"": "x4"}},
			"a scalar's both":  {id: "scalar", values: map[int]string{0: "x", 1: enginetest.Null}, output: map[string]string{"": enginetest.Null}},
			"a table":          {id: "inline", values: map[int]string{0: "2"}, results: []string{"1|row 1\n2|row 2"}},
			"a table variable": {id: "multi", results: []string{"1|2.5"}},
		} {
			t.Run(name, func(t *testing.T) {
				clear(t)
				ran := enginetest.MustCall(t, db, routine(t, tt.id), tt.values)
				for name, want := range tt.output {
					if got, ok := ran.Outputs[name]; !ok || got != want {
						t.Errorf("%q is %q, want %q", name, got, want)
					}
				}
				if len(ran.Outputs) != len(tt.output) || len(ran.Results) != len(tt.results) || (len(ran.Unshown) > 0) != tt.unshown {
					t.Errorf("outputs %q, unshown %q, and results %q", ran.Outputs, ran.Unshown, ran.Results)
				}
				for i, want := range tt.results {
					if got := ran.Rows(i); got != want {
						t.Errorf("result %d is %q, want %q", i, got, want)
					}
				}
				if !slices.Equal(ran.Messages, tt.messages) {
					t.Errorf("messages %q", ran.Messages)
				}
				if n := logged(t, db); n != tt.logged {
					t.Errorf("the log has %d rows, want %d", n, tt.logged)
				}
			})
		}
	})

	t.Run("rarer types", func(t *testing.T) {
		create := `CREATE PROCEDURE routines.rarer @t TEXT, @n NTEXT, @b IMAGE, @h HIERARCHYID OUTPUT, @g GEOGRAPHY OUTPUT, @sv SQL_VARIANT OUTPUT, @m MONEY OUTPUT, @dt DATETIME OUTPUT, @o DATETIMEOFFSET(0) OUTPUT, @tm TIME(0) OUTPUT AS
SELECT CAST(@t AS VARCHAR(MAX)) AS t, CAST(@n AS NVARCHAR(MAX)) AS n, CAST(@b AS VARBINARY(MAX)) AS b, @h.ToString() AS h, @g.ToString() AS g`
		values := map[int]string{0: "a", 1: "é", 2: `\x01`, 3: "/1/", 4: "POINT (1 2)", 5: "v", 6: "1.5", 7: "2026-01-02 03:04:05", 8: "2026-01-02 03:04:05 +02:00", 9: "03:04:05"}
		output := map[string]string{"@sv": "v", "@m": "1.5000", "@dt": "2026-01-02 03:04:05.000", "@o": "2026-01-02 03:04:05 +02:00", "@tm": "03:04:05", "@h": "/1/", "@g": "POINT (1 2)"}
		if year == "2025" {
			create = strings.Replace(create, " AS\nSELECT", ", @j JSON OUTPUT, @v VECTOR(3) OUTPUT AS\nSELECT", 1)
			values[10], values[11] = `{"a":1}`, "[1,2,3]"
			output["@j"], output["@v"] = `{"a":1}`, "[1.0000000e+000,2.0000000e+000,3.0000000e+000]"
		}
		if _, err := db.db.ExecContext(t.Context(), create); err != nil {
			t.Fatal(err)
		}
		r := routine(t, "rarer")
		ran := enginetest.MustCall(t, db, r, values)
		if got := ran.Rows(0); got != `a|é|\x01|/1/|POINT (1 2)` {
			t.Errorf("it read %q", got)
		}
		for name, want := range output {
			if ran.Outputs[name] != want {
				t.Errorf("%s is %q, want %q", name, ran.Outputs[name], want)
			}
		}
	})

	t.Run("many messages", func(t *testing.T) {
		ran := enginetest.MustCall(t, db, routine(t, "talks"), nil)
		if len(ran.Messages) != 200 || ran.Messages[199] != "line 200" || ran.Rows(0) != "1" || ran.Rows(1) != "2" {
			t.Errorf("%d messages, results %q", len(ran.Messages), ran.Results)
		}
	})

	t.Run("rows kept", func(t *testing.T) {
		ran, err := enginetest.CallRoutine(t, db, routine(t, "inline"), 2, map[int]string{0: "3"})
		if err != nil || ran.Rows(0) != "1|row 1\n2|row 2" || !slices.Equal(ran.Capped, []bool{true}) {
			t.Errorf("%v, %q capped %v", err, ran.Results, ran.Capped)
		}
	})

	t.Run("refused", func(t *testing.T) {
		clear(t)
		ran, err := enginetest.CallRoutine(t, db, routine(t, "fails"), 10, nil)
		if err != nil || ran.Refused.GetCode() != "515" || !strings.Contains(ran.Refused.GetDetail(), "routines.fails at line 5") {
			t.Errorf("%v, %v", err, ran.Refused)
		}
		if !slices.Contains(ran.Messages, "Msg 50001: no such luck") || ran.Messages[0] != "before" {
			t.Errorf("messages %q", ran.Messages)
		}
		if n := logged(t, db); n != 1 {
			t.Errorf("the log has %d rows", n)
		}
		for _, id := range []string{"divides", "divided"} {
			ran, err := enginetest.CallRoutine(t, db, routine(t, id), 10, map[int]string{0: "0"})
			if err != nil || ran.Refused.GetCode() != "8134" || len(ran.Outputs) != 0 {
				t.Errorf("%s: %v, %v, %q", id, err, ran.Refused, ran.Outputs)
			}
		}
		clear(t)
		// A number too long for its type ends its statement alone, where a word ends the batch.
		for _, call := range []struct {
			id     string
			values map[int]string
			code   string
		}{
			{id: "add a]b", values: map[int]string{0: "one"}, code: "245"},
			{id: "types", values: map[int]string{1: "one"}, code: "8114"},
			{id: "types", values: map[int]string{1: "99999999999999"}, code: "8115"},
		} {
			ran, err := enginetest.CallRoutine(t, db, routine(t, call.id), 10, call.values)
			if err != nil || ran.Refused.GetCode() != call.code || len(ran.Outputs) != 0 || len(ran.Messages) != 0 {
				t.Errorf("%s ran on %v: %v, %v, %q, %q", call.id, call.values, err, ran.Refused, ran.Outputs, ran.Messages)
			}
		}
		if n := logged(t, db); n != 0 {
			t.Errorf("a call with a value of the wrong type wrote %d rows", n)
		}
		ran, err = enginetest.CallRoutine(t, db, routine(t, "leaves_open"), 10, nil)
		if err != nil || ran.Refused.GetCode() != "266" {
			t.Errorf("a transaction left open: %v, %v", err, ran.Refused)
		}
		if n := logged(t, db); n != 0 {
			t.Errorf("a transaction left open wrote %d rows", n)
		}
		if _, err := enginetest.CallRoutine(t, db, routine(t, "several"), 10, nil); err == nil {
			t.Error("a missing value was sent")
		}
		plain := openAs(t, url, "dbselect_plain")
		ran, err = enginetest.CallRoutine(t, plain, routine(t, "logs"), 10, map[int]string{0: "x"})
		if err != nil || ran.Refused.GetCode() != "229" {
			t.Errorf("a login without EXECUTE: %v, %v", err, ran.Refused)
		}
	})

	t.Run("cancel", func(t *testing.T) {
		enginetest.CancelRoutine(t, db, routine(t, "sleeps"))
	})
}

func TestAlterRoutine(t *testing.T) { eachServer(t, testAlterRoutine) }

func testAlterRoutine(t *testing.T, _, url string) {
	db := routinesDB(t, url)
	replace := func(old, new string) func(string) string {
		return func(source string) string {
			t.Helper()
			if !strings.Contains(source, old) {
				t.Errorf("%q is not in %s", old, source)
			}
			return strings.Replace(source, old, new, 1)
		}
	}
	if _, err := db.db.ExecContext(t.Context(), "GRANT EXECUTE ON routines.[add a]]b] TO dbselect_plain"); err != nil {
		t.Fatal(err)
	}

	t.Run("in place", func(t *testing.T) {
		plan, err := enginetest.SaveRoutine(t, db, "routines", "add a]b", routineSource, func(s string) string {
			return replace("@sum = @a + @b", "@sum = 100 + @a + @b")(s) + "\nGO\n"
		})
		if err != nil || len(plan.Statements) != 1 || len(plan.Setup) != 0 || len(plan.Warnings) != 0 || plan.Drops || plan.ID != "add a]b" {
			t.Fatalf("%v: %v", err, plan)
		}
		r := enginetest.RoutineByID(t, db, "routines", "add a]b")
		if r.GetComment() != "it's a sum" || !strings.HasPrefix(r.GetSource(), "-- adds two") || strings.Contains(r.GetSource(), "GO") {
			t.Errorf("it is %v", r)
		}
		// The grant is what lets this login run it.
		if ran := enginetest.MustCall(t, openAs(t, url, "dbselect_plain"), r, map[int]string{0: "1"}); ran.Outputs["@sum"] != "111" {
			t.Errorf("it returned %q", ran.Outputs)
		}
	})

	t.Run("its settings", func(t *testing.T) {
		if err := db.Alone(t.Context(), func(conn *sql.Conn) error {
			for _, st := range []string{"SET ANSI_NULLS OFF", "SET QUOTED_IDENTIFIER OFF", `CREATE PROCEDURE routines.old_ways AS SELECT CASE WHEN NULL = NULL THEN "yes" ELSE 'no' END AS answer`} {
				if _, err := conn.ExecContext(t.Context(), st); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		plan, err := enginetest.SaveRoutine(t, db, "routines", "old_ways", routineSource, replace(`"yes"`, `"YES"`))
		if err != nil || len(plan.Setup) != 2 {
			t.Fatalf("%v: %v", err, plan)
		}
		if ran := enginetest.MustCall(t, db, enginetest.RoutineByID(t, db, "routines", "old_ways"), nil); ran.Rows(0) != "YES" {
			t.Errorf("it returned %q", ran.Results)
		}
	})

	t.Run("a function", func(t *testing.T) {
		if _, err := enginetest.SaveRoutine(t, db, "routines", "inline", routineSource, replace("(@n INT)", "(@n INT, @from INT = 2)")); err != nil {
			t.Fatal(err)
		}
		if r := enginetest.RoutineByID(t, db, "routines", "inline"); len(r.GetArguments()) != 2 || r.GetArguments()[1].GetDefaultValue() != "2" {
			t.Errorf("it is %v", r)
		}
	})

	t.Run("a renamed one", func(t *testing.T) {
		if _, err := enginetest.SaveRoutine(t, db, "routines", "renamed", routineSource, replace("1 AS one", "2 AS two")); err != nil {
			t.Fatal(err)
		}
		if ran := enginetest.MustCall(t, db, enginetest.RoutineByID(t, db, "routines", "renamed"), nil); ran.Rows(0) != "2" {
			t.Errorf("it returned %q", ran.Results)
		}
	})

	t.Run("loses nothing", func(t *testing.T) {
		for name, tt := range map[string]struct {
			id     string
			change func(string) string
			want   string
			line   int
		}{
			"a syntax error":    {id: "add a]b", change: replace("SET @sum", "SETT @sum"), want: "Incorrect syntax near", line: 4},
			"an unknown column": {id: "logs", change: replace("(note)", "(nothing)"), want: "Invalid column name", line: 1},
			"another kind":      {id: "logs", change: replace("PROCEDURE", "FUNCTION"), want: "the source makes a function"},
			"another name":      {id: "logs", change: replace("logs", "others"), want: "run it in a query tab"},
			"another schema":    {id: "logs", change: replace("routines.logs", "dbo.logs"), want: "run it in a query tab"},
			"two batches":       {id: "logs", change: func(s string) string { return s + "\nGO\nDROP TABLE routines.log" }, want: "nothing after a GO"},
			"no statement":      {id: "logs", change: func(string) string { return "-- nothing" }, want: "the source is one"},
			"another function": {id: "scalar", change: func(string) string {
				return "CREATE FUNCTION routines.scalar() RETURNS TABLE AS RETURN (SELECT 1 AS i)"
			}, want: "incompatible object type"},
		} {
			t.Run(name, func(t *testing.T) {
				before, err := db.Routines(t.Context(), "routines")
				if err != nil {
					t.Fatal(err)
				}
				_, err = enginetest.SaveRoutine(t, db, "routines", tt.id, routineSource, tt.change)
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("%v, want %q", err, tt.want)
				}
				if refused, ok := errors.AsType[*engine.RoutineRefused](err); tt.line > 0 && (!ok || refused.Line != tt.line) {
					t.Errorf("%v is at line %d, want %d", err, refused.Line, tt.line)
				}
				after, err := db.Routines(t.Context(), "routines")
				if err != nil || !slices.EqualFunc(before, after, func(a, b *dbselectv1.RoutineDetails) bool { return proto.Equal(a, b) }) {
					t.Errorf("a refused save changed the routines: %v", err)
				}
				if _, err := db.Count(t.Context(), "routines", "log", nil, ""); err != nil {
					t.Error(err)
				}
			})
		}
		_, err := enginetest.SaveRoutine(t, openAs(t, url, "dbselect"), "routines", "logs", routineSource, func(s string) string { return s })
		if err != nil {
			t.Errorf("the source as it is: %v", err)
		}
	})
}
