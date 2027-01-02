package postgres

import (
	"context"
	neturl "net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// auroraSQLs give a database what Amazon Aurora adds to PostgreSQL. A connection is to the instance its setting
// aurora.name has, each with a start and index counters of its own: orders-2 alone reads reader_b. The functions the
// server has for those are renamed in this database, since one built in is run whatever takes its name.
var auroraSQLs = []string{
	`CREATE TABLE public.instances (server_id text, session_id text, last_update_timestamp timestamptz)`,
	`CREATE TABLE public.everywhere (server_id text, session_id text, aws_region text)`,
	`CREATE FUNCTION pg_catalog.aurora_version() RETURNS varchar LANGUAGE sql AS $$ SELECT '17.4.0'::varchar $$`,
	`CREATE FUNCTION pg_catalog.aurora_db_instance_identifier() RETURNS varchar LANGUAGE sql STABLE AS $$ SELECT current_setting('aurora.name')::varchar $$`,
	`CREATE FUNCTION pg_catalog.aurora_replica_status(OUT server_id text, OUT session_id text, OUT durable_lsn bigint, OUT last_update_timestamp timestamptz) RETURNS SETOF record
	  LANGUAGE sql STABLE AS $$ SELECT server_id, session_id, 1::bigint, last_update_timestamp FROM public.instances $$`,
	`ALTER FUNCTION pg_catalog.pg_postmaster_start_time() RENAME TO started_builtin`,
	`CREATE FUNCTION pg_catalog.pg_postmaster_start_time() RETURNS timestamptz LANGUAGE sql STABLE AS $$ SELECT pg_catalog.to_timestamp(pg_catalog.hashtext(current_setting('aurora.name'))) $$`,
	`ALTER FUNCTION pg_catalog.pg_stat_get_numscans(oid) RENAME TO numscans_builtin`,
	`CREATE FUNCTION pg_catalog.pg_stat_get_numscans(x oid) RETURNS bigint LANGUAGE sql STABLE
	  AS $$ SELECT CASE WHEN x = pg_catalog.to_regclass('public.orders') OR x = pg_catalog.to_regclass('public.reader_b') AND current_setting('aurora.name') = 'orders-2' THEN 7 ELSE 0 END::bigint $$`,
	`CREATE TABLE public.orders (id int PRIMARY KEY, a int, b int, c int)`,
	`CREATE INDEX unused_a ON public.orders (a)`,
	`CREATE INDEX reader_b ON public.orders (b)`,
	`CREATE INDEX first_c ON public.orders (c)`,
	`CREATE INDEX second_c ON public.orders (c)`,
}

// TestAuroraReaders reads the report of a stand-in for an Aurora cluster: an index that only a reader uses has no DROP.
func TestAuroraReaders(t *testing.T) {
	for _, s := range servers {
		t.Run("PostgreSQL "+s.version, func(t *testing.T) {
			url := os.Getenv(s.env)
			if url == "" || s.pooler {
				t.Skipf("%s is not set, or a pooler's", s.env)
			}
			const database = "dbselect_aurora"
			admin := enginetest.OpenURL(t, Driver{}, url)
			drop := "DROP DATABASE IF EXISTS " + database + " WITH (FORCE)"
			enginetest.Exec(t, admin, drop, "CREATE DATABASE "+database+" TEMPLATE template0")
			t.Cleanup(func() { enginetest.Exec(t, admin, drop) })
			instance := func(name string) *PostgreSQL {
				u, err := neturl.Parse(enginetest.Database(t, url, database))
				if err != nil {
					t.Fatal(err)
				}
				q := u.Query()
				q.Set("aurora.name", name)
				u.RawQuery = q.Encode()
				return enginetest.OpenURL(t, Driver{}, u.String()).(*PostgreSQL)
			}
			writer, reader := instance("orders-1"), instance("orders-2")
			set := func(statements ...string) { t.Helper(); enginetest.Exec(t, writer, statements...) }
			set(auroraSQLs...)
			schemas := []string{"public"}
			// report is the writer's, with the instances given counted beside it.
			report := func(t *testing.T, beside ...*PostgreSQL) (found []string, said string) {
				t.Helper()
				facts := enginetest.Facts(t, writer, schemas)
				if !facts.UseRead {
					t.Fatalf("the counters were not read: %v", facts.Gaps)
				}
				for _, db := range beside {
					if err := facts.AddServer("reader", enginetest.Facts(t, db, schemas)); err != nil {
						t.Fatal(err)
					}
				}
				r := enginetest.Judged(t, writer, schemas, facts)
				for _, gap := range r.GetGaps() {
					said += gap.GetMessage() + "\n"
				}
				return enginetest.Told(r, "orders"), said + r.GetIndexUse().GetHeld() + "\n" + strings.Join(r.GetNotes(), "\n")
			}
			want := func(t *testing.T, found []string, said string, findings []string, words ...string) {
				t.Helper()
				if !slices.Equal(found, findings) {
					t.Errorf("found %q, want %q", found, findings)
				}
				for _, w := range words {
					if !strings.Contains(said, w) {
						t.Errorf("says %q, want %q", said, w)
					}
				}
			}
			held := []string{"duplicate second_c for first_c", "unused first_c", "unused reader_b", "unused unused_a"}
			counted := []string{"+duplicate second_c for first_c", "+unused unused_a", "unused first_c"}

			found, said := report(t)
			want(t, found, said, held, "could not be listed", "does not have this one")
			set("INSERT INTO instances VALUES ('orders-1', 'MASTER_SESSION_ID', NULL), ('orders-gone', 'uuid-gone', now() - interval '2 days')")
			found, said = report(t)
			want(t, found, said, []string{"+duplicate second_c for first_c", "+unused reader_b", "+unused unused_a", "unused first_c"})
			if strings.TrimSpace(said) != "" {
				t.Errorf("with no reader it says %q", said)
			}
			set("INSERT INTO instances VALUES ('orders-2', 'uuid-2', now())")
			found, said = report(t)
			want(t, found, said, held, "1 replica attached", "orders-2. Save a connection to each by its own endpoint")
			found, said = report(t, reader)
			want(t, found, said, counted)

			facts := enginetest.Facts(t, reader, schemas)
			if !facts.Standby {
				t.Error("a reader is taken for the writer")
			}
			if err := enginetest.Facts(t, writer, schemas).AddServer("writer", enginetest.Facts(t, instance("orders-1"), schemas)); err != engine.ErrCounted {
				t.Errorf("a second connection to the writer: %v", err)
			}

			set(`CREATE FUNCTION pg_catalog.aurora_global_db_instance_status(OUT server_id text, OUT session_id text, OUT aws_region text) RETURNS SETOF record LANGUAGE sql STABLE AS $$ SELECT * FROM public.everywhere $$`)
			found, said = report(t, reader)
			want(t, found, said, counted)
			set("INSERT INTO everywhere VALUES ('orders-1', 'MASTER_SESSION_ID', 'eu-west-1'), ('orders-2', 'uuid-2', 'eu-west-1'), ('orders-2', 'uuid-far', 'us-east-1')")
			found, said = report(t, reader)
			want(t, found, said, []string{"duplicate second_c for first_c", "unused first_c", "unused unused_a"}, "1 of the 2", "orders-2 in us-east-1")

			for name, refuse := range map[string][]string{
				"no list":             {"ALTER FUNCTION pg_catalog.aurora_replica_status() RENAME TO a_list", "ALTER FUNCTION pg_catalog.a_list() RENAME TO aurora_replica_status"},
				"a list refused":      {"ALTER TABLE instances RENAME TO instances_gone", "ALTER TABLE instances_gone RENAME TO instances"},
				"another list failed": {"ALTER TABLE everywhere RENAME TO everywhere_gone", "ALTER TABLE everywhere_gone RENAME TO everywhere"},
			} {
				t.Run(name, func(t *testing.T) {
					set(refuse[0])
					defer set(refuse[1])
					found, said := report(t)
					want(t, found, said, held, "could not be listed", "does not exist")
				})
			}
		})
	}
}

// TestReportOfOneServer refuses the counters of a connection that leads to another server than the report's first.
func TestReportOfOneServer(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		d := enginetest.OpenURL(t, Driver{}, url).(*PostgreSQL)
		f := &engine.IndexFacts{Instance: "another"}
		if err := d.indexUse(context.Background(), []string{"public"}, 140000, f, nil); err != engine.ErrServersMixed {
			t.Errorf("counters of another server: %v", err)
		}
	})
}
