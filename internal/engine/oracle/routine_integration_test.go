package oracle

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	routineSchema = "ROUTINES_OWNER"
	routineReader = "ROUTINES_READER"
	routineSource = dbselectv1.RoutinePart_ROUTINE_PART_SOURCE
	routineBody   = dbselectv1.RoutinePart_ROUTINE_PART_BODY
)

// routinesDB makes a schema of routines and returns its owner's database, and that of a login that may run them.
func routinesDB(t *testing.T, s server) (owner, reader engine.DB) {
	t.Helper()
	if s.url() == "" {
		t.Skipf("%s is not set", s.env)
	}
	system := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys"))
	drop := []string{"DROP USER " + routineReader + " CASCADE", "DROP USER " + routineSchema + " CASCADE"}
	enginetest.Try(t, system, drop...)
	t.Cleanup(func() { enginetest.Try(t, system, drop...) })
	enginetest.Exec(t, system,
		"CREATE USER "+routineSchema+" IDENTIFIED BY \""+enginetest.LoginPassword+"\"",
		"GRANT CREATE SESSION, CREATE PROCEDURE, CREATE TABLE, CREATE TYPE, UNLIMITED TABLESPACE TO "+routineSchema,
		"CREATE USER "+routineReader+" IDENTIFIED BY \""+enginetest.LoginPassword+"\"",
		"GRANT CREATE SESSION TO "+routineReader,
	)
	owner = enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), routineSchema, enginetest.LoginPassword))
	reader = enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), routineReader, enginetest.LoginPassword))
	enginetest.Exec(t, owner,
		"CREATE TABLE log (note VARCHAR2(40))",
		"CREATE TABLE notes (note VARCHAR2(40))",
		"CREATE TYPE pair AS OBJECT (a NUMBER, b NUMBER)",
		"CREATE TYPE names AS TABLE OF VARCHAR2(20)",
		`-- adds two
CREATE FUNCTION add_it (a IN NUMBER, b IN NUMBER DEFAULT 10) RETURN NUMBER IS
BEGIN
  RETURN a + b; -- a sum
END;`,
		`CREATE PROCEDURE "Odd Name" ("An arg" IN NUMBER, total IN OUT NUMBER, words OUT VARCHAR2) IS
BEGIN
  DBMS_OUTPUT.PUT_LINE('adding ' || "An arg");
  DBMS_OUTPUT.PUT_LINE('a\b' || CHR(10) || 'c');
  DBMS_OUTPUT.PUT_LINE('');
  total := total + "An arg";
  words := NULL;
END;`,
		`CREATE PACKAGE tools AS
  TYPE rec IS RECORD (a NUMBER, b DATE);
  TYPE list IS TABLE OF NUMBER INDEX BY PLS_INTEGER;
  FUNCTION same (n IN NUMBER) RETURN VARCHAR2;
  FUNCTION same (s IN VARCHAR2) RETURN VARCHAR2;
  FUNCTION same (d IN DATE) RETURN VARCHAR2;
  PROCEDURE records (r OUT rec, l OUT list, n OUT NUMBER);
  PROCEDURE takes (r IN rec);
  PROCEDURE spare (n IN NUMBER, r IN rec DEFAULT NULL);
END;`,
		`CREATE PACKAGE BODY tools AS
  FUNCTION same (n IN NUMBER) RETURN VARCHAR2 IS BEGIN RETURN 'number ' || n; END;
  FUNCTION same (s IN VARCHAR2) RETURN VARCHAR2 IS BEGIN RETURN 'text ' || s; END;
  FUNCTION same (d IN DATE) RETURN VARCHAR2 IS BEGIN RETURN 'date ' || d; END;
  PROCEDURE records (r OUT rec, l OUT list, n OUT NUMBER) IS BEGIN r.a := 1; l(1) := 2; n := 3; END;
  PROCEDURE takes (r IN rec) IS BEGIN NULL; END;
  PROCEDURE spare (n IN NUMBER, r IN rec DEFAULT NULL) IS BEGIN DBMS_OUTPUT.PUT_LINE(n); END;
END;`,
		"CREATE PROCEDURE a_row (r OUT notes%ROWTYPE, n OUT NUMBER) IS BEGIN r.note := 'x'; n := 1; END;",
		"CREATE PACKAGE bare AS answer CONSTANT NUMBER := 42; END;",
		`CREATE PROCEDURE every_type (
  n IN OUT NUMBER, i IN OUT PLS_INTEGER, bf IN OUT BINARY_DOUBLE, v IN OUT VARCHAR2, nv IN OUT NVARCHAR2, c IN OUT CHAR, d IN OUT DATE,
  ts IN OUT TIMESTAMP, tz IN OUT TIMESTAMP WITH TIME ZONE, ds IN OUT INTERVAL DAY TO SECOND, cl IN OUT CLOB, bl IN OUT BLOB,
  r IN OUT RAW, b IN OUT BOOLEAN, x IN OUT XMLTYPE) IS
BEGIN
  v := v || '!'; b := NOT b;
END;`,
		`CREATE FUNCTION long_text (n IN NUMBER) RETURN CLOB IS c CLOB; BEGIN FOR i IN 1 .. n LOOP c := c || RPAD('é', 1000, 'x'); END LOOP; RETURN c; END;`,
		`CREATE FUNCTION long_words RETURN VARCHAR2 IS BEGIN RETURN RPAD('é', 30000, 'x'); END;`,
		`CREATE FUNCTION is_big (n IN NUMBER) RETURN BOOLEAN IS BEGIN RETURN n > 10; END;`,
		`CREATE FUNCTION pair_of (a IN NUMBER) RETURN pair IS BEGIN RETURN pair(a, a); END;`,
		`CREATE PROCEDURE cursors (n IN NUMBER, one OUT SYS_REFCURSOR, two OUT SYS_REFCURSOR, never OUT SYS_REFCURSOR, m OUT NUMBER) IS
BEGIN
  OPEN one FOR SELECT LEVEL AS i, TO_CLOB('row ' || LEVEL) AS t FROM dual CONNECT BY LEVEL <= n;
  OPEN two FOR SELECT 'x' AS t FROM dual;
  m := n;
END;`,
		`CREATE FUNCTION a_cursor RETURN SYS_REFCURSOR IS c SYS_REFCURSOR; BEGIN OPEN c FOR SELECT 1 AS n FROM dual; RETURN c; END;`,
		`CREATE PROCEDURE implicit IS c SYS_REFCURSOR; BEGIN OPEN c FOR SELECT 'implied' AS t FROM dual; DBMS_SQL.RETURN_RESULT(c); END;`,
		`CREATE FUNCTION piped (n IN NUMBER) RETURN names PIPELINED IS BEGIN FOR i IN 1 .. n LOOP PIPE ROW ('row ' || i); END LOOP; END;`,
		"CREATE PROCEDURE write_it (note IN VARCHAR2) IS BEGIN INSERT INTO log VALUES (note); END;",
		`CREATE PROCEDURE commits (note IN VARCHAR2) IS BEGIN INSERT INTO log VALUES (note); COMMIT; INSERT INTO log VALUES (note); END;`,
		`CREATE PROCEDURE escapes IS BEGIN
  EXECUTE IMMEDIATE 'ALTER SESSION SET READ_ONLY = FALSE'; INSERT INTO log VALUES ('escaped'); COMMIT;
END;`,
		`CREATE PROCEDURE fails IS
BEGIN
  DBMS_OUTPUT.PUT_LINE('before');
  INSERT INTO log VALUES ('lost');
  RAISE_APPLICATION_ERROR(-20001, 'no such luck');
END;`,
		"CREATE PROCEDURE sleeps IS n NUMBER; BEGIN SELECT COUNT(*) INTO n FROM all_objects a, all_objects b, all_objects c; END;",
		"BEGIN DBMS_DDL.CREATE_WRAPPED('CREATE PROCEDURE hidden (n IN NUMBER) IS BEGIN NULL; END;'); END;",
		"GRANT EXECUTE ON add_it TO "+routineReader,
		"GRANT EXECUTE ON tools TO "+routineReader,
	)
	return owner, reader
}

