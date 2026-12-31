package sqlserver

import (
	"errors"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestSqlcmdScript: GO 5 runs its batch five times as one statement, a failure ends it, and a command no run can hold
// stops the whole script.
func TestSqlcmdScript(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		enginetest.Exec(t, db, "DROP TABLE IF EXISTS script_repeats", "CREATE TABLE script_repeats (n INT IDENTITY PRIMARY KEY, v INT CHECK (v < 3))")
		defer enginetest.Exec(t, db, "DROP TABLE script_repeats")
		count := func() string { return enginetest.Value(t, console, "SELECT COUNT(*) FROM script_repeats") }

		run, err := enginetest.Script(t, console, engine.ExecParams{SQL: ":on error exit\nINSERT INTO script_repeats (v) VALUES (1)\nGO 5\nSELECT COUNT(*) FROM script_repeats\nGO"})
		if err != nil || len(run.Statements) != 2 || len(run.Said) != 1 {
			t.Fatalf("%+v, %v", run, err)
		}
		if s := run.Statements[0]; s.Affected != 5 || s.Tag != "INSERT 5 ×5" || run.Statements[1].Text() != "5" {
			t.Errorf("GO 5: %+v", run)
		}
		run, err = enginetest.Script(t, console, engine.ExecParams{SQL: "INSERT INTO script_repeats (v) SELECT 1; SELECT MAX(n) AS n FROM script_repeats; SELECT 'x' AS x\nGO 3"})
		if err != nil || len(run.Statements) != 1 || len(run.Statements[0].Sets) != 6 || run.Statements[0].Text() != "6\nx\n7\nx\n8\nx" {
			t.Errorf("GO 3 of two results: %+v, %v", run, err)
		}
		// The third run breaks the check: the two before it stay, as they do in sqlcmd.
		run, err = enginetest.Script(t, console, engine.ExecParams{SQL: "TRUNCATE TABLE script_repeats;\nGO\nINSERT INTO script_repeats (v) SELECT COUNT(*) + 1 FROM script_repeats\nGO 5\nSELECT 1"})
		if err != nil || len(run.Statements) != 2 || run.Statements[1].Failed.GetCode() != "547" || run.Statements[1].Failed.GetHint() != "It failed the 3rd of 5 times GO runs it." {
			t.Errorf("GO 5 that fails: %+v, %v", run, err)
		}
		if got := count(); got != "2" {
			t.Errorf("a GO that failed left %s rows", got)
		}

		var confirm *engine.WritesNeedConfirming
		_, err = enginetest.Script(t, console, engine.ExecParams{SQL: "INSERT INTO script_repeats (v) VALUES (1)\nGO 5", ConfirmWrites: true})
		if !errors.As(err, &confirm) || len(confirm.Repeats) != 1 || confirm.Repeats[0] != 5 {
			t.Errorf("GO 5, writes confirmed: %v", err)
		}
		var refused *engine.CommandsRefused
		for _, command := range []string{":r more.sql", "!!dir", ":connect other", ":out file.txt", ":setvar x 1"} {
			_, err = enginetest.Script(t, console, engine.ExecParams{SQL: "INSERT INTO script_repeats (v) VALUES (1)\nGO\n" + command + "\nGO\n"})
			if !errors.As(err, &refused) || refused.Refusals[0].Line != 3 {
				t.Errorf("%s: %v", command, err)
			}
		}
		if got := count(); got != "2" {
			t.Errorf("refused runs left %s rows", got)
		}
	})
}
