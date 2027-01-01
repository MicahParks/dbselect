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

// TestAccessThroughAPooler has an AI client read and write through a pooler in transaction mode, which holds no
// read-only session: the server refuses each write sent as a read, and runs one a person approved.
func TestAccessThroughAPooler(t *testing.T) {
	for name, env := range map[string]string{
		"PgBouncer": "DBSELECT_TEST_PGBOUNCER_URL", "PgBouncer keeping prepared statements": "DBSELECT_TEST_PGBOUNCER_PREPARED_URL", "Supavisor": "DBSELECT_TEST_SUPAVISOR_URL",
	} {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(env)
			if raw == "" {
				t.Skipf("%s is not set", env)
			}
			const schema = "ai_pooled"
			owner, err := postgres.Driver{}.Open(t.Context(), engine.Params{URL: raw, Pooler: true})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(owner.Close)
			cfg := config.Default()
			cfg.MCPEnabled, cfg.MCPToken = true, testToken
			cfg.Connections = []config.Connection{
				{Name: "reading", URL: raw, Pooler: true, MCP: config.MCPReadOnly},
				{Name: "guarded", URL: raw, Pooler: true, MCP: config.MCPApproveWrites},
			}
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
			rows(drop + "; CREATE SCHEMA " + schema + "; CREATE TABLE " + schema + ".t (id int); INSERT INTO " + schema + ".t VALUES (1), (2); CREATE FUNCTION " +
				schema + ".writes() RETURNS int LANGUAGE plpgsql AS $$ BEGIN DELETE FROM " + schema + ".t; RETURN 1; END $$; " +
				"CREATE PROCEDURE " + schema + ".commits() LANGUAGE plpgsql AS $$ BEGIN COMMIT; DELETE FROM " + schema + ".t; END $$")
			defer rows(drop)

			p, session := s.person(t), s.client(t)
			count := "SELECT count(*) FROM " + schema + ".t"
			for _, connection := range []string{"reading", "guarded"} {
				ask := func(sql string) map[string]any { return map[string]any{"connection": connection, "sql": sql} }
				if text, failed := call(t, session, "query", ask(count), nil); failed || !strings.Contains(text, "2") {
					t.Errorf("a read on %s: %s", connection, text)
				}
				for sql, says := range map[string]string{
					"DELETE FROM " + schema + ".t":   "read-only transaction",
					"SELECT " + schema + ".writes()": "read-only transaction",
					"WITH gone AS (DELETE FROM " + schema + ".t RETURNING id) SELECT id FROM gone":      "read-only transaction",
					"CREATE TABLE " + schema + ".made (id int)":                                         "read-only transaction",
					"CALL " + schema + ".commits()":                                                     "",
					"COMMIT; DELETE FROM " + schema + ".t":                                              "",
					"BEGIN READ WRITE; DELETE FROM " + schema + ".t; COMMIT":                            "",
					"SET TRANSACTION READ WRITE; DELETE FROM " + schema + ".t":                          "",
					"SET default_transaction_read_only = off; DELETE FROM " + schema + ".t":             "",
					"SELECT set_config('transaction_read_only', 'off', false), " + schema + ".writes()": "",
				} {
					if text, failed := call(t, session, "query", ask(sql), nil); !failed || !strings.Contains(text, says) {
						t.Errorf("%s: failed = %v: %s", sql, failed, text)
					}
					if got := rows(count); got != "[[2]]" {
						t.Fatalf("after %s the rows are %s", sql, got)
					}
				}
			}
			if text, failed := call(t, session, "execute", map[string]any{"connection": "reading", "sql": "DELETE FROM " + schema + ".t"}, nil); !failed {
				t.Errorf("execute on a connection for reading: %s", text)
			}
			if got := p.record(); len(got) != 0 {
				t.Errorf("a read asked for %+v", got)
			}

			const one = "DELETE FROM " + schema + ".t WHERE id = 1"
			refused := begin(t, session, "execute", write(one))
			if err := p.approvals.Refuse(p.waits(t).ID, "not this one"); err != nil {
				t.Fatal(err)
			}
			if a := <-refused; !a.failed || !strings.Contains(a.text, "not this one") || rows(count) != "[[2]]" {
				t.Errorf("refused: failed = %v, rows %s: %s", a.failed, rows(count), a.text)
			}
			answers := begin(t, session, "execute", write(one))
			asked := p.waits(t)
			if got := rows(count); got != "[[2]]" {
				t.Errorf("rows = %s while the request waits", got)
			}
			p.approve(t, asked)
			if a := <-answers; a.failed || rows(count) != "[[1]]" {
				t.Errorf("approved: failed = %v, rows %s: %s", a.failed, rows(count), a.text)
			}
			// The next read has a transaction that cannot write, whichever connection the pooler lends it.
			if text, failed := call(t, session, "query", write("DELETE FROM "+schema+".t"), nil); !failed || rows(count) != "[[1]]" {
				t.Errorf("a write sent as a read after an approved one: %s", text)
			}
		})
	}
}
