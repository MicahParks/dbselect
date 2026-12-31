package postgres

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCockroachScript runs psql's commands, which CockroachDB's own client has too, on its catalog.
func TestCockroachScript(t *testing.T) {
	for name, raw := range cockroachServers(t) {
		t.Run(name, func(t *testing.T) {
			db := scriptDB(t, raw, false)
			console, err := db.Console(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer console.Close()
			for _, statement := range []string{"DROP TABLE IF EXISTS script_pets, script_people", "CREATE TABLE script_people (id INT PRIMARY KEY, name STRING NOT NULL)",
				"CREATE TABLE script_pets (id INT PRIMARY KEY, owner INT REFERENCES script_people (id), INDEX (owner))"} {
				enginetest.Exec(t, db, statement)
			}
			defer enginetest.Exec(t, db, "DROP TABLE script_pets, script_people")
			for command, want := range map[string]string{
				`\d script_pets`: "|foreign key|", `\d+ script_people`: "name", `\d`: "script_people", `\dt`: "script_people", `\dt+`: "script_people", `\di`: "script_pets",
				`\dtS pg_catalog.pg_c*`: "pg_class", `\ds`: "", `\dm`: "", `\dn`: "public", `\dn+`: "public", `\du`: "", `\df`: "", `\df pg_catalog.abs`: "abs",
				`\dT`: "", `\dT+`: "", `\dD`: "", `\dx`: "", `\dp`: "script_people", `\l`: "dbselect", `\l+`: "dbselect", `\sv pg_catalog.pg_class`: "", `\conninfo`: "dbselect",
			} {
				run, err := enginetest.Script(t, console, engine.ExecParams{SQL: command})
				if err != nil || len(run.Statements) != 1 || run.Statements[0].Failed != nil || !strings.Contains(run.Statements[0].Text(), want) {
					t.Errorf("%s: %+v, %v", command, run, err)
				}
			}
		})
	}
}
