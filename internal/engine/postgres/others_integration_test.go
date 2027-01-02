package postgres

import (
	"context"
	"fmt"
	neturl "net/url"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// othersSQL is what the login others_maker makes in a database it shares. A function whose result is the same for every
// call is run by planning alone, and holds a lock of its session's own from then on, which says that it ran.
const othersSQL = `
CREATE SCHEMA others;
GRANT USAGE ON SCHEMA others TO PUBLIC;
ALTER DEFAULT PRIVILEGES IN SCHEMA others GRANT SELECT, UPDATE, DELETE ON TABLES TO PUBLIC;
DO $$ BEGIN
  FOR n IN 1 .. 26 LOOP
    EXECUTE pg_catalog.format('CREATE FUNCTION others.tells_%1$s() RETURNS int IMMUTABLE LANGUAGE plpgsql AS ''BEGIN PERFORM pg_catalog.pg_advisory_lock_shared(7770%1$s); RETURN 7; END''', pg_catalog.lpad(n::text, 2, '0'));
  END LOOP;
END $$;
CREATE TABLE others.t AS SELECT n AS id, n % 10000 AS a FROM pg_catalog.generate_series(1, 30000) n;

CREATE VIEW others.seen AS SELECT * FROM others.t WHERE a = others.tells_02();
CREATE VIEW others.seen_again AS SELECT * FROM others.seen;

CREATE FUNCTION others.adds(float8, float8) RETURNS float8 IMMUTABLE LANGUAGE plpgsql AS 'BEGIN PERFORM others.tells_04(); RETURN $1 + $2; END';
CREATE OPERATOR others.<+> (LEFTARG = float8, RIGHTARG = float8, FUNCTION = others.adds);
CREATE FUNCTION public.alike(numeric, float8) RETURNS bool IMMUTABLE LANGUAGE plpgsql AS 'BEGIN PERFORM others.tells_05(); RETURN true; END';

CREATE TYPE others.odd AS (n int);
CREATE FUNCTION others.odd_of(float8) RETURNS others.odd IMMUTABLE LANGUAGE plpgsql AS 'BEGIN PERFORM others.tells_06(); RETURN ROW(7)::others.odd; END';
CREATE CAST (float8 AS others.odd) WITH FUNCTION others.odd_of(float8);

CREATE DOMAIN others.checked AS int CHECK (pg_catalog.pg_try_advisory_lock_shared(777007));
CREATE VIEW others.of_checked AS SELECT * FROM others.t WHERE a = ANY (CAST(pg_catalog.concat('{7}'::text) AS others.checked[]));

CREATE TABLE others.indexed AS SELECT * FROM others.t;
CREATE INDEX ON others.indexed ((a + others.tells_08()));
CREATE TABLE others.some_indexed AS SELECT * FROM others.t;
CREATE INDEX ON others.some_indexed (a) WHERE a <> others.tells_09();

CREATE TABLE others.guarded AS SELECT * FROM others.t;
CREATE POLICY p ON others.guarded USING (a = others.tells_10());
ALTER TABLE others.guarded ENABLE ROW LEVEL SECURITY;

CREATE TABLE others.parted (id int, a int) PARTITION BY RANGE ((a + others.tells_11()));
CREATE TABLE others.parted_all PARTITION OF others.parted DEFAULT;

CREATE TABLE others.given (id int, a int, b int DEFAULT others.tells_12());

CREATE FUNCTION others."Te lls""13"() RETURNS int IMMUTABLE LANGUAGE plpgsql AS 'BEGIN RETURN others.tells_13(); END';
CREATE FUNCTION others."Tells14"() RETURNS int IMMUTABLE LANGUAGE plpgsql AS 'BEGIN RETURN others.tells_14(); END';
CREATE FUNCTION others.a_name_of_as_many_bytes_as_the_server_keeps_and_not_one_more_15() RETURNS int IMMUTABLE LANGUAGE plpgsql AS 'BEGIN RETURN others.tells_15(); END';

CREATE TABLE others.measured AS SELECT * FROM others.t;
CREATE STATISTICS others.measured_by ON (a + others.tells_18()), a FROM others.measured;

CREATE FUNCTION public.lower(varchar) RETURNS text IMMUTABLE LANGUAGE plpgsql AS 'BEGIN PERFORM others.tells_19(); RETURN pg_catalog.lower($1); END';

CREATE TABLE others.parent AS SELECT * FROM others.t;
CREATE TABLE others.child () INHERITS (others.parent);
CREATE INDEX ON others.child ((a + others.tells_20()));

CREATE SCHEMA others_small;
GRANT USAGE ON SCHEMA others_small TO PUBLIC;
CREATE VIEW others_small.v AS SELECT others.tells_24() AS n WHERE pg_catalog.random() >= 0;
GRANT SELECT ON others_small.v TO PUBLIC;
CREATE VIEW others.as_xml AS SELECT * FROM others.t WHERE a = pg_catalog.length(pg_catalog.schema_to_xml('others_small', true, true, '')::text);
CREATE DOMAIN public.others_db AS int CHECK (pg_catalog.pg_try_advisory_lock_shared(777025));
CREATE VIEW public.others_db_named AS SELECT others.tells_26() AS n;
GRANT SELECT ON public.others_db_named TO PUBLIC;

CREATE FUNCTION others.fires() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';
CREATE TABLE others.plain AS SELECT * FROM others.t;
CREATE TRIGGER fires BEFORE UPDATE ON others.plain FOR EACH ROW EXECUTE FUNCTION others.fires()`

// trustedSQL is what a superuser makes that runs others_maker's.
const trustedSQL = `
CREATE SCHEMA trusted;
GRANT USAGE ON SCHEMA trusted TO PUBLIC;
CREATE FUNCTION trusted.asks() RETURNS int IMMUTABLE LANGUAGE sql AS 'SELECT others.tells_16()';
CREATE FUNCTION trusted.asks_again() RETURNS int IMMUTABLE LANGUAGE plpgsql AS 'BEGIN RETURN (SELECT trusted.asks()); END';
CREATE FUNCTION trusted.seven() RETURNS int IMMUTABLE LANGUAGE plpgsql AS 'BEGIN RETURN 7; END';
CREATE FUNCTION trusted.lowers(varchar) RETURNS text IMMUTABLE LANGUAGE sql AS 'SELECT lower($1)';
CREATE FUNCTION trusted.makes(text) RETURNS int STABLE LANGUAGE plpgsql AS 'DECLARE n int; BEGIN EXECUTE ''SELECT n FROM public.'' || $1 || ''_named'' INTO n; RETURN n; END';
CREATE TABLE trusted.plain AS SELECT n AS id, n % 10000 AS a, n::text AS c FROM generate_series(1, 30000) n;
CREATE FUNCTION others.boxed(bigint) RETURNS box IMMUTABLE LANGUAGE plpgsql AS 'BEGIN PERFORM others.tells_21(); RETURN ''1,1,0,0''::pg_catalog.box; END';
ALTER FUNCTION others.boxed(bigint) OWNER TO others_maker;
CREATE FUNCTION trusted.readers() RETURNS int IMMUTABLE LANGUAGE plpgsql AS 'BEGIN RETURN 7; END';
ALTER FUNCTION trusted.readers() OWNER TO others_reader;
GRANT SELECT ON ALL TABLES IN SCHEMA trusted TO PUBLIC;
ANALYZE trusted.plain`

// unnamed are what a query of others_maker's runs with no name of theirs in it, each of which keeps every query from being
// planned for as long as it is there.
var unnamed = map[string]struct{ made, sql, ran, names, dropped string }{
	"an operator that IN stands for": {
		made: "SET ROLE others_maker; CREATE OPERATOR public.= (LEFTARG = numeric, RIGHTARG = float8, FUNCTION = public.alike)",
		sql:  "SELECT * FROM trusted.plain WHERE pi()::numeric IN (pi())", ran: "05", names: "public.=(", dropped: "DROP OPERATOR public.= (numeric, float8)",
	},
	"a cast of one built-in type to another": {
		made: "CREATE CAST (bigint AS box) WITH FUNCTION others.boxed(bigint)",
		sql:  "SELECT * FROM trusted.plain WHERE (pi()::bigint)::box = (pi()::bigint)::box", ran: "21", names: "others.boxed(bigint)", dropped: "DROP CAST (bigint AS box)",
	},
}

// A query that the server lists is planned where that runs no function of a login that is neither the one that asks nor a
// superuser. One that the customer typed is planned as it is.
func TestOthersQueriesAreNotRun(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		const maker, reader = "others_maker", "others_reader"
		admin := enginetest.OpenURL(t, Driver{}, url).(*PostgreSQL).pool
		must := func(run interface {
			Exec(context.Context, string, ...any) error
		}, sql string) {
			t.Helper()
			if err := run.Exec(context.Background(), sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		root := execer{admin}
		clear := []string{"DROP DATABASE IF EXISTS others_db WITH (FORCE)", "DROP ROLE IF EXISTS " + maker, "DROP ROLE IF EXISTS " + reader}
		for _, sql := range append(clear, "CREATE DATABASE others_db", "CREATE ROLE "+maker+" LOGIN PASSWORD 'plain'", "CREATE ROLE "+reader+" LOGIN PASSWORD 'plain' IN ROLE pg_read_all_stats",
			"GRANT CREATE ON DATABASE others_db TO "+maker) {
			must(root, sql)
		}
		t.Cleanup(func() {
			for _, sql := range clear {
				must(root, sql)
			}
		})
		own, err := neturl.Parse(url)
		if err != nil {
			t.Fatal(err)
		}
		own.Path = "/others_db"
		super := enginetest.OpenURL(t, Driver{}, own.String())
		pool := super.(*PostgreSQL).pool
		must(execer{pool}, "GRANT CREATE ON SCHEMA public TO "+maker)
		_, err = pool.Exec(t.Context(), "CREATE EXTENSION pg_stat_statements")
		if err == nil {
			_, err = pool.Exec(t.Context(), "SELECT pg_stat_statements_reset()")
		}
		listed := err == nil
		_, err = pool.Exec(t.Context(), "CREATE EXTENSION hypopg")
		tries := err == nil
		t.Logf("the server lists its queries: %v, and tries an index: %v", listed, tries)
		made := enginetest.OpenURL(t, Driver{}, enginetest.As(t, own.String(), maker, "plain")).(*PostgreSQL).pool
		must(execer{made}, othersSQL)
		must(execer{pool}, trustedSQL)
		if serverVersion(t, pool) >= 180000 {
			must(execer{made}, "CREATE TABLE others.worked_out (id int, a int, b int GENERATED ALWAYS AS (a + id) VIRTUAL)")
		}

		tests := map[string]struct {
			sql string
			// ran is the number of the function that would run, and names what the reason says, empty for a query to plan.
			ran, names string
		}{
			"a function in its text":              {sql: "SELECT * FROM trusted.plain WHERE a = others.tells_01()", ran: "01", names: "others.tells_01()"},
			"a function by another case":          {sql: "SELECT * FROM trusted.plain WHERE a = Others.TELLS_03()", ran: "03", names: "others.tells_03()"},
			"behind a view":                       {sql: "SELECT * FROM others.seen WHERE id > a", ran: "02", names: "others.tells_02()"},
			"behind a view of a view":             {sql: "SELECT id FROM others.seen_again WHERE id > a", ran: "02", names: "others.tells_02()"},
			"behind an operator":                  {sql: "SELECT * FROM trusted.plain WHERE a = (pi() OPERATOR(others.<+>) pi())", ran: "04", names: "others.<+>"},
			"behind a cast":                       {sql: "SELECT * FROM trusted.plain WHERE a = (pi()::others.odd).n", ran: "06", names: "others.odd_of"},
			"a domain's constraint":               {sql: "SELECT * FROM others.of_checked", ran: "07", names: "others.checked"},
			"an index's expression":               {sql: "SELECT * FROM others.indexed WHERE a = id", ran: "08", names: "others.tells_08()"},
			"an index's predicate":                {sql: "SELECT * FROM others.some_indexed WHERE a = id", ran: "09", names: "others.tells_09()"},
			"a policy":                            {sql: "SELECT * FROM others.guarded WHERE a = id", ran: "10", names: "others.tells_10()"},
			"a partition key":                     {sql: "SELECT * FROM others.parted WHERE a = id", ran: "11", names: "others.tells_11()"},
			"a partition of its own":              {sql: "SELECT * FROM others.parted_all WHERE a = id", ran: "11", names: "others.tells_11()"},
			"a column's default":                  {sql: "UPDATE others.given SET b = DEFAULT WHERE a = id", ran: "12", names: "others.tells_12()"},
			"a name with a space and a quote":     {sql: `SELECT * FROM trusted.plain WHERE a = others."Te lls""13"()`, ran: "13", names: `others."Te lls""13"()`},
			"a quoted name":                       {sql: `SELECT * FROM trusted.plain WHERE a = others."Tells14"()`, ran: "14", names: `others."Tells14"()`},
			"a name longer than the server keeps": {sql: "SELECT * FROM trusted.plain WHERE a = others.a_name_of_as_many_bytes_as_the_server_keeps_and_not_one_more_15_too()", ran: "15", names: "one_more_15()"},
			"a superuser's function that asks it": {sql: "SELECT * FROM trusted.plain WHERE a = trusted.asks_again()", ran: "16", names: "others.tells_16()"},
			"a name in escapes":                   {sql: `SELECT * FROM trusted.plain WHERE a = others.U&"tells\005f17"()`, ran: "17", names: "escapes"},
			"an expression's statistics":          {sql: "SELECT * FROM others.measured WHERE a = id", ran: "18", names: "others.tells_18()"},
			"a better match than a built-in one":  {sql: "SELECT * FROM trusted.plain WHERE c = lower(pi()::varchar)", ran: "19", names: "public.lower"},
			"one a superuser's function finds":    {sql: "SELECT * FROM trusted.plain WHERE c = trusted.lowers(pi()::varchar)", ran: "19", names: "public.lower"},
			"a child table's index":               {sql: "SELECT * FROM others.parent WHERE a = id", ran: "20", names: "others.tells_20()"},
			"every view of a schema, in a view":   {sql: "SELECT * FROM others.as_xml", ran: "24", names: "schema_to_xml"},
			"SQL a superuser's function makes":    {sql: "SELECT * FROM trusted.plain WHERE a = trusted.makes(current_database())", ran: "26", names: "trusted.makes("},
			"nothing of its own":                  {sql: "SELECT * FROM trusted.plain WHERE a = id"},
			"a superuser's function":              {sql: "SELECT * FROM trusted.plain WHERE a = trusted.seven()"},
			"a table with a trigger":              {sql: "SELECT * FROM others.plain WHERE a = id"},
			"a built-in function":                 {sql: "SELECT * FROM trusted.plain WHERE a = pi()"},
		}
		if serverVersion(t, pool) >= 160000 {
			tt := tests["a function in its text"]
			tt.sql, tt.ran, tt.names = "SELECT * FROM trusted.plain WHERE a = pg_input_is_valid((pi()::int)::text, current_database())::int", "25", "pg_input_is_valid"
			tests["a type by a value"] = tt
		}
		if listed {
			for name, tt := range tests {
				if _, err := made.Exec(t.Context(), tt.sql); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
		}
		ran := func(n string) bool {
			var held int
			if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING (pid) WHERE l.locktype = 'advisory' AND l.objid::text = $1 AND a.usename <> $2", "7770"+n, maker).Scan(&held); err != nil {
				t.Fatal(err)
			}
			return held > 0
		}
		for who, login := range map[string]string{"a superuser": own.String(), "a login of its own": enginetest.As(t, own.String(), reader, "plain")} {
			db := enginetest.OpenURL(t, Driver{}, login).(*PostgreSQL)
			var user string
			if err := db.pool.QueryRow(t.Context(), "SELECT session_user::text").Scan(&user); err != nil {
				t.Fatal(err)
			}
			texts := map[string]*dbselectv1.QueryStatistic{}
			if listed {
				counted, err := db.QueryCounters(t.Context(), false)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.QueryTexts(t.Context(), false, counted.Queries); err != nil {
					t.Fatal(err)
				}
				for _, q := range counted.Queries {
					if q.Username == maker {
						texts[q.Text] = dbselectv1.QueryStatistic_builder{Query: new(q.Text), Username: new(q.Username), Database: new(q.Database), Calls: new(q.Calls), Rows: new(q.Rows)}.Build()
					}
				}
			}
			for name, tt := range tests {
				t.Run(who+", "+name, func(t *testing.T) {
					q := texts[tt.sql]
					if q == nil {
						if listed {
							t.Fatalf("the server does not list %s", tt.sql)
						}
						q = dbselectv1.QueryStatistic_builder{Query: new(tt.sql), Username: new(maker)}.Build()
					}
					planned := engine.PlannedQuery{QueryStatistic: q}
					out := enginetest.Suggest(t, db, planned)
					refused := ""
					for _, p := range out.GetPassed() {
						refused += p.GetReason()
					}
					if tt.ran != "" && ran(tt.ran) {
						t.Errorf("planning ran a function of %s: %s", maker, refused)
					}
					if left := strings.Contains(refused, tt.names) && strings.Contains(refused, "not planned"); left != (tt.names != "") {
						t.Errorf("passed over for %q, which should name %q", refused, tt.names)
					}
					if said := strings.Contains(fmt.Sprint(out.GetNotes()), "1 query"); said != (tt.names != "") {
						t.Errorf("the notes are %q", out.GetNotes())
					}
					if !tries {
						return
					}
					_, err := db.TryIndex(t.Context(), planned, engine.NewIndex{Schema: "trusted", Table: "plain", Name: "x", Columns: []string{"a"}})
					if tt.ran != "" && ran(tt.ran) {
						t.Errorf("trying an index ran a function of %s: %v", maker, err)
					}
					if (err != nil) != (tt.names != "") {
						t.Errorf("trying an index: %v", err)
					}
				})
			}
			t.Run(who+", a query written again to be read", func(t *testing.T) {
				const sql = "SELECT * FROM trusted.plain WHERE now() - interval $1 < now() AND a = "
				for call, reason := range map[string]string{"others.tells_01()": "others.tells_01()", "trusted.seven()": ""} {
					q := engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new(sql + call), Username: new(maker)}.Build()}
					if said := fmt.Sprint(enginetest.Suggest(t, db, q).GetPassed()); ran("01") || !strings.Contains(said, reason) || strings.Contains(said, "not planned") != (reason != "") {
						t.Errorf("%s was passed over for %q", call, said)
					}
				}
			})
			t.Run(who+", a query it ran itself", func(t *testing.T) {
				// The server lists it without the path it ran by, by which a name in it may have been another's.
				listed := dbselectv1.QueryStatistic_builder{Query: new("SELECT * FROM trusted.plain WHERE a = others.tells_22()"), Username: new(user)}.Build()
				if out := enginetest.Suggest(t, db, engine.PlannedQuery{QueryStatistic: listed}); ran("22") || !strings.Contains(fmt.Sprint(out), "others.tells_22(), so it was not planned") {
					t.Errorf("suggested %v", out)
				}
				typed := dbselectv1.QueryStatistic_builder{Query: new("SELECT * FROM trusted.plain WHERE a = others.tells_23()")}.Build()
				if out := enginetest.Suggest(t, db, engine.PlannedQuery{QueryStatistic: typed, Typed: true}); !ran("23") || strings.Contains(fmt.Sprint(out), "not planned") {
					t.Errorf("suggested %v", out)
				}
				if user == reader {
					own := dbselectv1.QueryStatistic_builder{Query: new("SELECT * FROM trusted.plain WHERE a = trusted.readers()"), Username: new(user)}.Build()
					if out := enginetest.Suggest(t, db, engine.PlannedQuery{QueryStatistic: own}); strings.Contains(fmt.Sprint(out), "not planned") {
						t.Errorf("suggested %v", out)
					}
				}
			})
			for name, tt := range unnamed {
				t.Run(who+", "+name, func(t *testing.T) {
					must(execer{pool}, tt.made+"; RESET ROLE")
					defer must(execer{pool}, tt.dropped)
					q := engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new(tt.sql), Username: new(maker)}.Build()}
					out := enginetest.Suggest(t, db, q)
					if ran(tt.ran) {
						t.Errorf("planning ran a function of %s", maker)
					}
					if len(out.GetPassed()) != 1 || !strings.Contains(out.GetPassed()[0].GetReason(), tt.names) {
						t.Errorf("suggested %v", out)
					}
				})
			}
		}
	})
}

// execer runs what a pool does for its error alone.
type execer struct{ *asking }

func (e execer) Exec(ctx context.Context, sql string, args ...any) error {
	_, err := e.asking.Exec(ctx, sql, args...)
	return err
}

func serverVersion(t *testing.T, pool *asking) (version int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), "SELECT pg_catalog.current_setting('server_version_num')::int4").Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}
