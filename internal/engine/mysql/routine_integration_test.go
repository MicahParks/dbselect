package mysql

import (
	"errors"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const routineSource = dbselectv1.RoutinePart_ROUTINE_PART_SOURCE

// asRoot is a server's URL as root, who makes databases and logins.
func asRoot(t *testing.T, env string) string {
	t.Helper()
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	return enginetest.As(t, raw, "root", "dbselect")
}

// asReader opens a server as the login that is granted a few routines and nothing else.
func asReader(t *testing.T, env string) engine.DB {
	t.Helper()
	u, err := url.Parse(enginetest.As(t, os.Getenv(env), "routines_reader", "routines_Reader1"))
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/routines"
	return enginetest.OpenURL(t, Driver{}, u.String())
}

func routinesDB(t *testing.T, env string) engine.DB {
	t.Helper()
	db := enginetest.OpenURL(t, Driver{}, asRoot(t, env))
	drop := []string{"DROP DATABASE IF EXISTS routines", "DROP USER IF EXISTS 'routines_reader'@'%'"}
	enginetest.Try(t, db, drop...)
	t.Cleanup(func() { enginetest.Try(t, db, drop...) })
	enginetest.Exec(t, db,
		"CREATE DATABASE routines DEFAULT CHARACTER SET utf8mb4",
		"CREATE USER 'routines_reader'@'%' IDENTIFIED BY 'routines_Reader1'",
		"CREATE TABLE routines.log (id INT AUTO_INCREMENT PRIMARY KEY, note VARCHAR(40))",
		"CREATE FUNCTION routines.add_it(a INT, b INT) RETURNS INT DETERMINISTIC COMMENT 'it''s a sum' RETURN a + b /* sums; */",
		"CREATE PROCEDURE routines.add_it(a INT) SELECT a + 1 AS n",
		"-- says hello\nCREATE PROCEDURE routines.`Odd `` Name`(IN `An arg` VARCHAR(40), INOUT total DECIMAL(10, 2), OUT at DATETIME, OUT bytes VARBINARY(8), OUT nothing INT)\n"+
			"BEGIN\n  INSERT INTO routines.log (note) VALUES (`An arg`);\n  SELECT id, note FROM routines.log ORDER BY id;\n  UPDATE routines.log SET note = 'x' WHERE id < 0;\n  SELECT 'second' AS s;\n"+
			"  SET total = total + 1.25, at = '2026-01-02 03:04:05', bytes = x'00ff';\nEND",
		"CREATE PROCEDURE routines.takes_bytes(b VARBINARY(8), e ENUM('sad', 'ok'), j JSON, f BIT(8)) SELECT HEX(b) AS b, e, JSON_EXTRACT(j, '$.a') AS j, f + 0 AS f",
		"CREATE PROCEDURE routines.warns() SELECT CAST('12x' AS UNSIGNED) AS n",
		"CREATE PROCEDURE routines.begins() BEGIN START TRANSACTION; INSERT INTO routines.log (note) VALUES ('begun'); END",
		"CREATE PROCEDURE routines.fails() BEGIN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'no such luck'; END",
		"CREATE PROCEDURE routines.sleeps() DO SLEEP(20)",
		"GRANT EXECUTE ON PROCEDURE routines.add_it TO 'routines_reader'@'%' WITH GRANT OPTION",
		"GRANT EXECUTE, ALTER ROUTINE ON FUNCTION routines.add_it TO 'routines_reader'@'%'",
	)
	return db
}

func TestRoutines(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testRoutines(t, server.env)
		})
	}
}

