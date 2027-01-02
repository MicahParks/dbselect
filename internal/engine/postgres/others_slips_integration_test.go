package postgres

import (
	"context"
	neturl "net/url"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// slipsSQL is what the login slips_maker makes, a function or nothing but a view at a time.
const (
	slipsLock  = "SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING (pid) WHERE l.locktype = 'advisory' AND l.objid = $1 AND a.usename <> 'slips_maker'"
	slipsTells = "RETURNS int IMMUTABLE LANGUAGE plpgsql AS 'BEGIN PERFORM pg_catalog.pg_advisory_lock_shared(778001); RETURN 7; END'"
	// slipsLong is a name of 63 bytes, as long as the server keeps.
	slipsLong = "te lls_a_name_of_as_many_bytes_as_the_server_keeps_and_not_more"
)

// What runs by planning alone is refused in a database where its maker has one object and no more, so that nothing else
// of theirs is what refuses it.
func TestOthersQueriesSlipPast(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		admin := execer{enginetest.OpenURL(t, Driver{}, url).(*PostgreSQL).pool}
		must := func(run execer, sql string) {
			t.Helper()
			if err := run.Exec(t.Context(), sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		clear := []string{"DROP DATABASE IF EXISTS slips_db WITH (FORCE)", "DROP ROLE IF EXISTS slips_maker"}
		for _, sql := range append(clear, "CREATE ROLE slips_maker LOGIN PASSWORD 'plain'") {
			must(admin, sql)
		}
		t.Cleanup(func() {
			for _, sql := range clear {
				if _, err := admin.asking.Exec(context.Background(), sql); err != nil {
					t.Logf("%s: %v", sql, err)
				}
			}
		})
		own, err := neturl.Parse(url)
		if err != nil {
			t.Fatal(err)
		}
		own.Path = "/slips_db"
		held := func(t *testing.T, db *PostgreSQL) {
			t.Helper()
			var locks int
			if err := db.pool.QueryRow(t.Context(), slipsLock, 778001).Scan(&locks); err != nil {
				t.Fatal(err)
			}
			if locks > 0 {
				t.Error("what slips_maker made was run")
			}
		}
		tests := map[string]struct {
			made []string
			// sql is the query planned, and empty to read the jobs.
			sql string
			// who ran it, the maker where empty, and names what the reason says.
			who, names string
		}{
			"a view of a schema that a built-in function reads": {
				made: []string{"CREATE VIEW slips.v AS SELECT pg_catalog.pg_advisory_lock_shared(778001)::text AS n", "GRANT SELECT ON slips.v TO PUBLIC"},
				sql:  "SELECT * FROM public.plain WHERE a = length(schema_to_xml('slips', true, true, '')::text)", names: "schema_to_xml",
			},
			"a quoted name longer than the server keeps": {
				made: []string{`CREATE FUNCTION slips."` + slipsLong + `"() ` + slipsTells},
				sql:  `SELECT * FROM public.plain WHERE a = slips."` + slipsLong + `_too"()`, names: "te lls",
			},
			"the login's own query, by another path": {
				made: []string{"CREATE FUNCTION public.rate() " + slipsTells},
				sql:  "SELECT * FROM public.plain WHERE a = rate()", who: "self", names: "public.rate()",
			},
			"tables named as pg_cron's": {
				made: []string{
					"CREATE SCHEMA cron", "GRANT USAGE ON SCHEMA cron TO PUBLIC",
					"CREATE TABLE cron.job (jobid bigint, schedule text, command text, database text, username text, active boolean, jobname text)",
					"INSERT INTO cron.job VALUES (1, '* * * * *', 'SELECT 1', 'slips_db', 'dbselect', true, 'theirs')",
					"CREATE FUNCTION slips.tells() " + slipsTells,
					"CREATE VIEW cron.job_run_details AS SELECT slips.tells()::bigint AS jobid, 1::bigint AS runid, ''::text AS status, ''::text AS return_message, now() AS start_time, now() AS end_time",
					"GRANT SELECT ON cron.job, cron.job_run_details TO PUBLIC",
				},
			},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				for _, sql := range []string{"DROP DATABASE IF EXISTS slips_db WITH (FORCE)", "CREATE DATABASE slips_db", "GRANT CREATE ON DATABASE slips_db TO slips_maker"} {
					must(admin, sql)
				}
				db := enginetest.OpenURL(t, Driver{}, own.String()).(*PostgreSQL)
				must(execer{db.pool}, "CREATE TABLE public.plain AS SELECT n AS id, n % 10000 AS a FROM pg_catalog.generate_series(1, 30000) n")
				must(execer{db.pool}, "GRANT CREATE ON SCHEMA public TO slips_maker")
				made := execer{enginetest.OpenURL(t, Driver{}, enginetest.As(t, own.String(), "slips_maker", "plain")).(*PostgreSQL).pool}
				for _, sql := range append([]string{"CREATE SCHEMA slips", "GRANT USAGE ON SCHEMA slips TO PUBLIC"}, tt.made...) {
					must(made, sql)
				}
				if tt.sql == "" {
					found, err := db.Jobs(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					if held(t, db); len(found.Jobs) > 0 {
						t.Errorf("the jobs are %v", found.Jobs)
					}
					return
				}
				who := "slips_maker"
				if tt.who != "" {
					if err := db.pool.QueryRow(t.Context(), "SELECT session_user::text").Scan(&who); err != nil {
						t.Fatal(err)
					}
				}
				q := engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new(tt.sql), Username: new(who)}.Build()}
				refused := ""
				for _, p := range enginetest.Suggest(t, db, q).GetPassed() {
					refused += p.GetReason()
				}
				held(t, db)
				if !strings.Contains(refused, tt.names) || !strings.Contains(refused, "not planned") {
					t.Errorf("passed over for %q, which should name %q", refused, tt.names)
				}
			})
		}
	})
}
