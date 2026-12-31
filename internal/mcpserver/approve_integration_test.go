package mcpserver

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/postgres"
)

// TestApproveOnPostgres has a real server decide what is a write: one that hides in a function or a CTE is refused by
// the database where it was sent as a read, and waits for a person where it was sent as a write, with nothing begun.
func TestApproveOnPostgres(t *testing.T) {
	raw := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("DBSELECT_TEST_DATABASE_URL is not set")
	}
	const schema = "approve_test"
	owner, err := postgres.Driver{}.Open(t.Context(), engine.Params{URL: raw})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Close)
	cfg := config.Default()
	cfg.MCPEnabled, cfg.MCPToken = true, testToken
	cfg.Connections = []config.Connection{{Name: "guarded", URL: raw, MCP: config.MCPApproveWrites}}
	s := startWith(t, cfg, engine.Drivers{dbselectv1.Engine_ENGINE_POSTGRESQL: postgres.Driver{}})
	rows := func(sql string) string {
		t.Helper()
		results, err := s.run(t.Context(), owner, engine.ExecParams{SQL: sql}, "")
		if err != nil {
			t.Fatal(err)
		}
		last := results[len(results)-1]
		if last.Error != "" {
			t.Fatalf("%s: %s", sql, last.Error)
		}
		got, _ := json.Marshal(last.Rows)
		return string(got)
	}
	drop := "DROP SCHEMA IF EXISTS " + schema + " CASCADE"
	rows(drop + "; CREATE SCHEMA " + schema + `;
		CREATE TABLE ` + schema + `.t (id int);
		INSERT INTO ` + schema + `.t VALUES (1), (2);
		CREATE FUNCTION ` + schema + `.looks_like_a_read() RETURNS int LANGUAGE plpgsql AS $$ BEGIN DELETE FROM ` + schema + `.t WHERE id = 1; RETURN 1; END $$`)
	defer rows(drop)

	p, session := s.person(t), s.client(t)
	const inFunction = "SELECT " + schema + ".looks_like_a_read()"
	const inCTE = "WITH gone AS (DELETE FROM " + schema + ".t WHERE id = 2 RETURNING id) SELECT id FROM gone"
	for name, sql := range map[string]string{
		"in a function":                inFunction,
		"in a CTE":                     inCTE,
		"after a change of the guard":  "SET default_transaction_read_only = off; " + inFunction,
		"in a transaction that writes": "BEGIN READ WRITE; " + inFunction + "; COMMIT",
		"after ending the guard's":     "COMMIT; " + inFunction,
	} {
		t.Run("a write "+name+" sent as a read", func(t *testing.T) {
			if text, failed := call(t, session, "query", write(sql), nil); !failed {
				t.Errorf("it ran: %s", text)
			}
		})
	}
	if got := p.record(); len(got) != 0 {
		t.Errorf("query asked for %+v", got)
	}
	count := "SELECT count(*) FROM " + schema + ".t"
	if got := rows(count); got != "[[2]]" {
		t.Fatalf("rows = %s", got)
	}

	for name, sql := range map[string]string{"in a function": inFunction, "in a CTE": inCTE} {
		t.Run("a write "+name+" sent as a write", func(t *testing.T) {
			before := rows(count)
			answers := begin(t, session, "execute", write(sql))
			asked := p.waits(t)
			if asked.Text != sql || asked.Username != "dbselect" || asked.Database != "dbselect" {
				t.Errorf("the window shows %+v", asked)
			}
			held := rows("SELECT count(*) FROM pg_locks WHERE relation = '" + schema + ".t'::regclass AND pid <> pg_backend_pid()")
			if held != "[[0]]" {
				t.Errorf("%s locks are held while the request waits", held)
			}
			if after := rows(count); after != before {
				t.Errorf("rows = %s before an approval, were %s", after, before)
			}
			// What another session changes meanwhile waits for nothing.
			rows("SET lock_timeout = '1s'; ALTER TABLE " + schema + ".t ALTER COLUMN id SET STATISTICS 10")
			p.approve(t, asked)
			if a := <-answers; a.failed || !strings.Contains(a.text, `"rows"`) {
				t.Errorf("failed = %v: %s", a.failed, a.text)
			}
			if after := rows(count); after == before {
				t.Errorf("rows = %s after the approval", after)
			}
		})
	}
}
