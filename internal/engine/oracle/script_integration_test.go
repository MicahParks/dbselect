package oracle

import (
	"errors"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const scriptSetup = `SET ECHO OFF
SET SERVEROUTPUT ON SIZE UNLIMITED
WHENEVER SQLERROR EXIT FAILURE
DEFINE who = 'Ada'
PROMPT Building for &who
REM the tables
CREATE TABLE script_people (
  id NUMBER(9) NOT NULL PRIMARY KEY,
  name VARCHAR2(30 CHAR) NOT NULL,
  part NUMBER(5, 2) DEFAULT 1 / 2,
  born DATE,
  raw_id RAW(16)
)
/
COMMENT ON TABLE script_people IS 'R&D';
INSERT INTO script_people (id, name) VALUES (1, '&who');
INSERT INTO script_people (id, name) VALUES (2, 'Mrs &who..');
CREATE VIEW script_names AS SELECT name FROM script_people;
CREATE SYNONYM script_alias FOR script_people;
CREATE TYPE script_point AS OBJECT (x NUMBER(4), label VARCHAR2(10), MEMBER FUNCTION far RETURN NUMBER);
/
CREATE OR REPLACE PROCEDURE script_add (who IN VARCHAR2, n IN NUMBER DEFAULT 1) IS
BEGIN
  INSERT INTO script_people (id, name) VALUES (10 + n, who);
END;
/
SHOW ERRORS
CREATE OR REPLACE FUNCTION script_twice (n IN NUMBER) RETURN NUMBER IS BEGIN RETURN n * 2; END;
/
CREATE OR REPLACE PACKAGE script_tools AS
  PROCEDURE ping;
  FUNCTION add_one (n IN NUMBER) RETURN NUMBER;
END script_tools;
/
CREATE OR REPLACE PROCEDURE script_bad IS BEGIN nope(1); END;
/
EXECUTE script_add('Grace', 1)
exec script_add(-
  '&who', 2);
COMMIT;
EXIT
SELECT nothing_runs_here FROM dual;
`

var scriptDropped = []string{
	"TABLE script_people CASCADE CONSTRAINTS PURGE", "VIEW script_names", "SYNONYM script_alias", "TYPE script_point", "PROCEDURE script_add",
	"FUNCTION script_twice", "PACKAGE script_tools", "PROCEDURE script_bad", "TABLE script_guard PURGE", "PROCEDURE script_guards",
}

func dropScripted(t *testing.T, db *DB) {
	for _, object := range scriptDropped {
		if _, err := db.db.ExecContext(t.Context(), "DROP "+object); err != nil && !absent(err) && !strings.Contains(err.Error(), "ORA-01434") {
			t.Fatalf("DROP %s: %v", object, err)
		}
	}
}

// TestSQLPlusScript runs a script as SQL*Plus does: its settings passed over, its variables bound, EXECUTE as a block,
// and every command that answers from the catalog.
func TestSQLPlusScript(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		dropScripted(t, db)
		defer dropScripted(t, db)
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		run, err := enginetest.Script(t, console, engine.ExecParams{SQL: scriptSetup})
		if err != nil {
			t.Fatal(err)
		}
		for i, s := range run.Statements {
			if s.Failed != nil {
				t.Fatalf("statement %d: %v", i+1, s.Failed)
			}
		}
		if !slices.Contains(run.Said, "Building for Ada") {
			t.Errorf("said %q", run.Said)
		}

		for command, want := range map[string][]string{
			"SELECT id, name FROM script_people ORDER BY id;": {"1|Ada\n2|Mrs Ada.\n11|Grace\n12|Ada"},
			"DESC script_people":                              {"ID|NOT NULL|NUMBER(9)\nNAME|NOT NULL|VARCHAR2(30 CHAR)\nPART|NULL|NUMBER(5,2)\nBORN|NULL|DATE\nRAW_ID|NULL|RAW(16)"},
			"describe dbselect.script_people;":                {"ID|NOT NULL|NUMBER(9)"},
			`DESC "SCRIPT_PEOPLE"`:                            {"ID|NOT NULL|NUMBER(9)"},
			"DESC script_names":                               {"NAME|NOT NULL|VARCHAR2(30 CHAR)"},
			"DESC script_alias":                               {"ID|NOT NULL|NUMBER(9)"},
			"DESC all_tables":                                 {"TABLE_NAME|NOT NULL|VARCHAR2(128)"},
			"DESC script_point":                               {"X|NUMBER(4)", "LABEL|VARCHAR2(10)", "FAR|FUNCTION|"},
			"DESC script_add":                                 {"SCRIPT_ADD|PROCEDURE|WHO|VARCHAR2|IN|NULL\nSCRIPT_ADD|PROCEDURE|N|NUMBER|IN|DEFAULT"},
			"DESC script_twice":                               {"SCRIPT_TWICE|FUNCTION|RETURN|NUMBER|OUT|", "SCRIPT_TWICE|FUNCTION|N|NUMBER|IN|"},
			"DESC script_tools":                               {"PING|PROCEDURE|NULL|NULL|", "ADD_ONE|FUNCTION|RETURN|NUMBER|OUT|"},
			"DESC script_tools.ping":                          {"PING|PROCEDURE|"},
			"DESC dbms_output.put_line":                       {"PUT_LINE|PROCEDURE|A|VARCHAR2|IN|"},
			"SHOW ERRORS":                                     {"PROCEDURE|SCRIPT_BAD|1|", "PLS-00201"},
			"SHOW ERRORS PROCEDURE script_bad":                {"PROCEDURE|SCRIPT_BAD|1|"},
			"show err procedure dbselect.script_bad":          {"PROCEDURE|SCRIPT_BAD|1|"},
			"SHOW USER":                                       {"DBSELECT"},
			"SHOW CON_NAME":                                   {s.pdb},
		} {
			run, err := enginetest.Script(t, console, engine.ExecParams{SQL: command})
			if err != nil {
				t.Errorf("%s: %v", command, err)
				continue
			}
			if len(run.Statements) != 1 || run.Statements[0].Failed != nil || len(run.Statements[0].Sets) == 0 {
				t.Errorf("%s: %+v", command, run)
				continue
			}
			got := run.Statements[0].Text()
			for _, part := range want {
				if !strings.Contains(got, part) {
					t.Errorf("%s: no %q in\n%s", command, part, got)
				}
			}
		}
		for command, want := range map[string]string{
			"DESC nothing_here":            "no object that this login can see",
			"DESC a.b.c.d":                 "is no object's name",
			"DESC people@elsewhere":        "not one behind a link",
			"SHOW ERRORS script_bad":       "with the object's kind and name",
			"EXEC script_add('x', 'many')": "",
		} {
			run, err := enginetest.Script(t, console, engine.ExecParams{SQL: command})
			if err != nil || len(run.Statements) != 1 || run.Statements[0].Failed == nil || !strings.Contains(run.Statements[0].Failed.GetMessage(), want) {
				t.Errorf("%s: %+v, %v", command, run, err)
			}
		}
		// SHOW PARAMETERS reads a V$ view, which the login may not see: an answer or Oracle's own refusal.
		run, err = enginetest.Script(t, console, engine.ExecParams{SQL: "SHOW PARAMETERS open_cursors"})
		if err != nil || len(run.Statements) != 1 || run.Statements[0].Failed == nil && !strings.Contains(run.Statements[0].Text(), "open_cursors|") {
			t.Errorf("SHOW PARAMETERS: %+v, %v", run, err)
		}
		if f := run.Statements[0].Failed; f != nil {
			t.Logf("SHOW PARAMETERS: %s %s", f.GetCode(), f.GetMessage())
		}
	})
}

