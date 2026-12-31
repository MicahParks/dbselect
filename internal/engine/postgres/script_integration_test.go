package postgres

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const scriptSetup = `\set ON_ERROR_STOP on
\set schema scripted
\echo building :schema
DROP SCHEMA IF EXISTS :"schema" CASCADE;
CREATE SCHEMA :"schema";
CREATE TYPE scripted.mood AS ENUM ('happy', 'sad');
CREATE DOMAIN scripted.percent AS integer DEFAULT 5 CHECK (VALUE BETWEEN 0 AND 100);
CREATE TABLE scripted.people (id integer PRIMARY KEY, name text NOT NULL, mood scripted.mood, share scripted.percent);
COMMENT ON TABLE scripted.people IS 'who';
COPY scripted.people (id, name, mood) FROM stdin;
1	Ada	happy
2	Gr;ace	\N
\.
CREATE TABLE scripted.pets (id integer GENERATED ALWAYS AS IDENTITY, owner integer REFERENCES scripted.people (id), "Nick" text);
CREATE INDEX pets_owner ON scripted.pets (owner);
CREATE VIEW scripted.names AS SELECT name FROM scripted.people;
CREATE MATERIALIZED VIEW scripted.kept AS SELECT name FROM scripted.people;
CREATE SEQUENCE scripted.ticket;
CREATE TABLE scripted.days (d date) PARTITION BY RANGE (d);
CREATE TABLE scripted.days_2026 PARTITION OF scripted.days FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
CREATE FUNCTION scripted.shout(s text) RETURNS text LANGUAGE sql IMMUTABLE AS $$ SELECT upper(s) $$;
CREATE PROCEDURE scripted.rest() LANGUAGE sql AS $$ SELECT 1 $$;
CREATE AGGREGATE scripted.total(integer) (SFUNC = int4pl, STYPE = integer);
CREATE FUNCTION scripted.stamp() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
\d is text here
  RETURN NEW;
END $$;
CREATE TRIGGER people_stamp BEFORE UPDATE ON scripted.people FOR EACH ROW EXECUTE FUNCTION scripted.stamp();
CREATE POLICY own ON scripted.people USING (id > 0);
GRANT SELECT ON scripted.people TO PUBLIC;
\pset null '-'
`

// TestPsqlScript runs a script as psql does: its variables, the rows under its COPY, and every command that answers from
// the catalog.
func TestPsqlScript(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		db := scriptDB(t, url, false)
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		// The function's body is PL/pgSQL's to read, and only when it is called.
		setup := strings.Replace(scriptSetup, `\d is text here`, `  -- \d is text here`, 1)
		run, err := enginetest.Script(t, console, engine.ExecParams{SQL: setup})
		if err != nil {
			t.Fatal(err)
		}
		defer enginetest.Exec(t, db, "DROP SCHEMA scripted CASCADE")
		for i, s := range run.Statements {
			if s.Failed != nil {
				t.Fatalf("statement %d: %v", i+1, s.Failed)
			}
		}
		if got := run.Statements[6].Tag; got != "COPY 2" {
			t.Errorf("the rows under COPY: %q", got)
		}
		if !slices.Contains(run.Said, "building scripted") {
			t.Errorf("said %q", run.Said)
		}

		for command, want := range map[string][]string{
			`\d scripted.*`:           {"scripted.people|name|text", "scripted.pets_owner|owner|integer"},
			`\d scripted.people`:      {"scripted.people|id|integer|NULL|not null|NULL", "|primary key|people_pkey|PRIMARY KEY (id)", "|index|people_pkey|", "|referenced by|", "|trigger|people_stamp|", "|policy|own|"},
			`\d+ scripted.people`:     {"|extended|", "|comment||who"},
			`\d scripted.pets`:        {"generated always as identity", "scripted.pets|Nick|text", "|foreign key|", "|index|pets_owner|"},
			`\d scripted.pets_owner`:  {"|index|scripted.pets_owner|CREATE INDEX pets_owner"},
			`\d scripted.ticket`:      {"scripted.ticket|last_value|", "|sequence||bigint from 1"},
			`\d scripted.days`:        {"|partition key||RANGE (d)", "|partition|scripted.days_2026|FOR VALUES"},
			`\d scripted.days_2026`:   {"|partition of|scripted.days|FOR VALUES"},
			`\d+ scripted.names`:      {"|definition||", "SELECT"},
			`\dt scripted.*`:          {"scripted|people|table|", "scripted|days|partitioned table|"},
			`\dt+ scripted.pe?ple`:    {"scripted|people|table|", "|who"},
			`\dt scripted.(pets|day)`: {"scripted|pets|table|"},
			`\dtv scripted.*`:         {"scripted|people|table|", "scripted|names|view|"},
			`\dv scripted.*`:          {"scripted|names|view|"},
			`\dm scripted.*`:          {"scripted|kept|materialized view|"},
			`\di scripted.*`:          {"scripted|pets_owner|index|", "|pets"},
			`\ds scripted.*`:          {"scripted|ticket|sequence|"},
			`\dtS pg_class`:           {"pg_catalog|pg_class|table|"},
			`\dE scripted.*`:          nil,
			`\dn`:                     {"scripted|"},
			`\dn+ scrip*`:             {"scripted|"},
			`\dnS`:                    {"pg_catalog|", "information_schema|"},
			`\du`:                     nil,
			`\dg+ *`:                  {"pg_monitor|"},
			`\df scripted.*`:          {"scripted|shout|text|s text|function", "scripted|rest|NULL|", "|procedure", "scripted|total|integer|integer|aggregate", "scripted|stamp|trigger||trigger"},
			`\df+ scripted.shout`:     {"|immutable|invoker|", "|sql|"},
			`\dfn scripted.*`:         {"scripted|shout|"},
			`\dfa scripted.*`:         {"scripted|total|"},
			`\dfp scripted.*`:         {"scripted|rest|"},
			`\dft scripted.*`:         {"scripted|stamp|"},
			`\dfw pg_catalog.rank`:    {"pg_catalog|rank|"},
			`\dT scripted.*`:          {"scripted|scripted.mood|", "scripted|scripted.percent|"},
			`\dT+ scripted.mood`:      {"{happy,sad}"},
			`\dD scripted.*`:          {"scripted|percent|integer|", "CHECK"},
			`\dx`:                     {"plpgsql|"},
			`\dp scripted.people`:     {"scripted|people|table|", "=r/", "|own"},
			`\z scripted.people`:      {"scripted|people|table|"},
			`\l`:                      {"template1|"},
			`\l+ template?`:           {"template0|", "pg_default"},
			`\sf scripted.shout`:      {"CREATE OR REPLACE FUNCTION scripted.shout"},
			`\sf scripted.shout(text)`: {
				"CREATE OR REPLACE FUNCTION scripted.shout"},
			`\sv scripted.names`: {"CREATE OR REPLACE VIEW scripted.names AS"},
			`\conninfo`:          {"dbselect"},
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
			if name, _, _ := strings.Cut(command, " "); run.Statements[0].Tag != strings.TrimRight(name, "+S") {
				t.Errorf("%s: tag %q", command, run.Statements[0].Tag)
			}
		}
		// Neither of these reads another object's name into its own.
		run, err = enginetest.Script(t, console, engine.ExecParams{SQL: `\dt scripted.p`})
		if err != nil || len(run.Statements[0].Sets) != 1 || len(run.Statements[0].Sets[0].Rows) != 0 {
			t.Errorf("a name that matches nothing: %+v, %v", run, err)
		}
		run, err = enginetest.Script(t, console, engine.ExecParams{SQL: "\\set id 2\n\\set who 'Gr;ace'\nSELECT name FROM scripted.people WHERE id = :id AND name = :'who' AND name LIKE '%;%'"})
		if err != nil || run.Statements[0].Failed != nil || run.Statements[0].Text() != "Gr;ace" {
			t.Errorf("a variable of the script's: %+v, %v", run, err)
		}
	})
}