func testRoutines(t *testing.T, env string) {
	db := routinesDB(t, env)
	routine := func(t *testing.T, id string) *dbselectv1.RoutineDetails {
		return enginetest.RoutineByID(t, db, "routines", id)
	}
	catalog, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range catalog {
		if s.GetName() != "routines" {
			continue
		}
		if len(s.GetRoutines()) != 8 {
			t.Errorf("the catalog lists %d routines", len(s.GetRoutines()))
		}
		for _, r := range s.GetRoutines() {
			one, err := db.(engine.RoutineReader).Routine(t.Context(), "routines", r.GetId())
			if err != nil {
				t.Errorf("%s: %v", r.GetId(), err)
				continue
			}
			read := routine(t, r.GetId())
			if !strings.HasPrefix(one.GetSource(), "CREATE DEFINER=") {
				t.Errorf("read alone it is %s", one.GetSource())
			}
			one.SetSource(read.GetSource())
			if !proto.Equal(one, read) {
				t.Errorf("read alone it is %v, and with its schema %v", one, read)
			}
		}
	}
	if _, err := db.(engine.RoutineReader).Routine(t.Context(), "routines", "FUNCTION missing"); !errors.Is(err, engine.ErrRoutineNotFound) {
		t.Errorf("a routine that is not there: %v", err)
	}
	f := routine(t, "FUNCTION add_it")
	want := "CREATE FUNCTION `add_it`(`a` int, `b` int) RETURNS int\n    DETERMINISTIC\n    COMMENT 'it''s a sum'\nRETURN a + b"
	if got := strings.ReplaceAll(f.GetSource(), "int(11)", "int"); !strings.HasPrefix(got, want) || f.GetComment() != "it's a sum" || f.GetKind() != dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION {
		t.Errorf("add_it is %v", f)
	}
	if a := routine(t, "PROCEDURE takes_bytes").GetArguments(); !slices.Equal(a[1].GetEnumLabels(), []string{"sad", "ok"}) || a[0].GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY {
		t.Errorf("takes_bytes takes %v", a)
	}

	t.Run("run", func(t *testing.T) {
		odd := routine(t, "PROCEDURE Odd ` Name")
		ran := enginetest.MustCall(t, db, odd, map[int]string{0: "'); DROP TABLE log; -- ?", 1: "2"})
		if ran.Rows(0) != "1|'); DROP TABLE log; -- ?" || ran.Rows(1) != "second" || len(ran.Results) != 2 {
			t.Errorf("results %q", ran.Results)
		}
		if ran.Outputs["total"] != "3.25" || !strings.HasPrefix(ran.Outputs["at"], "2026-01-02 03:04:05") || ran.Outputs["bytes"] != `\x00ff` || ran.Outputs["nothing"] != enginetest.Null {
			t.Errorf("outputs %q", ran.Outputs)
		}
		if ran := enginetest.MustCall(t, db, odd, map[int]string{0: enginetest.Null, 1: enginetest.Null}); ran.Outputs["total"] != enginetest.Null || !strings.Contains(ran.Rows(0), "2|"+enginetest.Null) {
			t.Errorf("NULLs came back as %q, %q", ran.Outputs, ran.Results)
		}
		if ran := enginetest.MustCall(t, db, f, map[int]string{0: "1", 1: "41"}); ran.Outputs[""] != "42" || len(ran.Results) != 0 {
			t.Errorf("the function returned %q, %q", ran.Outputs, ran.Results)
		}
		if ran := enginetest.MustCall(t, db, routine(t, "PROCEDURE add_it"), map[int]string{0: "1"}); ran.Rows(0) != "2" {
			t.Errorf("the procedure of the same name returned %q", ran.Results)
		}
		if ran := enginetest.MustCall(t, db, routine(t, "PROCEDURE takes_bytes"), map[int]string{0: `\x00ff`, 1: "ok", 2: `{"a": 7}`, 3: `\x05`}); ran.Rows(0) != "00FF|ok|7|5" {
			t.Errorf("bytes, an enum, JSON, and bits came as %q", ran.Results)
		}
		if ran := enginetest.MustCall(t, db, routine(t, "PROCEDURE warns"), nil); len(ran.Messages) != 1 || !strings.Contains(ran.Messages[0], "Truncated incorrect INTEGER value") {
			t.Errorf("messages %q", ran.Messages)
		}
		enginetest.MustCall(t, db, routine(t, "PROCEDURE begins"), nil)
		if n := logged(t, db); n != 3 {
			t.Errorf("the log has %d rows", n)
		}
		ran, err := enginetest.CallRoutine(t, db, odd, 1, map[int]string{0: "y", 1: "2"})
		if err != nil || len(ran.Results[0]) != 2 || ran.Outputs["total"] != "3.25" {
			t.Errorf("a run that keeps one row: %v, %q, %q", err, ran.Results, ran.Outputs)
		}
	})

	t.Run("refused", func(t *testing.T) {
		ran, err := enginetest.CallRoutine(t, db, routine(t, "PROCEDURE fails"), 10, nil)
		if err != nil || ran.Refused.GetMessage() != "no such luck" {
			t.Errorf("%v, %v", err, ran.Refused)
		}
		ran, err = enginetest.CallRoutine(t, db, f, 10, map[int]string{0: "one", 1: "2"})
		if err != nil || ran.Refused == nil && len(ran.Messages) == 0 {
			t.Errorf("a value that is no integer: %v, %q", err, ran.Outputs)
		}
		if _, err := enginetest.CallRoutine(t, db, f, 10, map[int]string{0: "1"}); err == nil {
			t.Error("a run without a value was sent")
		}
	})

	t.Run("read-only", func(t *testing.T) {
		readOnly, err := Driver{}.Open(t.Context(), engine.Params{URL: asRoot(t, env), ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer readOnly.Close()
		before := logged(t, db)
		for _, id := range []string{"PROCEDURE begins", "PROCEDURE Odd ` Name"} {
			values := map[int]string{}
			if id != "PROCEDURE begins" {
				values = map[int]string{0: "a", 1: "1"}
			}
			ran, err := enginetest.CallRoutine(t, readOnly, routine(t, id), 10, values)
			if err != nil || ran.Refused == nil {
				t.Errorf("%s ran: %v, %q", id, err, ran.Outputs)
			}
		}
		if after := logged(t, db); after != before {
			t.Errorf("a read-only connection wrote %d rows", after-before)
		}
		if ran := enginetest.MustCall(t, readOnly, f, map[int]string{0: "1", 1: "2"}); ran.Outputs[""] != "3" {
			t.Errorf("a read-only connection read %q", ran.Outputs)
		}
	})

	t.Run("cancel", func(t *testing.T) {
		enginetest.CancelRoutine(t, db, routine(t, "PROCEDURE sleeps"))
	})

	t.Run("a login that may not read it", func(t *testing.T) {
		reader := asReader(t, env)
		enginetest.Exec(t, db, "REVOKE ALTER ROUTINE ON FUNCTION routines.add_it FROM 'routines_reader'@'%'")
		r, err := reader.(engine.RoutineReader).Routine(t.Context(), "routines", "PROCEDURE add_it")
		if err != nil {
			t.Fatal(err)
		}
		if r.GetSource() != "" || r.GetUnreadable() == "" || r.GetUneditable() == "" || len(r.GetArguments()) != 1 {
			t.Errorf("it reads %v", r)
		}
		if ran := enginetest.MustCall(t, reader, r, map[int]string{0: "4"}); ran.Rows(0) != "5" {
			t.Errorf("it runs to %q", ran.Results)
		}
	})
}

func logged(t *testing.T, db engine.DB) uint64 {
	t.Helper()
	n, err := db.Count(t.Context(), "routines", "log", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAlterRoutine(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testAlterRoutine(t, server.env, server.want == dbselectv1.Engine_ENGINE_MARIADB)
		})
	}
}

func testAlterRoutine(t *testing.T, env string, maria bool) {
	db := routinesDB(t, env)
	replace := func(old, new string) func(string) string {
		return func(source string) string {
			if !strings.Contains(source, old) {
				t.Errorf("%q is not in %s", old, source)
			}
			return strings.Replace(source, old, new, 1)
		}
	}
	pool := func() *MySQL {
		if m, ok := db.(*MariaDB); ok {
			return &m.MySQL
		}
		return db.(*MySQL)
	}()
	grantsOf := func(t *testing.T) []routineGrant {
		t.Helper()
		var all []routineGrant
		for _, kind := range []string{"FUNCTION", "PROCEDURE"} {
			grants, warning, err := pool.routineGrants(t.Context(), "routines", "add_it", kind)
			if err != nil || warning != "" {
				t.Fatal(err, warning)
			}
			all = append(all, grants...)
		}
		return all
	}
	state := func(t *testing.T) []*dbselectv1.RoutineDetails {
		t.Helper()
		all, err := pool.Routines(t.Context(), "routines")
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range all {
			one, err := pool.Routine(t.Context(), "routines", r.GetId())
			if err != nil {
				t.Fatal(err)
			}
			r.SetSource(one.GetSource())
		}
		return all
	}
	same := func(a, b *dbselectv1.RoutineDetails) bool { return proto.Equal(a, b) }
	was := grantsOf(t)

	t.Run("saved", func(t *testing.T) {
		enginetest.Exec(t, db,
			"SET SESSION sql_mode = 'PIPES_AS_CONCAT'",
			"CREATE PROCEDURE routines.joins(a TEXT) SELECT a || 'x' AS s",
		)
		for id, change := range map[string]func(string) string{
			"PROCEDURE add_it": func(s string) string { return "-- adds two\n" + replace("a + 1", "a + 2")(s) },
			"FUNCTION add_it":  replace("a + b", "a + b + 100"),
			"PROCEDURE joins":  replace("'x'", "'y'"),
		} {
			before := len(state(t))
			var sent string
			plan, err := enginetest.SaveRoutine(t, db, "routines", id, routineSource, func(source string) string {
				sent = change(source)
				return sent + ";"
			})
			var warnings []string
			if !maria && strings.HasSuffix(id, " add_it") {
				warnings = []string{droppedWithGrants}
			}
			if err != nil || plan.ID != id || !slices.Equal(plan.Warnings, warnings) || plan.Drops == maria {
				t.Errorf("%s: %v: %v", id, err, plan)
			}
			if after := len(state(t)); after != before {
				t.Errorf("there were %d routines and are %d", before, after)
			}
			if now, err := pool.Routine(t.Context(), "routines", id); err != nil || !strings.HasSuffix(sent, now.GetSource()) {
				t.Errorf("%s: %v: it was sent as %q and is %q", id, err, sent, now.GetSource())
			}
		}
		if ran := enginetest.MustCall(t, db, enginetest.RoutineByID(t, db, "routines", "PROCEDURE add_it"), map[int]string{0: "1"}); ran.Rows(0) != "3" {
			t.Errorf("it returns %q", ran.Results)
		}
		if ran := enginetest.MustCall(t, db, enginetest.RoutineByID(t, db, "routines", "PROCEDURE joins"), map[int]string{0: "a"}); ran.Rows(0) != "ay" {
			t.Errorf("its sql_mode is gone: it returns %q", ran.Results)
		}
		if now := grantsOf(t); !slices.Equal(now, was) {
			t.Errorf("the grants were %v and are %v", was, now)
		}
	})

	t.Run("loses nothing", func(t *testing.T) {
		for name, tt := range map[string]struct {
			change func(string) string
			want   string
			line   int
		}{
			"a syntax error":  {change: func(s string) string { return replace("SELECT", "\nSELEKT")(s) }, want: "SQL syntax", line: 3},
			"another name":    {change: replace("`add_it`", "`other`"), want: "run it in a query tab"},
			"another kind":    {change: func(s string) string { return "CREATE FUNCTION add_it() RETURNS INT RETURN 1" }, want: "the source makes a function"},
			"two statements":  {change: func(s string) string { return s + "; DROP TABLE routines.log" }, want: "SQL syntax"},
			"not a statement": {change: func(string) string { return "DROP DATABASE routines" }, want: "the source is one statement"},
		} {
			t.Run(name, func(t *testing.T) {
				before, grants := state(t), grantsOf(t)
				_, err := enginetest.SaveRoutine(t, db, "routines", "PROCEDURE add_it", routineSource, tt.change)
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("%v, want %q", err, tt.want)
				}
				var refused *engine.RoutineRefused
				if tt.line > 0 && (!errors.As(err, &refused) || refused.Line != tt.line) {
					t.Errorf("refused at %v, want line %d", refused, tt.line)
				}
				if !slices.EqualFunc(before, state(t), same) || !slices.Equal(grants, grantsOf(t)) {
					t.Errorf("a refused save changed the routines")
				}
			})
		}
	})

	t.Run("refused after the drop", func(t *testing.T) {
		if maria {
			t.Skip("MariaDB drops nothing")
		}
		routine, err := pool.Routine(t.Context(), "routines", "PROCEDURE add_it")
		if err != nil {
			t.Fatal(err)
		}
		plan, err := pool.PlanRoutine(t.Context(), routine, routineSource, replace("a + 2", "a + 3")(routine.GetSource()))
		if err != nil {
			t.Fatal(err)
		}
		before, grants := state(t), grantsOf(t)
		// The trial passes, and what follows the drop does not.
		plan.Statements[1] = engine.DDL("CREATE PROCEDURE routines_nowhere.add_it(a INT) SELECT 1")
		var refused *engine.RoutineRefused
		if err := pool.ApplyRoutine(t.Context(), plan); !errors.As(err, &refused) || refused.What != "the old source was put back" {
			t.Errorf("it said %v", err)
		}
		if !slices.EqualFunc(before, state(t), same) || !slices.Equal(grants, grantsOf(t)) {
			t.Errorf("the old source and grants were not put back")
		}
		plan.Restore[0] = engine.DDL("CREATE PROCEDURE routines.add_it(a INT) ALSO WRONG")
		var lost *engine.RoutineLost
		if err := pool.ApplyRoutine(t.Context(), plan); !errors.As(err, &lost) || !strings.Contains(err.Error(), "ALSO WRONG") {
			t.Errorf("it said %v", err)
		}
	})

	t.Run("a login that may not", func(t *testing.T) {
		enginetest.Exec(t, db,
			"CREATE PROCEDURE routines.owned() SELECT 1",
			"GRANT CREATE ROUTINE, ALTER ROUTINE, EXECUTE ON routines.* TO 'routines_reader'@'%'",
		)
		reader := asReader(t, env)
		enginetest.Exec(t, reader, "CREATE PROCEDURE routines.mine() SELECT 1 AS n")
		enginetest.Exec(t, db, "GRANT EXECUTE ON PROCEDURE routines.mine TO 'routines_reader'@'%'")
		plan, err := enginetest.SaveRoutine(t, reader, "routines", "PROCEDURE mine", routineSource, replace("SELECT 1", "SELECT 2"))
		if err != nil {
			t.Fatal(err)
		}
		if warned := len(plan.Warnings) == 1 && strings.Contains(plan.Warnings[0], "mysql.procs_priv"); warned == maria {
			t.Errorf("it warned %q", plan.Warnings)
		}
	})
}