// TestSQLPlusScriptGuards: a command no run can hold stops the whole of it, and EXECUTE is judged as the block it is.
func TestSQLPlusScriptGuards(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		dropScripted(t, db)
		defer dropScripted(t, db)
		for _, statement := range []string{
			"CREATE TABLE script_guard (v VARCHAR2(20))",
			"CREATE PROCEDURE script_guards IS BEGIN INSERT INTO script_guard VALUES ('x'); END;",
		} {
			if _, err := db.db.ExecContext(t.Context(), statement); err != nil {
				t.Fatal(err)
			}
		}
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		count := func() string { return enginetest.Value(t, console, "SELECT COUNT(*) FROM script_guard") }

		var refused *engine.CommandsRefused
		for _, command := range []string{"@more.sql", "@@more", "START more", "SPOOL out.txt", "HOST ls", "!ls", "CONNECT scott/tiger", "VARIABLE n NUMBER"} {
			_, err := enginetest.Script(t, console, engine.ExecParams{SQL: "INSERT INTO script_guard VALUES ('a');\n" + command + "\n"})
			if !errors.As(err, &refused) || refused.Refusals[0].Line != 2 {
				t.Errorf("%s: %v", command, err)
			}
		}
		var confirm *engine.WritesNeedConfirming
		_, err = enginetest.Script(t, console, engine.ExecParams{SQL: "PROMPT x\nEXEC script_guards", ConfirmWrites: true})
		if !errors.As(err, &confirm) || len(confirm.Statements) != 1 || confirm.Statements[0].SQL != "BEGIN script_guards; END;" {
			t.Errorf("EXECUTE, writes confirmed: %v", err)
		}
		if got := count(); got != "0" {
			t.Errorf("refused runs wrote %s rows", got)
		}
		if run, err := enginetest.Script(t, console, engine.ExecParams{SQL: "EXEC script_guards"}); err != nil || run.Statements[0].Failed != nil || count() != "1" {
			t.Errorf("EXECUTE: %+v, %v", run, err)
		}
		if err := console.(engine.Transactor).Commit(t.Context()); err != nil {
			t.Fatal(err)
		}

		// Text is sent as it stands where no one asked for commands: an AI client's, a chart's.
		err = console.Execute(t.Context(), engine.ExecParams{SQL: "EXEC script_guards", MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
			if e.HasDone() {
				t.Error("EXEC ran without commands")
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}

		if s.major < 21 {
			return
		}
		held, err := Driver{}.Open(t.Context(), engine.Params{URL: s.url(), ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		reader, err := held.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		run, err := enginetest.Script(t, reader, engine.ExecParams{SQL: "EXEC script_guards"})
		if err != nil || len(run.Statements) != 1 || !slices.Contains([]string{"ORA-16000", "ORA-28193", "ORA-28194"}, run.Statements[0].Failed.GetCode()) {
			t.Errorf("EXECUTE on a read-only connection: %+v, %v", run, err)
		}
		if got := count(); got != "1" {
			t.Errorf("a read-only connection wrote: %s rows", got)
		}
	})
}