func TestRoutines(t *testing.T) {
	t.Parallel()
	eachServer(t, testRoutines)
}

func testRoutines(t *testing.T, s server) {
	db, reader := routinesDB(t, s)
	routine := func(t *testing.T, id string) *dbselectv1.RoutineDetails {
		t.Helper()
		return enginetest.RoutineByID(t, db, routineSchema, id)
	}
	// packaged is the id of the package's nth overload of a name, from 1, by the order it declares them.
	packaged := func(t *testing.T, pkg, name string, n int) string {
		t.Helper()
		for _, r := range routine(t, pkg).GetRoutines() {
			if r.GetName() == name {
				if n--; n == 0 {
					return r.GetId()
				}
			}
		}
		t.Fatalf("%s has no such %s", pkg, name)
		return ""
	}

	t.Run("read", func(t *testing.T) {
		all, err := db.(engine.RoutineReader).Routines(t.Context(), routineSchema)
		if err != nil {
			t.Fatal(err)
		}
		catalog, err := db.Catalog(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		at := slices.IndexFunc(catalog, func(s *dbselectv1.Schema) bool { return s.GetName() == routineSchema })
		if at < 0 {
			t.Fatal("the catalog lists no such schema")
		}
		listed := catalog[at].GetRoutines()
		if n := len(listed) + len(catalog[at].GetPackages()); n != len(all) {
			t.Errorf("the catalog lists %d routines and packages, and %d were read", n, len(all))
		}
		for _, p := range catalog[at].GetPackages() {
			listed = append(listed, p.GetRoutines()...)
		}
		for _, r := range listed {
			one, err := db.(engine.RoutineReader).Routine(t.Context(), routineSchema, r.GetId())
			if err != nil {
				t.Errorf("%s: %v", r.GetId(), err)
				continue
			}
			if read := routine(t, r.GetId()); !proto.Equal(one, read) {
				t.Errorf("read alone it is %v, and with its schema %v", one, read)
			}
			if one.GetKind() != r.GetKind() || one.GetName() != r.GetName() {
				t.Errorf("%s is %v, and the catalog has %v", r.GetId(), one, r)
			}
		}
		if _, err := db.(engine.RoutineReader).Routine(t.Context(), routineSchema, "NONE"); !errors.Is(err, engine.ErrRoutineNotFound) {
			t.Errorf("a routine that is not there: %v", err)
		}

		r := routine(t, "ADD_IT")
		if !strings.HasPrefix(r.GetSource(), "CREATE OR REPLACE FUNCTION add_it (a IN NUMBER, b IN NUMBER DEFAULT 10) RETURN NUMBER IS\nBEGIN\n") ||
			!strings.HasSuffix(r.GetSource(), "-- a sum\nEND;") || r.GetReturnType() != "NUMBER" || r.GetKind() != dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION {
			t.Errorf("add_it is %v", r)
		}
		if a := r.GetArguments(); len(a) != 2 || a[0].GetName() != "A" || a[0].GetHasDefault() || !a[1].GetHasDefault() || a[1].GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER {
			t.Errorf("add_it takes %v", a)
		}
		odd := routine(t, "Odd Name")
		if a := odd.GetArguments(); odd.GetKind() != dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE || len(a) != 3 || a[0].GetName() != "An arg" ||
			a[1].GetMode() != dbselectv1.ArgumentMode_ARGUMENT_MODE_INOUT || a[2].GetMode() != dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT {
			t.Errorf("Odd Name is %v", odd)
		}
		if tools := routine(t, "TOOLS"); !strings.HasPrefix(tools.GetBody(), "CREATE OR REPLACE PACKAGE BODY tools AS\n") || tools.GetBodyUnreadable() != "" || len(tools.GetRoutines()) != 6 || tools.GetUnrunnable() == "" {
			t.Errorf("tools is %v", tools)
		}
		if bare := routine(t, "BARE"); bare.GetBody() != "" || bare.GetBodyUnreadable() != "the package has no body" {
			t.Errorf("bare is %v", bare)
		}
		if hidden := routine(t, "HIDDEN"); hidden.GetSource() != "" || !strings.Contains(hidden.GetUnreadable(), "wrapped") || len(hidden.GetArguments()) != 1 {
			t.Errorf("hidden is %v", hidden)
		}
		takes := routine(t, packaged(t, "TOOLS", "TAKES", 1))
		if a := takes.GetArguments()[0]; a.GetDataType() != "TOOLS.REC" || a.GetUnfillable() == "" || takes.GetUneditable() == "" {
			t.Errorf("takes is %v", takes)
		}

		// The reader may run the package, and so read its specification, but not its body.
		seen := enginetest.RoutineByID(t, reader, routineSchema, "TOOLS")
		if seen.GetSource() == "" || seen.GetBody() != "" || !strings.Contains(seen.GetBodyUnreadable(), "this login no body") {
			t.Errorf("the reader sees %v", seen)
		}
		if ran := enginetest.MustCall(t, reader, enginetest.RoutineByID(t, reader, routineSchema, "ADD_IT"), map[int]string{0: "1"}); ran.Outputs[""] != "11" {
			t.Errorf("the reader's run returned %q", ran.Outputs)
		}
	})

	t.Run("run", func(t *testing.T) {
		every := map[int]string{
			0: "12345678901234567890.125", 1: "-7", 2: "2.5", 3: "it's :1 \"é\"", 4: "nchär", 5: "abc", 6: "2024-01-15 10:30:00",
			7: "2024-01-15 10:30:00.123456", 8: "2024-01-15 10:30:00.5 +05:30", 9: "+04 05:06:07.890000",
			10: strings.Repeat("clob é ", 10000), 11: `\x00ff10`, 12: `\x00ff`, 13: "true", 14: "<a>1</a>",
		}
		ancient := maps.Clone(every)
		ancient[6], ancient[7], ancient[8] = "-0044-03-15 12:30:01", "-4712-01-02 10:30:00.123456", "-0044-03-15 10:30:00.5 +05:30"
		for name, tt := range map[string]struct {
			id      string
			values  map[int]string
			output  map[string]string
			results []string
		}{
			"a default":                 {id: "ADD_IT", values: map[int]string{0: "1"}, output: map[string]string{"": "11"}},
			"null":                      {id: "ADD_IT", values: map[int]string{0: enginetest.Null}, output: map[string]string{"": enginetest.Null}},
			"an overload":               {id: packaged(t, "TOOLS", "SAME", 1), values: map[int]string{0: "1"}, output: map[string]string{"": "number 1"}},
			"another":                   {id: packaged(t, "TOOLS", "SAME", 2), values: map[int]string{0: "1"}, output: map[string]string{"": "text 1"}},
			"a date":                    {id: packaged(t, "TOOLS", "SAME", 3), values: map[int]string{0: "2024-01-15"}, output: map[string]string{"": "date 2024-01-15 00:00:00"}},
			"not spliced":               {id: packaged(t, "TOOLS", "SAME", 2), values: map[int]string{0: "'); DELETE FROM log; --"}, output: map[string]string{"": "text '); DELETE FROM log; --"}},
			"a quoted name":             {id: "Odd Name", values: map[int]string{0: "1.5", 1: "2"}, output: map[string]string{"TOTAL": "3.5", "WORDS": enginetest.Null}},
			"every type":                {id: "EVERY_TYPE", values: every},
			"every type, before Christ": {id: "EVERY_TYPE", values: ancient},
			"a long clob":               {id: "LONG_TEXT", values: map[int]string{0: "50"}, output: map[string]string{"": strings.Repeat("é"+strings.Repeat("x", 999), 50)}},
			"long words":                {id: "LONG_WORDS", output: map[string]string{"": "é" + strings.Repeat("x", 29999)}},
			"a boolean":                 {id: "IS_BIG", values: map[int]string{0: "11"}, output: map[string]string{"": "true"}},
			"cursors":                   {id: "CURSORS", values: map[int]string{0: "2"}, output: map[string]string{"M": "2"}, results: []string{"1|row 1\n2|row 2", "x"}},
			"a cursor":                  {id: "A_CURSOR", results: []string{"1"}},
			"implicit":                  {id: "IMPLICIT", results: []string{"implied"}},
			"pipelined":                 {id: "PIPED", values: map[int]string{0: "2"}, results: []string{"row 1\nrow 2"}},
			"a write":                   {id: "WRITE_IT", values: map[int]string{0: "a"}},
			"a record spare":            {id: packaged(t, "TOOLS", "SPARE", 1), values: map[int]string{0: "1"}},
			"records":                   {id: packaged(t, "TOOLS", "RECORDS", 1), output: map[string]string{"N": "3"}},
			"a row":                     {id: "A_ROW", output: map[string]string{"N": "1"}},
			"an object":                 {id: "PAIR_OF", values: map[int]string{0: "1"}},
		} {
			t.Run(name, func(t *testing.T) {
				enginetest.Exec(t, db, "TRUNCATE TABLE log")
				r := routine(t, tt.id)
				ran := enginetest.MustCall(t, db, r, tt.values)
				want := maps.Clone(tt.output)
				if tt.id == "EVERY_TYPE" {
					want = map[string]string{}
					for i, a := range r.GetArguments() {
						want[a.GetName()] = tt.values[i]
					}
					want["V"] += "!"
					want["B"] = "false"
				}
				for name, value := range want {
					if got, ok := ran.Outputs[name]; !ok || got != value {
						t.Errorf("%q is %.80q (%d long), want %.80q", name, got, len(got), value)
					}
				}
				if len(ran.Outputs) != len(want) || len(ran.Results) != len(tt.results) {
					t.Errorf("%d outputs, and results %q", len(ran.Outputs), ran.Results)
				}
				for i, rows := range tt.results {
					if got := ran.Rows(i); got != rows {
						t.Errorf("result %d is %q, want %q", i, got, rows)
					}
				}
				switch name {
				case "a quoted name":
					if !slices.Equal(ran.Messages, []string{"adding 1.5", "a\\b\nc", ""}) {
						t.Errorf("messages %q", ran.Messages)
					}
				case "a write":
					if n := countLog(t, db); n != 1 {
						t.Errorf("the log has %d rows", n)
					}
				case "records":
					if len(ran.Unshown) != 2 || !strings.Contains(ran.Unshown["R"], "TOOLS.REC") {
						t.Errorf("unshown %q", ran.Unshown)
					}
				case "a row":
					if !strings.Contains(ran.Unshown["R"], "NOTES%ROWTYPE") {
						t.Errorf("unshown %q", ran.Unshown)
					}
				case "an object":
					if !strings.Contains(ran.Unshown[""], "PAIR") {
						t.Errorf("unshown %q", ran.Unshown)
					}
				}
			})
		}
	})

	t.Run("types of later releases", func(t *testing.T) {
		if s.major < 21 {
			t.Skip("JSON is 21c's")
		}
		arguments, values := "j IN OUT JSON", map[int]string{0: `{"a":1}`}
		if s.major >= 23 {
			arguments += ", b IN OUT BOOLEAN, v IN OUT VECTOR"
			values[1], values[2] = "false", "[1,2,3]"
		}
		enginetest.Exec(t, db, "CREATE PROCEDURE later ("+arguments+") IS BEGIN NULL; END;")
		r := routine(t, "LATER")
		ran := enginetest.MustCall(t, db, r, values)
		for i, a := range r.GetArguments() {
			if got := ran.Outputs[a.GetName()]; got != values[i] {
				t.Errorf("%s is %q, want %q", a.GetName(), got, values[i])
			}
		}
	})

	t.Run("large values", func(t *testing.T) {
		values := map[int]string{10: strings.Repeat("x", 100_000), 11: `\x` + strings.Repeat("0fa0", 50_000)}
		for i := range 15 {
			if _, ok := values[i]; !ok {
				values[i] = enginetest.Null
			}
		}
		ran := enginetest.MustCall(t, db, routine(t, "EVERY_TYPE"), values)
		if ran.Outputs["CL"] != values[10] || ran.Outputs["BL"] != values[11] {
			t.Errorf("a CLOB of %d characters, and a BLOB's text of %d", len(ran.Outputs["CL"]), len(ran.Outputs["BL"]))
		}
		if ran.Outputs["N"] != enginetest.Null || ran.Outputs["D"] != enginetest.Null || ran.Outputs["V"] != "!" {
			t.Errorf("a NULL came back as %q, %q, and %q", ran.Outputs["N"], ran.Outputs["D"], ran.Outputs["V"])
		}
	})

	t.Run("rows kept", func(t *testing.T) {
		ran, err := enginetest.CallRoutine(t, db, routine(t, "CURSORS"), 30, map[int]string{0: "100"})
		if err != nil || strings.Count(ran.Rows(0), "\n") != 29 || ran.Rows(1) != "x" || !slices.Equal(ran.Capped, []bool{true, false}) || ran.Outputs["M"] != "100" {
			t.Errorf("%v, %v, %q capped %v", err, ran.Refused, ran.Results, ran.Capped)
		}
	})

	t.Run("refused", func(t *testing.T) {
		enginetest.Exec(t, db, "TRUNCATE TABLE log")
		ran, err := enginetest.CallRoutine(t, db, routine(t, "FAILS"), 10, nil)
		if err != nil || ran.Refused.GetCode() != "ORA-20001" || ran.Refused.GetMessage() != "no such luck" || !strings.Contains(ran.Refused.GetDetail(), `"ROUTINES_OWNER.FAILS", line 5`) || !slices.Equal(ran.Messages, []string{"before"}) {
			t.Errorf("%v, %v, messages %q", err, ran.Refused, ran.Messages)
		}
		if n := countLog(t, db); n != 0 {
			t.Errorf("a refused run kept %d rows", n)
		}
		if ran, err = enginetest.CallRoutine(t, db, routine(t, "ADD_IT"), 10, map[int]string{0: "one"}); err != nil || ran.Refused == nil {
			t.Errorf("a value that is no number: %v, %v", err, ran.Refused)
		}
		enginetest.Exec(t, db, "CREATE PROCEDURE uncompiled IS BEGIN nothing; END;")
		if ran, err = enginetest.CallRoutine(t, db, routine(t, "UNCOMPILED"), 10, nil); err != nil || ran.Refused.GetMessage() != "PLS-00905: object ROUTINES_OWNER.UNCOMPILED is invalid" || ran.Refused.GetDetail() != "" {
			t.Errorf("a routine that does not compile: %v, %v", err, ran.Refused)
		}
		if _, err = enginetest.CallRoutine(t, db, routine(t, "IS_BIG"), 10, nil); err == nil {
			t.Error("a call without its argument was made")
		}
		if _, err = enginetest.CallRoutine(t, db, routine(t, "TOOLS"), 10, nil); err == nil {
			t.Error("a package ran")
		}
	})

	t.Run("cancel", func(t *testing.T) {
		enginetest.CancelRoutine(t, db, routine(t, "SLEEPS"))
	})

	t.Run("read-only", func(t *testing.T) {
		if s.major < 21 {
			t.Skip("Oracle 18c has no read-only session")
		}
		enginetest.Exec(t, db, "TRUNCATE TABLE log")
		readOnly, err := Driver{}.Open(t.Context(), engine.Params{URL: enginetest.As(t, s.url(), routineSchema, enginetest.LoginPassword), ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer readOnly.Close()
		for id, values := range map[string]map[int]string{"COMMITS": {0: "a"}, "ESCAPES": nil, "ADD_IT": {0: "1"}} {
			// Read by a connection that may write, a routine does not say it cannot run.
			ran, err := enginetest.CallRoutine(t, readOnly, routine(t, id), 10, values)
			if err == nil || ran.Finished != nil {
				t.Errorf("%s ran: %q", id, ran.Outputs)
			}
			if r := enginetest.RoutineByID(t, readOnly, routineSchema, id); !strings.Contains(r.GetUnrunnable(), "read-only") {
				t.Errorf("%s does not say why it cannot run: %q", id, r.GetUnrunnable())
			}
		}
		if n := countLog(t, db); n != 0 {
			t.Errorf("a read-only connection wrote %d rows", n)
		}
	})
}

func countLog(t *testing.T, db engine.DB) uint64 {
	t.Helper()
	n, err := db.Count(t.Context(), routineSchema, "LOG", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAlterRoutine(t *testing.T) { eachServer(t, testAlterRoutine) }

func testAlterRoutine(t *testing.T, s server) {
	db, reader := routinesDB(t, s)
	replace := func(old, with string) func(string) string {
		return func(source string) string {
			if !strings.Contains(source, old) {
				t.Errorf("%q is not in %s", old, source)
			}
			return strings.Replace(source, old, with, 1)
		}
	}
	granted := func(t *testing.T) int {
		t.Helper()
		var n int
		if err := db.(*DB).db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM all_tab_privs WHERE table_schema = :1 AND grantee = :2", routineSchema, routineReader).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	was := granted(t)
	if was != 2 {
		t.Fatalf("the reader has %d grants", was)
	}

	t.Run("in place", func(t *testing.T) {
		plan, err := enginetest.SaveRoutine(t, db, routineSchema, "ADD_IT", routineSource, func(source string) string {
			return "-- a comment before it\n" + replace("a + b", "a + b + 100")(source) + "\n/\n"
		})
		if err != nil || len(plan.Statements) != 1 || plan.Drops || plan.ID != "ADD_IT" {
			t.Fatalf("%v: %v", err, plan)
		}
		r := enginetest.RoutineByID(t, db, routineSchema, "ADD_IT")
		if len(r.GetErrors()) != 0 || !strings.HasPrefix(r.GetSource(), "CREATE OR REPLACE FUNCTION add_it (") {
			t.Errorf("it is %v", r)
		}
		if ran := enginetest.MustCall(t, db, r, map[int]string{0: "1"}); ran.Outputs[""] != "111" {
			t.Errorf("it returns %q", ran.Outputs)
		}
		if now := granted(t); now != was {
			t.Errorf("the reader had %d grants and has %d", was, now)
		}
	})

	t.Run("a body", func(t *testing.T) {
		if _, err := enginetest.SaveRoutine(t, db, routineSchema, "TOOLS", routineBody, replace("'number '", "'a number '")); err != nil {
			t.Fatal(err)
		}
		if r := enginetest.RoutineByID(t, db, routineSchema, "TOOLS"); !strings.Contains(r.GetBody(), "'a number '") || len(r.GetErrors()) != 0 {
			t.Errorf("it is %v", r)
		}
		if _, err := enginetest.SaveRoutine(t, db, routineSchema, "BARE", routineBody, func(string) string { return "CREATE PACKAGE BODY bare AS END;" }); err != nil {
			t.Errorf("a package's first body: %v", err)
		}
	})

	t.Run("does not compile", func(t *testing.T) {
		for name, tt := range map[string]struct {
			id           string
			part         dbselectv1.RoutinePart
			change       func(string) string
			line, column uint32
		}{
			"the first line": {id: "WRITE_IT", part: routineSource, change: func(string) string {
				return "CREATE OR REPLACE PROCEDURE write_it (note IN nothing) IS BEGIN NULL; END;"
			}, line: 1, column: 47},
			"after an accent": {id: "HIDDEN", part: routineSource, change: func(string) string {
				return "CREATE PROCEDURE hidden (n IN NUMBER) IS\nBEGIN\n  /* éé */ nothing;\nEND;"
			}, line: 3, column: 12},
			"a later line": {id: "FAILS", part: routineSource, change: replace("INSERT INTO log", "INSERT INTO nothing"), line: 4, column: 15},
			"a body's":     {id: "TOOLS", part: routineBody, change: replace("BEGIN r.a := 1", "BEGIN r.z := 1"), line: 5, column: 70},
		} {
			t.Run(name, func(t *testing.T) {
				if _, err := enginetest.SaveRoutine(t, db, routineSchema, tt.id, tt.part, tt.change); err != nil {
					t.Fatal(err)
				}
				r, err := db.(engine.RoutineReader).Routine(t.Context(), routineSchema, tt.id)
				if err != nil {
					t.Fatal(err)
				}
				found := slices.ContainsFunc(r.GetErrors(), func(e *dbselectv1.CompileError) bool {
					return e.GetPart() == tt.part && e.GetLine() == tt.line && e.GetColumn() == tt.column && !e.GetWarning() && e.GetMessage() != ""
				})
				if !found {
					t.Errorf("the errors are %v\nof %s", r.GetErrors(), numbered(engine.SourceOf(r, tt.part)))
				}
			})
		}
	})

	t.Run("loses nothing", func(t *testing.T) {
		read := func(t *testing.T) []*dbselectv1.RoutineDetails {
			t.Helper()
			all, err := db.(engine.RoutineReader).Routines(t.Context(), routineSchema)
			if err != nil {
				t.Fatal(err)
			}
			return all
		}
		for name, tt := range map[string]struct {
			db     engine.DB
			change func(string) string
			want   string
		}{
			"another name":         {db: db, change: replace("add_it", "other"), want: "run it in a query tab"},
			"a name of other case": {db: db, change: replace("add_it", `"add_it"`), want: "run it in a query tab"},
			"another kind":         {db: db, change: func(string) string { return "CREATE PROCEDURE add_it IS BEGIN NULL; END;" }, want: "the source makes a procedure"},
			"no right to":          {db: reader, change: replace("a + b", "a - b"), want: "ORA-01031"},
		} {
			t.Run(name, func(t *testing.T) {
				before := read(t)
				_, err := enginetest.SaveRoutine(t, tt.db, routineSchema, "ADD_IT", routineSource, tt.change)
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("%v, want %q", err, tt.want)
				}
				if !slices.EqualFunc(before, read(t), func(a, b *dbselectv1.RoutineDetails) bool { return proto.Equal(a, b) }) {
					t.Error("a refused save changed the routines")
				}
			})
		}
	})
}

// numbered is a source with its lines' numbers.
func numbered(source string) string {
	lines := strings.Split(source, "\n")
	for i, line := range lines {
		lines[i] = strconv.Itoa(i+1) + " " + line
	}
	return strings.Join(lines, "\n")
}