func scriptDB(t *testing.T, url string, readOnly bool) engine.DB {
	t.Helper()
	db, err := Driver{}.Open(t.Context(), engine.Params{URL: url, Pooler: serverOf(url).pooler, PoolSize: 2, ConnectTimeout: 10 * time.Second, ReadOnly: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// TestPsqlScriptGuards: a command no run can hold stops the whole of it, and a COPY's rows are a write.
func TestPsqlScriptGuards(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		db := scriptDB(t, url, false)
		enginetest.Exec(t, db, "DROP TABLE IF EXISTS script_guard", "CREATE TABLE script_guard (v text)")
		defer enginetest.Exec(t, db, "DROP TABLE script_guard")
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		count := func() string {
			return enginetest.Value(t, console, "SELECT count(*) FROM script_guard")
		}

		var refused *engine.CommandsRefused
		run, err := enginetest.Script(t, console, engine.ExecParams{SQL: "INSERT INTO script_guard VALUES ('a');\n\\i more.sql\nSELECT 1;\n\\! ls"})
		if !errors.As(err, &refused) || len(refused.Refusals) != 2 || refused.Refusals[0].Line != 2 || refused.Refusals[1].Line != 4 || len(run.Statements) != 0 {
			t.Errorf("a script that includes a file: %v, %+v", err, run)
		}
		if got := count(); got != "0" {
			t.Errorf("a refused run wrote %s rows", got)
		}

		var confirm *engine.WritesNeedConfirming
		const copied = "\\echo rows\nCOPY script_guard FROM stdin;\na\nb\n\\.\n"
		if _, err = enginetest.Script(t, console, engine.ExecParams{SQL: copied, ConfirmWrites: true}); !errors.As(err, &confirm) || len(confirm.Statements) != 1 {
			t.Errorf("a COPY's rows, writes confirmed: %v", err)
		}
		if got := count(); got != "0" {
			t.Errorf("an unconfirmed COPY wrote %s rows", got)
		}
		if run, err = enginetest.Script(t, console, engine.ExecParams{SQL: copied}); err != nil || run.Statements[0].Failed != nil || count() != "2" {
			t.Errorf("a COPY's rows: %+v, %v", run, err)
		}

		// Text is sent as it stands where no one asked for commands: an AI client's, a chart's.
		if err := console.Execute(t.Context(), engine.ExecParams{SQL: `\dt`, MaxRows: 10}, nil); err == nil || errors.As(err, &refused) {
			t.Errorf(`\dt without commands: %v`, err)
		}

		if serverOf(url).pooler {
			return
		}
		reader, err := scriptDB(t, url, true).Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		run, err = enginetest.Script(t, reader, engine.ExecParams{SQL: copied})
		if err != nil || len(run.Statements) != 1 || run.Statements[0].Failed.GetCode() != "25006" {
			t.Errorf("a COPY's rows on a read-only connection: %+v, %v", run, err)
		}
		if got := count(); got != "2" {
			t.Errorf("a read-only connection wrote: %s rows", got)
		}
	})
}
