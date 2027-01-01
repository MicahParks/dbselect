package postgres

import (
	"context"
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

func routinesDB(t *testing.T, url string) engine.DB {
	t.Helper()
	if serverOf(url).pooler {
		t.Skip("the server's own run covers routines")
	}
	db := testDB(t, url).wrap()
	drop := []string{"DROP SCHEMA IF EXISTS routines CASCADE", "DROP OWNED BY routines_reader", "DROP ROLE IF EXISTS routines_reader", "DROP ROLE IF EXISTS routines_owner"}
	enginetest.Try(t, db, drop...)
	t.Cleanup(func() { enginetest.Try(t, db, drop...) })
	enginetest.Exec(t, db,
		"CREATE ROLE routines_reader LOGIN PASSWORD 'routines_reader'",
		"CREATE ROLE routines_owner",
		"CREATE SCHEMA routines",
		"GRANT USAGE ON SCHEMA routines TO routines_reader",
		"GRANT USAGE, CREATE ON SCHEMA routines TO routines_owner",
		"CREATE TYPE routines.mood AS ENUM ('sad', 'ok')",
		"CREATE TABLE routines.log (note text)",
		`-- adds two
CREATE FUNCTION routines.add_it(a int, b int DEFAULT 10) RETURNS int LANGUAGE sql AS $$ SELECT a + b /* sums; */ $$`,
		"COMMENT ON FUNCTION routines.add_it(int, int) IS 'it''s a sum'",
		`CREATE FUNCTION routines.add_it(a text, b text) RETURNS text LANGUAGE sql AS $$ SELECT a || '-' || COALESCE(b, 'null') $$`,
		`CREATE FUNCTION routines."Odd "" Name"("An arg" numeric, INOUT total numeric, OUT m routines.mood) LANGUAGE plpgsql AS $$
BEGIN
  RAISE NOTICE 'adding %', "An arg";
  RAISE WARNING 'careful';
  total := total + "An arg";
  m := 'ok';
END $$`,
		`CREATE FUNCTION routines.rows_of(n int) RETURNS TABLE (i int, t text) LANGUAGE sql AS $$ SELECT g, 'row ' || g FROM generate_series(1, n) g $$`,
		`CREATE FUNCTION routines.cursors(n int) RETURNS SETOF refcursor LANGUAGE plpgsql AS $$
DECLARE one refcursor := 'one'; two refcursor := 'the "two"';
BEGIN
  OPEN one FOR SELECT g AS i FROM generate_series(1, n) g; RETURN NEXT one;
  OPEN two FOR SELECT 'x' AS t; RETURN NEXT two;
END $$`,
		`CREATE FUNCTION routines.a_record() RETURNS record LANGUAGE sql AS $$ SELECT 1, 'a' $$`,
		`CREATE FUNCTION routines.mood_of(m routines.mood, VARIADIC more int[]) RETURNS bytea LANGUAGE sql AS $$ SELECT decode('00ff', 'hex') $$`,
		`CREATE FUNCTION routines.anything(a anyelement, b int DEFAULT 1) RETURNS anyelement LANGUAGE sql AS $$ SELECT a $$`,
		`CREATE FUNCTION routines.unnamed(int, int DEFAULT 2, int DEFAULT 3) RETURNS int LANGUAGE sql AS $$ SELECT $1 * 100 + $2 * 10 + $3 $$`,
		`CREATE PROCEDURE routines.write_it(note text, OUT n bigint, INOUT at date DEFAULT '2026-01-02') LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO routines.log VALUES (note);
  SELECT count(*) INTO n FROM routines.log;
END $$`,
		`CREATE PROCEDURE routines.commits(note text) LANGUAGE plpgsql AS $$
BEGIN INSERT INTO routines.log VALUES (note); COMMIT; INSERT INTO routines.log VALUES (note || '2'); END $$`,
		`CREATE FUNCTION routines.fails() RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO routines.log VALUES ('lost');
  RAISE EXCEPTION 'no such luck' USING HINT = 'try again';
END $$`,
		`CREATE FUNCTION routines.trg() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$`,
		`CREATE AGGREGATE routines.total(int) (SFUNC = int4pl, STYPE = int, INITCOND = '0')`,
	)
	return db
}

func TestRoutines(t *testing.T) { eachServer(t, testRoutines) }

func testRoutines(t *testing.T, url string) {
	db := routinesDB(t, url)
	routine := func(t *testing.T, id string) *dbselectv1.RoutineDetails {
		return enginetest.RoutineByID(t, db, "routines", id)
	}
	catalog, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	all, err := db.(engine.RoutineReader).Routines(t.Context(), "routines")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range catalog {
		if s.GetName() != "routines" {
			continue
		}
		if len(s.GetRoutines()) != len(all) {
			t.Errorf("the catalog lists %d routines, and %d were read", len(s.GetRoutines()), len(all))
		}
		for _, r := range s.GetRoutines() {
			one, err := db.(engine.RoutineReader).Routine(t.Context(), "routines", r.GetId())
			if err != nil {
				t.Errorf("%s: %v", r.GetId(), err)
				continue
			}
			if read := routine(t, r.GetId()); !proto.Equal(one, read) {
				t.Errorf("read alone it is %v, and with its schema %v", one, read)
			}
		}
	}
	if _, err := db.(engine.RoutineReader).Routine(t.Context(), "routines", "add_it(date)"); !errors.Is(err, engine.ErrRoutineNotFound) {
		t.Errorf("a routine that is not there: %v", err)
	}

	r := routine(t, "add_it(integer, integer)")
	if !strings.HasPrefix(r.GetSource(), "CREATE OR REPLACE FUNCTION routines.add_it(a integer, b integer DEFAULT 10)") || !strings.Contains(r.GetSource(), "/* sums; */") ||
		r.GetComment() != "it's a sum" || r.GetLanguage() != "sql" || r.GetReturnType() != "integer" || r.GetKind() != dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION {
		t.Errorf("add_it is %v", r)
	}
	if b := r.GetArguments()[1]; b.GetName() != "b" || !b.GetHasDefault() || b.GetDefaultValue() != "10" || b.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER {
		t.Errorf("b is %v", b)
	}
	if m := routine(t, "mood_of(routines.mood, integer[])").GetArguments(); !slices.Equal(m[0].GetEnumLabels(), []string{"sad", "ok"}) || !m[1].GetVariadic() {
		t.Errorf("mood_of takes %v", m)
	}
	if a := routine(t, "total(integer)"); a.GetSource() != "" || a.GetUnreadable() == "" || a.GetUnrunnable() == "" {
		t.Errorf("the aggregate is %v", a)
	}
	if a := routine(t, "trg()"); a.GetUnrunnable() == "" || a.GetUnreadable() != "" {
		t.Errorf("the trigger's function is %v", a)
	}

	t.Run("run", func(t *testing.T) {
		for name, tt := range map[string]struct {
			id      string
			values  map[int]string
			output  map[string]string
			results []string
		}{
			"a default":        {id: "add_it(integer, integer)", values: map[int]string{0: "1"}, output: map[string]string{"": "11"}},
			"the overload":     {id: "add_it(text, text)", values: map[int]string{0: "1", 1: enginetest.Null}, output: map[string]string{"": "1-null"}},
			"not spliced":      {id: "add_it(text, text)", values: map[int]string{0: "'); DROP TABLE routines.log; --", 1: "$1"}, output: map[string]string{"": "'); DROP TABLE routines.log; ---$1"}},
			"a table":          {id: "rows_of(integer)", values: map[int]string{0: "2"}, results: []string{"1|row 1\n2|row 2"}},
			"cursors":          {id: "cursors(integer)", values: map[int]string{0: "2"}, results: []string{"1\n2", "x"}},
			"a record":         {id: "a_record()", output: map[string]string{"": "(1,a)"}},
			"an enum":          {id: "mood_of(routines.mood, integer[])", values: map[int]string{0: "sad", 1: "{1,2}"}, output: map[string]string{"": `\x00ff`}},
			"any type":         {id: "anything(anyelement, integer)", values: map[int]string{0: "x"}, output: map[string]string{"": "x"}},
			"unnamed":          {id: "unnamed(integer, integer, integer)", values: map[int]string{0: "1", 1: "9"}, output: map[string]string{"": "193"}},
			"a procedure":      {id: "write_it(text, date)", values: map[int]string{0: "a"}, output: map[string]string{"n": "1", "at": "2026-01-02"}},
			"commits":          {id: "commits(text)", values: map[int]string{0: "c"}},
			"a quoted routine": {id: `Odd " Name(numeric, numeric)`, values: map[int]string{0: "1.5", 1: "2"}, output: map[string]string{"total": "3.5", "m": "ok"}},
		} {
			t.Run(name, func(t *testing.T) {
				enginetest.Exec(t, db, "TRUNCATE routines.log")
				ran := enginetest.MustCall(t, db, routine(t, tt.id), tt.values)
				for name, want := range tt.output {
					if got, ok := ran.Outputs[name]; !ok || got != want {
						t.Errorf("%q is %q, want %q", name, ran.Outputs, want)
					}
				}
				if len(ran.Outputs) != len(tt.output) || len(ran.Results) != len(tt.results) {
					t.Errorf("outputs %q and results %q", ran.Outputs, ran.Results)
				}
				for i, want := range tt.results {
					if got := ran.Rows(i); got != want {
						t.Errorf("result %d is %q, want %q", i, got, want)
					}
				}
				if name == "a quoted routine" && !slices.Equal(ran.Messages, []string{"adding 1.5", "WARNING: careful"}) {
					t.Errorf("messages %q", ran.Messages)
				}
				if name == "commits" || name == "a procedure" {
					if n := count(t, db, "log"); n != map[string]uint64{"commits": 2, "a procedure": 1}[name] {
						t.Errorf("the log has %d rows", n)
					}
				}
			})
		}
	})

	t.Run("rows kept", func(t *testing.T) {
		ran, err := enginetest.CallRoutine(t, db, routine(t, "cursors(integer)"), 2, map[int]string{0: "5"})
		if err != nil || ran.Rows(0) != "1\n2" || !slices.Equal(ran.Capped, []bool{true, false}) {
			t.Errorf("%v, %q capped %v", err, ran.Results, ran.Capped)
		}
	})

	t.Run("refused", func(t *testing.T) {
		enginetest.Exec(t, db, "TRUNCATE routines.log")
		ran, err := enginetest.CallRoutine(t, db, routine(t, "fails()"), 10, nil)
		if err != nil || ran.Refused.GetMessage() != "no such luck" || ran.Refused.GetHint() != "try again" || !strings.Contains(ran.Refused.GetWhere(), "line 4") {
			t.Errorf("%v, %v", err, ran.Refused)
		}
		if n := count(t, db, "log"); n != 0 {
			t.Errorf("a refused run kept %d rows", n)
		}
		ran, err = enginetest.CallRoutine(t, db, routine(t, "add_it(integer, integer)"), 10, map[int]string{0: "one"})
		if err != nil || ran.Refused.GetCode() != "22P02" {
			t.Errorf("a value that is no integer: %v, %v", err, ran.Refused)
		}
		if _, err = enginetest.CallRoutine(t, db, routine(t, "trg()"), 10, nil); err == nil {
			t.Error("a trigger's function ran")
		}
		if _, err = enginetest.CallRoutine(t, db, routine(t, "unnamed(integer, integer, integer)"), 10, map[int]string{0: "1", 2: "3"}); err == nil {
			t.Error("a value after a default with no name was sent")
		}
	})

	t.Run("read-only", func(t *testing.T) {
		enginetest.Exec(t, db, "TRUNCATE routines.log")
		readOnly, err := Driver{}.Open(t.Context(), engine.Params{URL: url, ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer readOnly.Close()
		enginetest.Exec(t, db, `CREATE OR REPLACE PROCEDURE routines.escapes() LANGUAGE plpgsql AS $$
BEGIN COMMIT; SET TRANSACTION READ WRITE; INSERT INTO routines.log VALUES ('escaped'); END $$`,
			`CREATE OR REPLACE FUNCTION routines.sets() RETURNS void LANGUAGE plpgsql AS $$
BEGIN PERFORM set_config('default_transaction_read_only', 'off', false); INSERT INTO routines.log VALUES ('set'); END $$`)
		for id, values := range map[string]map[int]string{
			"write_it(text, date)": {0: "a"},
			"commits(text)":        {0: "a"},
			"escapes()":            nil,
			"sets()":               nil,
		} {
			ran, err := enginetest.CallRoutine(t, readOnly, routine(t, id), 10, values)
			if err != nil || ran.Refused == nil {
				t.Errorf("%s ran: %v, %q", id, err, ran.Outputs)
			}
		}
		if n := count(t, db, "log"); n != 0 {
			t.Errorf("a read-only connection wrote %d rows", n)
		}
		if ran := enginetest.MustCall(t, readOnly, routine(t, "cursors(integer)"), map[int]string{0: "1"}); ran.Rows(1) != "x" {
			t.Errorf("a read-only connection read %q", ran.Results)
		}
	})

	t.Run("cancel", func(t *testing.T) {
		enginetest.Exec(t, db, `CREATE OR REPLACE FUNCTION routines.sleeps() RETURNS void LANGUAGE sql AS $$ SELECT pg_sleep(20) $$`)
		enginetest.CancelRoutine(t, db, routine(t, "sleeps()"))
	})
}

func count(t *testing.T, db engine.DB, name string) uint64 {
	t.Helper()
	n, err := db.Count(t.Context(), "routines", name, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAlterRoutine(t *testing.T) { eachServer(t, testAlterRoutine) }

func testAlterRoutine(t *testing.T, url string) {
	db := routinesDB(t, url)
	routine := func(t *testing.T, id string) *dbselectv1.RoutineDetails {
		return enginetest.RoutineByID(t, db, "routines", id)
	}
	replace := func(old, new string) func(string) string {
		return func(source string) string {
			if !strings.Contains(source, old) {
				t.Errorf("%q is not in %s", old, source)
			}
			return strings.Replace(source, old, new, 1)
		}
	}
	first := "add_it(integer, integer)"
	enginetest.Exec(t, db,
		"REVOKE ALL ON FUNCTION routines.add_it(int, int) FROM PUBLIC",
		"GRANT EXECUTE ON FUNCTION routines.add_it(int, int) TO routines_reader WITH GRANT OPTION",
		"ALTER FUNCTION routines.add_it(int, int) OWNER TO routines_owner",
	)
	const access = `SELECT p.proowner::regrole::text || ' ' || p.proacl::text FROM pg_proc p WHERE p.proname = 'add_it' AND p.pronargs = %d AND p.proargtypes[0] = 'int'::regtype`
	accessOf := func(t *testing.T, args string) string {
		t.Helper()
		var text string
		if err := db.(*PostgreSQL).pool.QueryRow(t.Context(), strings.Replace(access, "%d", args, 1)).Scan(&text); err != nil {
			t.Fatal(err)
		}
		return text
	}
	was := accessOf(t, "2")

	t.Run("in place", func(t *testing.T) {
		plan, err := enginetest.SaveRoutine(t, db, "routines", first, routineSource, func(s string) string {
			return "-- a comment before it\n" + replace("a + b", "a + b + 100")(s)
		})
		if err != nil || len(plan.Statements) != 1 || len(plan.Warnings) != 0 || plan.ID != first {
			t.Fatalf("%v: %v", err, plan)
		}
		if ran := enginetest.MustCall(t, db, routine(t, first), map[int]string{0: "1"}); ran.Outputs[""] != "111" {
			t.Errorf("it returns %q", ran.Outputs)
		}
		if now := accessOf(t, "2"); now != was {
			t.Errorf("the owner and grants were %s and are %s", was, now)
		}
	})

	t.Run("another signature", func(t *testing.T) {
		before := len(readAll(t, db))
		plan, err := enginetest.SaveRoutine(t, db, "routines", first, routineSource, replace("b integer DEFAULT 10", "b integer DEFAULT 10, c integer DEFAULT 5"))
		if err != nil || plan.ID != "add_it(integer, integer, integer)" || len(plan.Warnings) != 1 || !strings.HasPrefix(plan.Statements[0].SQL, "DROP FUNCTION") {
			t.Fatalf("%v: %v", err, plan)
		}
		if now := accessOf(t, "3"); now != was {
			t.Errorf("the owner and grants were %s and are %s", was, now)
		}
		if after := len(readAll(t, db)); after != before {
			t.Errorf("there were %d routines and are %d", before, after)
		}
		if c := routine(t, plan.ID).GetComment(); c != "it's a sum" {
			t.Errorf("the comment is %q", c)
		}
	})

	t.Run("another result", func(t *testing.T) {
		plan, err := enginetest.SaveRoutine(t, db, "routines", "rows_of(integer)", routineSource, replace("TABLE(i integer, t text)", "TABLE(i integer, label text)"))
		if err != nil || len(plan.Statements) != 2 {
			t.Fatalf("%v: %v", err, plan)
		}
	})

	t.Run("loses nothing", func(t *testing.T) {
		enginetest.Exec(t, db, "CREATE VIEW routines.uses AS SELECT routines.add_it('a', 'b') AS x")
		for name, tt := range map[string]struct {
			id     string
			change func(string) string
			want   string
		}{
			"a syntax error":   {id: "add_it(text, text)", change: replace("SELECT", "SELEKT"), want: "syntax error"},
			"a dependent":      {id: "add_it(text, text)", change: replace("b text", "b text, c text"), want: "other objects depend on it"},
			"another overload": {id: "add_it(text, text)", change: replace("a text, b text", "a integer, b integer, c integer"), want: ""},
			"another name":     {id: "anything(anyelement, integer)", change: replace("anything", "other"), want: "run it in a query tab"},
			"another kind":     {id: "commits(text)", change: replace("PROCEDURE", "FUNCTION"), want: "the source makes a function"},
			"two statements":   {id: "commits(text)", change: func(s string) string { return s + "; DROP TABLE routines.log" }, want: "multiple commands"},
			"a remake that refuses": {id: "unnamed(integer, integer, integer)", change: func(s string) string {
				return strings.Replace(replace("(integer, ", "(integer, integer, ")(s), "SELECT", "SELEKT", 1)
			}, want: "syntax error"},
		} {
			t.Run(name, func(t *testing.T) {
				before := readAll(t, db)
				_, err := enginetest.SaveRoutine(t, db, "routines", tt.id, routineSource, tt.change)
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("%v, want %q", err, tt.want)
				}
				after := readAll(t, db)
				if !slices.EqualFunc(before, after, func(a, b *dbselectv1.RoutineDetails) bool { return proto.Equal(a, b) }) {
					t.Errorf("a refused save changed the routines")
				}
			})
		}
	})

	t.Run("an atomic body", func(t *testing.T) {
		const source = "CREATE FUNCTION routines.atomic(a int) RETURNS int LANGUAGE sql BEGIN ATOMIC INSERT INTO routines.log VALUES ('a;b'); SELECT a; END"
		if _, err := db.(*PostgreSQL).pool.Exec(t.Context(), source); err != nil {
			t.Fatal(err)
		}
		if _, err := enginetest.SaveRoutine(t, db, "routines", "atomic(integer)", routineSource, replace("a;b", "b;c")); err != nil {
			t.Fatal(err)
		}
		if s := routine(t, "atomic(integer)").GetSource(); !strings.Contains(s, "b;c") {
			t.Errorf("it is %s", s)
		}
	})

	t.Run("everyone still runs one never granted, whatever a new one is given", func(t *testing.T) {
		enginetest.Exec(t, db, "GRANT CREATE ON SCHEMA routines TO routines_reader")
		maker := enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "routines_reader", "routines_reader"))
		enginetest.Exec(t, maker,
			"CREATE FUNCTION routines.price(n int) RETURNS int LANGUAGE sql AS 'SELECT n'",
			"ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC",
			"ALTER DEFAULT PRIVILEGES GRANT EXECUTE ON FUNCTIONS TO routines_owner",
		)
		if _, err := enginetest.SaveRoutine(t, maker, "routines", "price(integer)", routineSource, replace("RETURNS integer", "RETURNS bigint")); err != nil {
			t.Fatal(err)
		}
		var others string
		if err := db.(*PostgreSQL).pool.QueryRow(t.Context(), `SELECT string_agg(a.grantee::int::text, ',') FROM pg_proc p, aclexplode(COALESCE(p.proacl, acldefault('f', p.proowner))) a
			WHERE p.oid = 'routines.price(int)'::regprocedure AND a.grantee <> p.proowner`).Scan(&others); err != nil {
			t.Fatal(err)
		}
		// PUBLIC is grantee 0.
		if others != "0" {
			t.Errorf("those who may run it are %s, want everyone and no role by name", others)
		}
	})

	t.Run("a login that may not", func(t *testing.T) {
		reader := enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "routines_reader", "routines_reader"))
		_, err := enginetest.SaveRoutine(t, reader, "routines", "commits(text)", routineSource, replace("INSERT", "insert"))
		if qe := reader.Describe(err); qe.GetCode() != "42501" {
			t.Errorf("it saved: %v", err)
		}
	})
}

func readAll(t *testing.T, db engine.DB) []*dbselectv1.RoutineDetails {
	t.Helper()
	all, err := db.(engine.RoutineReader).Routines(context.WithoutCancel(t.Context()), "routines")
	if err != nil {
		t.Fatal(err)
	}
	return all
}
