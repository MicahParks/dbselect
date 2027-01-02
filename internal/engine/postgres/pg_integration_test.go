package postgres

import (
	"context"
	"errors"
	"fmt"
	neturl "net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const testSchemaSQL = `
DROP SCHEMA IF EXISTS pgtest CASCADE;
CREATE SCHEMA pgtest;
CREATE TYPE pgtest.mood AS ENUM ('happy', 'sad');
CREATE TABLE pgtest.people (
    id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    mood pgtest.mood,
    score numeric(5, 2) DEFAULT 1.5,
    born date,
    profile jsonb,
    tags text[]
);
COMMENT ON TABLE pgtest.people IS 'test people';
COMMENT ON COLUMN pgtest.people.name IS 'full name';
CREATE TABLE pgtest.pets (
    id serial PRIMARY KEY,
    owner_id integer NOT NULL REFERENCES pgtest.people (id) ON DELETE CASCADE,
    name text NOT NULL
);
CREATE INDEX pets_owner_idx ON pgtest.pets (owner_id);
CREATE TABLE pgtest.nokey (v text);
CREATE TABLE pgtest.codes (code text NOT NULL, region text NOT NULL, alt text, note text);
CREATE UNIQUE INDEX codes_a_alt ON pgtest.codes (alt);
CREATE UNIQUE INDEX codes_a_lower ON pgtest.codes (lower(region));
CREATE UNIQUE INDEX codes_a_partial ON pgtest.codes (region) WHERE region <> '';
ALTER TABLE pgtest.codes ADD CONSTRAINT codes_b_pair UNIQUE (region, code);
ALTER TABLE pgtest.codes ADD CONSTRAINT codes_c_code UNIQUE (code) INCLUDE (alt);
INSERT INTO pgtest.codes VALUES ('a', 'x', NULL, NULL), ('b', 'y', NULL, NULL);
CREATE TABLE pgtest.visits (id serial PRIMARY KEY, pet_id integer REFERENCES pgtest.pets (id), note text);
ALTER TABLE pgtest.people ADD COLUMN mentor_id integer REFERENCES pgtest.people (id);
CREATE VIEW pgtest.names AS SELECT id, name FROM pgtest.people;
CREATE SEQUENCE pgtest.ticket_seq;
CREATE FUNCTION pgtest.shout(s text) RETURNS text LANGUAGE sql IMMUTABLE AS $$ SELECT upper(s) $$;
INSERT INTO pgtest.people (name, mood, score, born, profile, tags)
SELECT 'person ' || i, CASE WHEN i % 2 = 0 THEN 'happy' ELSE 'sad' END::pgtest.mood, i * 1.25,
       date '2000-01-01' + i, jsonb_build_object('n', i), ARRAY['t' || (i % 3)]
FROM generate_series(1, 50) AS i;
INSERT INTO pgtest.pets (owner_id, name) VALUES (1, 'rex'), (1, 'tom'), (2, 'ace');
INSERT INTO pgtest.visits (pet_id, note) VALUES (1, 'shots'), (1, 'checkup'), (3, 'checkup');
UPDATE pgtest.people SET mentor_id = 1 WHERE id IN (3, 4);
ANALYZE pgtest.people;`

// server is one the suite runs on, while its URL is set: pooler reaches it through a pooler in transaction mode, and
// renames a pooler that names its server connections its own, as Supavisor's are "Supavisor".
type server struct {
	version, env    string
	pooler, renames bool
}

// servers are the newest, the compose profile versions' older ones, then the newest through the profile poolers in
// transaction mode, each pooling a database of its own: a PgBouncer keeping no client's statement prepared by name,
// one keeping them, and Supavisor.
var servers = []server{
	{version: "19", env: "DBSELECT_TEST_DATABASE_URL"},
	{version: "18", env: "DBSELECT_TEST_POSTGRES18_URL"},
	{version: "17", env: "DBSELECT_TEST_POSTGRES17_URL"},
	{version: "16", env: "DBSELECT_TEST_POSTGRES16_URL"},
	{version: "15", env: "DBSELECT_TEST_POSTGRES15_URL"},
	{version: "14", env: "DBSELECT_TEST_POSTGRES14_URL"},
	{version: "19 through PgBouncer", env: "DBSELECT_TEST_PGBOUNCER_URL", pooler: true},
	{version: "19 through PgBouncer keeping prepared statements", env: "DBSELECT_TEST_PGBOUNCER_PREPARED_URL", pooler: true},
	{version: "19 through Supavisor", env: "DBSELECT_TEST_SUPAVISOR_URL", pooler: true, renames: true},
}

// sessionless skips a test of what a session holds on a server the suite reaches through a pooler, which refuses it
// (TestPooler).
func sessionless(t *testing.T, url string) {
	t.Helper()
	if serverOf(url).pooler {
		t.Skip("a pooler holds no session: TestPooler")
	}
}

// serverOf is the server the suite reaches at url.
func serverOf(url string) server {
	for _, s := range servers {
		if os.Getenv(s.env) == url {
			return s
		}
	}
	if p, ok := plantedByURL.Load(url); ok {
		return p.(*planted).server
	}
	return server{}
}

// unplanted are the tests that run without traps: those whose own fixtures name what the traps take the place of, and
// the debugger's, which has a test of its own for them.
var unplanted = regexp.MustCompile(`^Test(Dependencies|Fill|Compare|Debug|CheckDebug)`)

// eachServer runs test on each server whose URL is set, in a database where another login has made an operator and a
// function for every name the app's statements use (plant), and fails where a statement of the app's ran one. A pooler
// reaches one database alone, which has none.
func eachServer(t *testing.T, test func(t *testing.T, url string)) {
	for _, s := range servers {
		t.Run("PostgreSQL "+s.version, func(t *testing.T) {
			t.Parallel()
			url := os.Getenv(s.env)
			if url == "" {
				t.Skipf("%s is not set", s.env)
			}
			if s.pooler || unplanted.MatchString(t.Name()) {
				test(t, url)
				return
			}
			p := plantedOn(t, s, url)
			defer p.fell(t)
			test(t, p.url)
		})
	}
}

// testDB opens the server at url with the suite's schema made again, which the tests that run alone share.
func testDB(t *testing.T, url string) *DB {
	t.Helper()
	db := openDB(t, url)
	if _, err := db.pool.Exec(context.Background(), testSchemaSQL); err != nil {
		t.Fatal(err)
	}
	return db
}

// openDB opens the server at url for a test whose schema is its own, which may run beside the others (t.Parallel).
func openDB(t *testing.T, url string) *DB {
	t.Helper()
	params := engine.Params{URL: url, Pooler: serverOf(url).pooler, PoolSize: 4, ApplicationName: "dbselect/test", ConnectTimeout: 10 * time.Second}
	dsn, err := dsnOf(params)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := plantedByURL.Load(url); ok {
		cfg.ConnConfig.Tracer = p.(*planted).witness
	}
	db, err := open(context.Background(), nil, cfg, params)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func TestCatalog(t *testing.T) { eachServer(t, testCatalog) }

func testCatalog(t *testing.T, url string) {
	db := testDB(t, url)
	if got := db.Info().DefaultSchema; got != "public" {
		t.Errorf("default schema = %q", got)
	}
	schemas, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var pgtest *dbselectv1.Schema
	for _, s := range schemas {
		if s.GetName() == "pg_catalog" {
			t.Fatal("system schema listed without includeSystem")
		}
		if s.GetName() == "pgtest" {
			pgtest = s
		}
	}
	if pgtest == nil {
		t.Fatal("pgtest schema missing")
	}
	relations := map[string]*dbselectv1.Relation{}
	for _, r := range pgtest.GetRelations() {
		relations[r.GetName()] = r
	}
	if people := relations["people"]; people == nil || people.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE ||
		people.GetComment() != "test people" || people.GetEstimatedRows() != 50 || strings.Join(people.GetColumns(), ",") != "id,name,mood,score,born,profile,tags,mentor_id" {
		t.Fatalf("people relation = %v", people)
	}
	if names := relations["names"]; names == nil || names.GetKind() != dbselectv1.RelationKind_RELATION_KIND_VIEW {
		t.Fatalf("names relation = %v", names)
	}
	if len(pgtest.GetRoutines()) != 1 || pgtest.GetRoutines()[0].GetName() != "shout" || pgtest.GetRoutines()[0].GetArguments() != "s text" {
		t.Fatalf("routines = %v", pgtest.GetRoutines())
	}
	if len(pgtest.GetSequences()) < 1 || len(pgtest.GetEnumTypes()) != 1 || strings.Join(pgtest.GetEnumTypes()[0].GetLabels(), ",") != "happy,sad" {
		t.Fatalf("sequences = %v, enums = %v", pgtest.GetSequences(), pgtest.GetEnumTypes())
	}

	withSystem, err := db.Catalog(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(withSystem) <= len(schemas) {
		t.Fatal("includeSystem added no schemas")
	}
}

func TestRelation(t *testing.T) { eachServer(t, testRelation) }

func testRelation(t *testing.T, url string) {
	db := testDB(t, url)
	r, err := db.Relation(t.Context(), "pgtest", "pets")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.GetPrimaryKey(), ",") != "id" || len(r.GetColumns()) != 3 || r.GetColumns()[0].GetIdentity() != "" || r.GetColumns()[0].GetDefaultValue() == "" {
		t.Fatalf("relation = %v", r)
	}
	var fk *dbselectv1.Constraint
	for _, c := range r.GetConstraints() {
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			fk = c
		}
	}
	if fk == nil || fk.GetReferencedSchema() != "pgtest" || fk.GetReferencedTable() != "people" || strings.Join(fk.GetReferencedColumns(), ",") != "id" {
		t.Fatalf("foreign key = %v", fk)
	}
	if len(r.GetIndexes()) != 2 || !r.GetIndexes()[0].GetPrimary() || r.GetIndexes()[1].GetName() != "pets_owner_idx" {
		t.Fatalf("indexes = %v", r.GetIndexes())
	}
	if !strings.HasPrefix(r.GetDefinition(), `CREATE TABLE "pgtest"."pets" (`) || !strings.Contains(r.GetDefinition(), "CREATE INDEX pets_owner_idx") {
		t.Fatalf("definition = %q", r.GetDefinition())
	}

	people, err := db.Relation(t.Context(), "pgtest", "people")
	if err != nil {
		t.Fatal(err)
	}
	if people.GetColumns()[0].GetIdentity() != "always" || people.GetColumns()[1].GetComment() != "full name" ||
		people.GetColumns()[2].GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM || strings.Join(people.GetColumns()[2].GetEnumLabels(), ",") != "happy,sad" {
		t.Fatalf("people columns = %v", people.GetColumns())
	}
	if _, err := db.Relation(t.Context(), "pgtest", "missing"); !errors.Is(err, engine.ErrRelationNotFound) {
		t.Fatalf("missing relation error = %v", err)
	}
}

func TestPrivileged(t *testing.T) { eachServer(t, testPrivileged) }

func testPrivileged(t *testing.T, url string) {
	if serverOf(url).pooler {
		t.Skip("roles are the cluster's, and the server's own run makes them")
	}
	db := testDB(t, url)
	ctx := t.Context()
	u, err := neturl.Parse(url)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"DROP ROLE IF EXISTS dbselect_plain, dbselect_signaller",
		"CREATE ROLE dbselect_plain LOGIN PASSWORD 'plain'",
		"CREATE ROLE dbselect_signaller LOGIN PASSWORD 'signaller' IN ROLE pg_signal_backend",
	} {
		if _, err := db.pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.pool.Exec(context.WithoutCancel(ctx), "DROP ROLE IF EXISTS dbselect_plain, dbselect_signaller")
	})

	tests := map[string]struct {
		user       *neturl.Userinfo
		privileged bool
	}{
		"the test's superuser":             {user: u.User, privileged: true},
		"a plain login":                    {user: neturl.UserPassword("dbselect_plain", "plain"), privileged: false},
		"a login that ends other sessions": {user: neturl.UserPassword("dbselect_signaller", "signaller"), privileged: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			as := *u
			as.User = tt.user
			login, err := openParams(ctx, nil, engine.Params{URL: as.String(), Pooler: serverOf(url).pooler, PoolSize: 1, ConnectTimeout: 10 * time.Second}, "")
			if err != nil {
				t.Fatal(err)
			}
			defer login.Close()
			if got := login.Info().Privileged; got != tt.privileged {
				t.Errorf("privileged = %v, want %v", got, tt.privileged)
			}
		})
	}
}

func TestEstimatedRows(t *testing.T) { eachServer(t, testEstimatedRows) }

func testEstimatedRows(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()
	conn, err := db.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A session's statistics reach the others when it flushes them, which pg_stat_force_next_flush makes the next
	// time it goes idle: before the ANALYZE too, which would count the inserted rows again. PostgreSQL 14 has no such
	// function: a session sends them to its statistics collector on going idle half a second after it last did, and
	// a reader takes the collector's file while it is under half a second old.
	flush := "SELECT pg_stat_force_next_flush()"
	collector := major(db.Info().ServerVersion) < 15
	if collector {
		flush = "SELECT pg_sleep(0.6)"
	}
	defer conn.Release()
	lose := func(table string) string {
		return "SELECT pg_stat_reset_single_table_counters('pgtest." + table + "'::regclass)"
	}
	var stmts []string
	for _, name := range []string{"lost_delete", "lost_update", "lost_insert", "lost_rollback", "lost_change"} {
		stmts = append(stmts, "CREATE TABLE pgtest."+name+" (v int)", "INSERT INTO pgtest."+name+" SELECT generate_series(1, 1000)", flush, "ANALYZE pgtest."+name, flush, lose(name), flush)
	}
	stmts = append(stmts,
		"DELETE FROM pgtest.lost_delete WHERE v = 1",
		"UPDATE pgtest.lost_update SET v = 0 WHERE v = 1",
		"INSERT INTO pgtest.lost_insert SELECT generate_series(1, 5)",
		"BEGIN; DELETE FROM pgtest.lost_rollback; ROLLBACK",
		"INSERT INTO pgtest.lost_change SELECT generate_series(1, 5); UPDATE pgtest.lost_change SET v = 0 WHERE v < 3; DELETE FROM pgtest.lost_change WHERE v > 990",

		"CREATE TABLE pgtest.upgraded (v int)", "INSERT INTO pgtest.upgraded SELECT generate_series(1, 2000)", flush, lose("upgraded"), flush,
		"DELETE FROM pgtest.upgraded WHERE v = 1",
		"CREATE TABLE pgtest.upgraded_since (v int)", "INSERT INTO pgtest.upgraded_since SELECT generate_series(1, 2000)", flush, lose("upgraded_since"), flush,
		"INSERT INTO pgtest.upgraded_since VALUES (1)",
		"CREATE TABLE pgtest.grown (v int)", "INSERT INTO pgtest.grown SELECT generate_series(1, 2260)", flush, "ANALYZE pgtest.grown",
		"INSERT INTO pgtest.grown SELECT generate_series(1, 2260)", flush, lose("grown"), flush,

		"CREATE TABLE pgtest.seeded (v int)", flush, "INSERT INTO pgtest.seeded SELECT generate_series(1, 30)", "ANALYZE pgtest.seeded",
		"CREATE TABLE pgtest.thinned (v int)", "INSERT INTO pgtest.thinned SELECT generate_series(1, 30)", flush,
		"DELETE FROM pgtest.thinned WHERE v > 10", "VACUUM ANALYZE pgtest.thinned",

		"CREATE TABLE pgtest.unused (v int)",
		"CREATE TABLE pgtest.emptied (v int)", "INSERT INTO pgtest.emptied SELECT generate_series(1, 30)", flush, "TRUNCATE pgtest.emptied",
		"CREATE MATERIALIZED VIEW pgtest.kept AS SELECT generate_series(1, 30) AS v",
		"CREATE TABLE pgtest.parent (v int)", "CREATE TABLE pgtest.child () INHERITS (pgtest.parent)",
		"INSERT INTO pgtest.parent VALUES (1), (2)", "INSERT INTO pgtest.child SELECT generate_series(1, 30)",
		"CREATE TABLE pgtest.parted (v int) PARTITION BY RANGE (v)",
		"CREATE TABLE pgtest.parted_1 PARTITION OF pgtest.parted FOR VALUES FROM (0) TO (100)",
		"CREATE TABLE pgtest.parted_2 PARTITION OF pgtest.parted FOR VALUES FROM (100) TO (300) PARTITION BY RANGE (v)",
		"CREATE TABLE pgtest.parted_2_1 PARTITION OF pgtest.parted_2 FOR VALUES FROM (100) TO (200)",
		"CREATE TABLE pgtest.parted_2_2 PARTITION OF pgtest.parted_2 FOR VALUES FROM (200) TO (300)",
		"INSERT INTO pgtest.parted SELECT generate_series(0, 149)",

		"CREATE TABLE pgtest.fresh (v int)",
		"INSERT INTO pgtest.fresh SELECT generate_series(1, 3)",
		"INSERT INTO pgtest.nokey SELECT 'v' FROM generate_series(1, 4)",
		flush,
		"ANALYZE pgtest.nokey",
		"DELETE FROM pgtest.nokey",
		flush,
	)
	for _, sql := range stmts {
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	if collector {
		time.Sleep(600 * time.Millisecond)
	}
	// Read before this session's own counts are there.
	if _, err := conn.Exec(ctx, "CREATE TABLE pgtest.filled (v int); INSERT INTO pgtest.filled SELECT generate_series(1, 30); ANALYZE pgtest.filled"); err != nil {
		t.Fatal(err)
	}

	schemas, err := db.Catalog(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]float64{}
	for _, s := range schemas {
		for _, r := range s.GetRelations() {
			if s.GetName() == "pgtest" {
				listed[r.GetName()] = r.GetEstimatedRows()
			}
		}
	}
	tests := map[string]struct {
		relation string
		want     float64
		// listed is what the catalog, which reads no table's size, has in place of want.
		listed *float64
	}{
		"a table never analyzed":    {relation: "fresh", want: 3},
		"a table emptied since":     {relation: "nokey", want: 0},
		"a table analyzed":          {relation: "people", want: 50},
		"a view, which has no rows": {relation: "names", want: -1},
		"a materialized view":       {relation: "kept", want: 30},
		"a table never written":     {relation: "unused", want: 0, listed: new(-1.0)},
		"a table truncated":         {relation: "emptied", want: 0},

		"a row deleted since the statistics were lost":               {relation: "lost_delete", want: 999},
		"a row updated since the statistics were lost":               {relation: "lost_update", want: 1000},
		"rows inserted since the statistics were lost":               {relation: "lost_insert", want: 1005},
		"a delete rolled back since the statistics were lost":        {relation: "lost_rollback", want: 1000},
		"rows of all three since the statistics were lost":           {relation: "lost_change", want: 995},
		"a row deleted from a table never analyzed, its counts lost": {relation: "upgraded", want: -1},
		"a row inserted in a table never analyzed, its counts lost":  {relation: "upgraded_since", want: -1, listed: new(1.0)},
		"a table that doubled before the statistics were lost":       {relation: "grown", want: 4520, listed: new(2260.0)},
		"rows an ANALYZE counted before their session's counts came": {relation: "seeded", want: 30},
		"deletes an ANALYZE counted before their session's came":     {relation: "thinned", want: 10},
		"rows an ANALYZE counted in the transaction that wrote them": {relation: "filled", want: 30},
		"a table with the rows of another that inherits from it":     {relation: "parent", want: 32},
		"a partitioned table": {relation: "parted", want: 150},
		"a partition that is partitioned, one of its own never used": {relation: "parted_2", want: 50},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			want := tt.want
			if tt.listed != nil {
				want = *tt.listed
			}
			if got := listed[tt.relation]; got != want {
				t.Errorf("catalog estimate = %v, want %v", got, want)
			}
			r, err := db.Relation(ctx, "pgtest", tt.relation)
			if err != nil {
				t.Fatal(err)
			}
			if got := r.GetEstimatedRows(); got != tt.want {
				t.Errorf("relation estimate = %v, want %v", got, tt.want)
			}
			if tt.relation == "names" {
				return
			}
			impact, err := (&PostgreSQL{db}).Assess(ctx, "pgtest", tt.relation, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := impact.GetEstimatedRows(); impact.HasEstimatedRows() != (tt.want >= 0) || got != max(tt.want, 0) {
				t.Errorf("impact's rows = %v, %v, want %v", got, impact.HasEstimatedRows(), tt.want)
			}
		})
	}
}

func filter(column string, b dbselectv1.ColumnFilter_builder) *dbselectv1.ColumnFilter {
	b.Column = proto.String(column)
	return b.Build()
}

func TestRows(t *testing.T) { eachServer(t, testRows) }

func testRows(t *testing.T, url string) {
	db := testDB(t, url)
	cases := map[string]struct {
		params    engine.RowsParams
		wantRows  int
		wantTotal uint64
		wantFirst string
	}{
		"a page past an estimate's rows is counted": {
			params:    engine.RowsParams{Schema: "pgtest", Name: "people", Limit: 5, Offset: 10, Where: "id < 7 OR name = 'nobody'", ExactCountThreshold: 1},
			wantTotal: 6,
		},
		"page with sort": {
			params:    engine.RowsParams{Schema: "pgtest", Name: "people", Limit: 10, Offset: 5, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("id"), Descending: proto.Bool(true)}.Build()}, ExactCountThreshold: 1000},
			wantRows:  10,
			wantTotal: 50,
			wantFirst: "45",
		},
		"contains filter": {
			params:    engine.RowsParams{Schema: "pgtest", Name: "people", Limit: 100, Filters: []*dbselectv1.ColumnFilter{filter("name", dbselectv1.ColumnFilter_builder{Contains: proto.String("person 4")})}, ExactCountThreshold: 1000},
			wantRows:  11,
			wantTotal: 11,
		},
		"enum set and number range": {
			params: engine.RowsParams{Schema: "pgtest", Name: "people", Limit: 100, Filters: []*dbselectv1.ColumnFilter{
				filter("mood", dbselectv1.ColumnFilter_builder{In: dbselectv1.ValueSet_builder{Values: []string{"happy"}}.Build()}),
				filter("score", dbselectv1.ColumnFilter_builder{NumberRange: dbselectv1.NumberRange_builder{Max: proto.String("10")}.Build()}),
			}, ExactCountThreshold: 1000},
			wantRows:  4,
			wantTotal: 4,
		},
		"date range and raw where": {
			params: engine.RowsParams{Schema: "pgtest", Name: "people", Limit: 100, Filters: []*dbselectv1.ColumnFilter{
				filter("born", dbselectv1.ColumnFilter_builder{DateRange: dbselectv1.DateRange_builder{From: proto.String("2000-01-02"), To: proto.String("2000-01-11")}.Build()}),
			}, Where: "id <> 5", ExactCountThreshold: 1000},
			wantRows:  9,
			wantTotal: 9,
		},
		"estimate only above the threshold": {
			params:    engine.RowsParams{Schema: "pgtest", Name: "people", Limit: 5, ExactCountThreshold: 0},
			wantRows:  5,
			wantTotal: 50,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			result, count, err := db.Rows(t.Context(), tc.params)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.GetRows()) != tc.wantRows || count.GetValue() != tc.wantTotal {
				t.Fatalf("rows = %d, total = %d (exact %v), want %d, %d", len(result.GetRows()), count.GetValue(), count.GetExact(), tc.wantRows, tc.wantTotal)
			}
			if count.GetExact() != (tc.params.ExactCountThreshold > 0) {
				t.Fatalf("exact = %v", count.GetExact())
			}
			if tc.wantFirst != "" && result.GetRows()[0].GetCells()[0].GetText() != tc.wantFirst {
				t.Fatalf("first id = %q", result.GetRows()[0].GetCells()[0].GetText())
			}
			if result.GetColumns()[2].GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM || result.GetColumns()[5].GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_JSON {
				t.Fatalf("column categories = %v", result.GetColumns())
			}
		})
	}

	t.Run("pages in the row key's order", func(t *testing.T) {
		enginetest.KeyOrder(t, enginetest.Ordered{
			DB: db.wrap(), Schema: "pgtest", Name: "paged", Table: "pgtest.paged",
			Create: "CREATE TABLE pgtest.paged (code text PRIMARY KEY, n integer NOT NULL, kind text NOT NULL)",
		})
	})

	values, truncated, err := db.DistinctValues(t.Context(), "pgtest", "people", "mood", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 1 || !truncated || values[0].GetCount() != 25 {
		t.Fatalf("distinct = %v, truncated = %v", values, truncated)
	}
	exact, err := db.Count(t.Context(), "pgtest", "people", nil, "mood = 'sad'")
	if err != nil || exact != 25 {
		t.Fatalf("count = %d, %v", exact, err)
	}
}

func cell(text string) *dbselectv1.Cell {
	return dbselectv1.Cell_builder{Text: proto.String(text)}.Build()
}

func key(id string) *dbselectv1.RowKey {
	return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(id)}}.Build()
}

func set(key *dbselectv1.RowKey, column string, value *dbselectv1.Cell) *dbselectv1.RowUpdate {
	return dbselectv1.RowUpdate_builder{
		Key:     key,
		Changes: []*dbselectv1.CellChange{dbselectv1.CellChange_builder{Column: proto.String(column), Value: value}.Build()},
	}.Build()
}

func person(name string, mood *dbselectv1.Cell) *dbselectv1.NewRow {
	return dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
		dbselectv1.CellChange_builder{Column: proto.String("name"), Value: cell(name)}.Build(),
		dbselectv1.CellChange_builder{Column: proto.String("mood"), Value: mood}.Build(),
	}}.Build()
}

// commit plans a table's changes and applies them, as the service does.
func commit(ctx context.Context, db *DB, name string, c engine.Changes) (int, string, error) {
	stmts, err := db.Plan(ctx, "pgtest", name, c)
	if err != nil {
		return 0, "", err
	}
	if err := db.Apply(ctx, stmts); err != nil {
		return 0, "", err
	}
	return len(stmts), strings.Join(engine.Displays(stmts), "\n"), nil
}

func TestEdit(t *testing.T) { eachServer(t, testEdit) }

func testEdit(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()
	null := dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	inserted, sql, err := commit(ctx, db, "people", engine.Changes{Inserts: []*dbselectv1.NewRow{person("it's new", null)}})
	if err != nil {
		t.Fatal(err)
	}
	if inserted != 1 || !strings.Contains(sql, `VALUES ('it''s new', NULL)`) {
		t.Fatalf("inserted = %d, sql = %q", inserted, sql)
	}
	found, _, err := db.Rows(ctx, engine.RowsParams{Schema: "pgtest", Name: "people", Limit: 2, Where: "name = 'it''s new'"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.GetRows()) != 1 || !found.GetRows()[0].GetCells()[2].GetIsNull() {
		t.Fatalf("found = %v", found)
	}
	id := dbselectv1.RowKey_builder{Cells: found.GetRows()[0].GetCells()[:1]}.Build()

	affected, sql, err := commit(ctx, db, "people", engine.Changes{Updates: []*dbselectv1.RowUpdate{set(id, "score", cell("9.5"))}})
	if err != nil || affected != 1 || !strings.HasPrefix(sql, `UPDATE "pgtest"."people" SET "score" = 9.5 WHERE "id" = `) {
		t.Fatalf("update = %d, %q, %v", affected, sql, err)
	}

	_, _, err = commit(ctx, db, "people", engine.Changes{Updates: []*dbselectv1.RowUpdate{set(key("999999"), "score", cell("1"))}})
	if err == nil || !strings.Contains(err.Error(), "matched 0 rows") {
		t.Fatalf("missing key error = %v", err)
	}

	if _, _, err := commit(ctx, db, "nokey", engine.Changes{Deletes: []*dbselectv1.RowKey{key("1")}}); !errors.Is(err, engine.ErrNoRowKey) {
		t.Fatalf("no key error = %v", err)
	}
	// A nullable, an expression, and a partial index come first by name, and the key's INCLUDE column is nullable.
	codes, err := db.Relation(ctx, "pgtest", "codes")
	if err != nil || !slices.Equal(codes.GetRowKey(), []string{"code"}) || len(codes.GetPrimaryKey()) != 0 {
		t.Fatalf("codes row key = %v, primary key = %v, %v", codes.GetRowKey(), codes.GetPrimaryKey(), err)
	}
	if n, _, err := commit(ctx, db, "codes", engine.Changes{Updates: []*dbselectv1.RowUpdate{set(key("b"), "note", cell("by code"))}}); err != nil || n != 1 {
		t.Fatalf("update by a unique key = %d, %v", n, err)
	}
	if n, _ := db.Count(ctx, "pgtest", "codes", nil, "code = 'b' AND note = 'by code'"); n != 1 {
		t.Errorf("the row updated by its unique key: %d", n)
	}
	deleted, _, err := commit(ctx, db, "people", engine.Changes{Deletes: []*dbselectv1.RowKey{id}})
	if err != nil || deleted != 1 {
		t.Fatalf("delete = %d, %v", deleted, err)
	}
	if exact, _ := db.Count(ctx, "pgtest", "people", nil, ""); exact != 50 {
		t.Fatalf("count after edits = %d", exact)
	}
}

func TestCommit(t *testing.T) { eachServer(t, testCommit) }

func testCommit(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()
	names := func(t *testing.T, where string) []string {
		t.Helper()
		found, _, err := db.Rows(ctx, engine.RowsParams{Schema: "pgtest", Name: "people", Limit: 10, Where: where})
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, len(found.GetRows()))
		for i, row := range found.GetRows() {
			out[i] = row.GetCells()[1].GetText()
		}
		return out
	}

	stmts, err := db.Plan(ctx, "pgtest", "people", engine.Changes{Deletes: []*dbselectv1.RowKey{key("50")}})
	if err != nil || len(stmts) != 1 {
		t.Fatalf("plan = %v, %v", stmts, err)
	}
	if err := db.Apply(ctx, nil); err == nil {
		t.Fatal("an empty commit was applied")
	}
	if exact, _ := db.Count(ctx, "pgtest", "people", nil, ""); exact != 50 {
		t.Fatalf("a plan changed rows: %d", exact)
	}

	n, sql, err := commit(ctx, db, "people", engine.Changes{
		Inserts: []*dbselectv1.NewRow{person("added", cell("happy"))},
		Updates: []*dbselectv1.RowUpdate{set(key("49"), "name", cell("renamed"))},
		Deletes: []*dbselectv1.RowKey{key("50")},
	})
	if err != nil || n != 3 {
		t.Fatalf("commit = %d, %v", n, err)
	}
	if lines := strings.Split(sql, "\n"); len(lines) != 3 || !strings.HasPrefix(lines[0], "DELETE") || !strings.HasPrefix(lines[1], "UPDATE") || !strings.HasPrefix(lines[2], "INSERT") {
		t.Fatalf("sql = %q", sql)
	}
	if got := names(t, "id >= 49"); !slices.Equal(got, []string{"renamed", "added"}) {
		t.Fatalf("after the commit: %v", got)
	}

	_, _, err = commit(ctx, db, "people", engine.Changes{
		Deletes: []*dbselectv1.RowKey{key("48")},
		Updates: []*dbselectv1.RowUpdate{set(key("49"), "name", cell("again"))},
		Inserts: []*dbselectv1.NewRow{person("refused", cell("angry"))},
	})
	if describe(err).GetCode() != "22P02" {
		t.Fatalf("an invalid enum value: err = %v", err)
	}
	if got := names(t, "id >= 48"); !slices.Equal(got, []string{"person 48", "renamed", "added"}) {
		t.Fatalf("a refused commit kept changes: %v", got)
	}
}

func TestImport(t *testing.T) { eachServer(t, testImport) }

func testImport(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()
	columns := []string{"name", "mood"}
	people := func(prefix string, n int) []*dbselectv1.Row {
		rows := make([]*dbselectv1.Row, n)
		for i := range rows {
			rows[i] = dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(fmt.Sprintf("%s %d", prefix, i+1)), cell("happy")}}.Build()
		}
		return rows
	}
	count := func() uint64 {
		t.Helper()
		n, err := db.Count(ctx, "pgtest", "people", nil, "")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	// More rows than one round trip sends, in two requests.
	imp, err := db.BeginImport(ctx, "pgtest", "people", columns)
	if err != nil {
		t.Fatal(err)
	}
	rows := people("kept", 1200)
	for _, part := range [][]*dbselectv1.Row{rows[:700], rows[700:]} {
		if err := imp.Insert(ctx, part); err != nil {
			t.Fatal(err)
		}
	}
	if got := count(); got != 50 {
		t.Fatalf("rows are seen before the commit: %d", got)
	}
	if err := imp.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 1250 {
		t.Fatalf("count after the commit = %d", got)
	}
	if err := imp.Insert(ctx, people("late", 1)); !errors.Is(err, engine.ErrImportEnded) {
		t.Fatalf("an insert after the commit: %v", err)
	}

	// The 777th row holds a value the enum does not have. The pool's connections have had an import before.
	for range 3 {
		imp, err = db.BeginImport(ctx, "pgtest", "people", columns)
		if err != nil {
			t.Fatal(err)
		}
		if err := imp.Insert(ctx, people("lost", 600)); err != nil {
			t.Fatal(err)
		}
		rows = people("more", 400)
		rows[176].GetCells()[1].SetText("angry")
		err = imp.Insert(ctx, rows)
		var refused *engine.RowError
		if !errors.As(err, &refused) || refused.Row != 777 || describe(refused.Err).GetCode() != "22P02" {
			t.Fatalf("err = %v", err)
		}
		if err := imp.Commit(ctx); !errors.Is(err, engine.ErrImportEnded) {
			t.Fatalf("a commit after the refusal: %v", err)
		}
	}

	imp, err = db.BeginImport(ctx, "pgtest", "people", columns)
	if err != nil {
		t.Fatal(err)
	}
	if err := imp.Insert(ctx, people("dropped", 3)); err != nil {
		t.Fatal(err)
	}
	imp.Rollback()
	imp.Rollback()
	if got := count(); got != 1250 {
		t.Fatalf("count after a refusal and a rollback = %d", got)
	}

	if _, err := db.BeginImport(ctx, "pgtest", "people", []string{"nope"}); describe(err).GetCode() != "42703" {
		t.Fatalf("an unknown column: %v", err)
	}
	if _, err := db.BeginImport(ctx, "pgtest", "people", nil); !errors.Is(err, engine.ErrNoImportColumns) {
		t.Fatalf("no columns: %v", err)
	}
	// Every import gave its connection back.
	if got := count(); got != 1250 {
		t.Fatalf("count = %d", got)
	}
}

func TestAlter(t *testing.T) { eachServer(t, testAlter) }

func testAlter(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()
	alter := func(table string, changes ...*dbselectv1.TableChange) (int, error) {
		stmts, err := db.PlanAlter(ctx, "pgtest", table, changes)
		if err != nil {
			return 0, err
		}
		return db.ApplyDDL(ctx, stmts)
	}
	relation := func(table string) *dbselectv1.RelationDetails {
		t.Helper()
		r, err := db.Relation(ctx, "pgtest", table)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	columnOf := func(r *dbselectv1.RelationDetails, name string) *dbselectv1.ColumnDetails {
		for _, c := range r.GetColumns() {
			if c.GetName() == name {
				return c
			}
		}
		return &dbselectv1.ColumnDetails{}
	}
	named := func(r *dbselectv1.RelationDetails) []string {
		var out []string
		for _, c := range r.GetConstraints() {
			out = append(out, c.GetName())
		}
		for _, i := range r.GetIndexes() {
			out = append(out, i.GetName())
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	add := func(name, dataType string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{
			Name: proto.String(name), DataType: proto.String(dataType), Nullable: proto.Bool(true),
		}.Build()}.Build()
	}
	constraint := func(spec dbselectv1.ConstraintSpec_builder) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddConstraint: spec.Build()}.Build()
	}

	enginetest.Holds(t, Driver{}, db.wrap())

	// Every kind of change, in one transaction.
	n, err := alter("pets",
		dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{
			Name: proto.String("chip"), DataType: proto.String("text"), DefaultValue: proto.String("'none'"),
		}.Build()}.Build(),
		dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("name"), NewName: proto.String("called")}.Build()}.Build(),
		dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{
			Name: proto.String("chip"), DataType: proto.String("varchar(20)"), DefaultValue: proto.String("'n/a'"),
		}.Build()}.Build(),
		constraint(dbselectv1.ConstraintSpec_builder{Name: proto.String("pets_chip_key"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: []string{"id", "chip"}}),
		constraint(dbselectv1.ConstraintSpec_builder{Name: proto.String("pets_called_check"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: proto.String("called <> ''")}),
		dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Columns: []string{"called"}}.Build()}.Build(),
		dbselectv1.TableChange_builder{DropIndex: proto.String("pets_owner_idx")}.Build(),
	)
	if err != nil || n != 9 {
		t.Fatalf("n = %d, err = %v", n, err)
	}
	pets := relation("pets")
	if chip := columnOf(pets, "chip"); chip.GetDataType() != "character varying(20)" || chip.GetNullable() || chip.GetDefaultValue() != "'n/a'::character varying" {
		t.Errorf("chip = %v", chip)
	}
	if got, want := named(pets), []string{"pets_called_check", "pets_called_idx", "pets_chip_key", "pets_owner_id_fkey", "pets_pkey"}; !slices.Equal(got, want) {
		t.Errorf("constraints and indexes = %v, want %v", got, want)
	}

	// A column's parts change one at a time, and a foreign key's action is taken.
	n, err = alter("pets",
		dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("chip"), DefaultValue: proto.String("")}.Build()}.Build(),
		dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("chip"), Nullable: proto.Bool(true)}.Build()}.Build(),
		dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String("pets_owner_id_fkey")}.Build()}.Build(),
		constraint(dbselectv1.ConstraintSpec_builder{
			Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: []string{"owner_id"},
			ReferencedSchema: proto.String("pgtest"), ReferencedTable: proto.String("people"), ReferencedColumns: []string{"id"}, OnDelete: proto.String("set null"),
		}),
	)
	if err != nil || n != 4 {
		t.Fatalf("n = %d, err = %v", n, err)
	}
	pets = relation("pets")
	if chip := columnOf(pets, "chip"); !chip.GetNullable() || chip.GetDefaultValue() != "" {
		t.Errorf("chip = %v", chip)
	}
	if definition := pets.GetDefinition(); !strings.Contains(definition, "ON DELETE SET NULL") {
		t.Errorf("definition = %s", definition)
	}
	if n, err := alter("pets", dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("chip"), Nullable: proto.Bool(false)}.Build()}.Build()); err != nil || n != 1 {
		t.Fatalf("not null: %d, %v", n, err)
	}
	if chip := columnOf(relation("pets"), "chip"); chip.GetNullable() {
		t.Errorf("chip = %v", chip)
	}

	// A refused statement takes the ones before it back.
	n, err = alter("pets", add("kept", "text"), add("lost", "no_such_type"))
	if describe(err).GetCode() != "42704" || n != 0 {
		t.Fatalf("n = %d, err = %v", n, err)
	}
	if kept := columnOf(relation("pets"), "kept"); kept.GetName() != "" {
		t.Errorf("a refused change kept a column: %v", kept)
	}

	if n, err := alter("pets", dbselectv1.TableChange_builder{RenameTable: proto.String("animals")}.Build()); err != nil || n != 1 {
		t.Fatalf("rename: %d, %v", n, err)
	}
	if got := relation("animals").GetSchema(); got != "pgtest" {
		t.Errorf("the renamed table is in %q", got)
	}

	stmts, err := db.PlanCreate("pgtest", "made", dbselectv1.TableSpec_builder{
		Columns: []*dbselectv1.ColumnSpec{
			dbselectv1.ColumnSpec_builder{Name: proto.String("id"), DataType: proto.String("integer GENERATED ALWAYS AS IDENTITY")}.Build(),
			dbselectv1.ColumnSpec_builder{Name: proto.String("label"), DataType: proto.String("text"), Nullable: proto.Bool(true), DefaultValue: proto.String("'new'")}.Build(),
		},
		PrimaryKey: []string{"id"},
	}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ApplyDDL(ctx, stmts); err != nil {
		t.Fatal(err)
	}
	made := relation("made")
	if id := columnOf(made, "id"); !id.GetPrimaryKey() || id.GetIdentity() != "always" {
		t.Errorf("id = %v", id)
	}
	stmts, _ = db.PlanDrop("pgtest", "made")
	if _, err := db.ApplyDDL(ctx, stmts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Relation(ctx, "pgtest", "made"); !errors.Is(err, engine.ErrRelationNotFound) {
		t.Errorf("after the drop: %v", err)
	}
	if _, err := db.ApplyDDL(ctx, nil); err == nil {
		t.Error("an empty change was applied")
	}
}

type events []*dbselectv1.ExecuteQueryResponse

func collect(t *testing.T, db *DB, ctx context.Context, p engine.ExecParams) events {
	t.Helper()
	var out events
	if err := engine.Run(ctx, db, p, func(e *dbselectv1.ExecuteQueryResponse) error {
		out = append(out, e)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (e events) kinds() string {
	var kinds []string
	for _, ev := range e {
		switch {
		case ev.HasStarted():
			kinds = append(kinds, "started")
		case ev.HasColumns():
			kinds = append(kinds, "columns")
		case ev.HasRows():
			kinds = append(kinds, "rows")
		case ev.HasDone():
			kinds = append(kinds, "done")
		case ev.HasFailed():
			kinds = append(kinds, "failed")
		case ev.HasFinished():
			kinds = append(kinds, "finished")
		}
	}
	return strings.Join(kinds, " ")
}

func (e events) finished() *dbselectv1.QueryDone {
	for _, ev := range e {
		if ev.HasFinished() {
			return ev.GetFinished()
		}
	}
	return nil
}

func TestExecute(t *testing.T) { eachServer(t, testExecute) }

func testExecute(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()

	t.Run("statements stream in order", func(t *testing.T) {
		got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT id FROM pgtest.people ORDER BY id LIMIT 3; INSERT INTO pgtest.nokey VALUES ('x'); SET LOCAL search_path TO pgtest", MaxRows: 100})
		if got.kinds() != "started columns rows done started done started done finished" {
			t.Fatalf("events = %s", got.kinds())
		}
		if got[3].GetDone().GetRowCount() != 3 || got[5].GetDone().GetCommandTag() != "INSERT 0 1" || got[5].GetDone().GetRowsAffected() != 1 || got[7].GetDone().GetCommandTag() != "SET" {
			t.Fatalf("done events = %v %v %v", got[3], got[5], got[7])
		}
		if got.finished().GetStatementCount() != 3 || got.finished().GetCancelled() {
			t.Fatalf("finished = %v", got.finished())
		}
	})

	t.Run("rows past the cap", func(t *testing.T) {
		tests := map[string]struct {
			sql      string
			countAll bool
			count    uint64
			capped   bool
		}{
			"of a read are not read":                    {sql: "SELECT * FROM pgtest.people", count: 7, capped: true},
			"of a read are counted for a run that asks": {sql: "SELECT * FROM pgtest.people", countAll: true, count: 50},
			"of a write are counted":                    {sql: "UPDATE pgtest.people SET name = name RETURNING id", count: 50},
			"of a read that locks its rows are counted": {sql: "SELECT * FROM pgtest.people FOR SHARE", count: 50},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				got := collect(t, db, ctx, engine.ExecParams{SQL: tt.sql, MaxRows: 7, CountAll: tt.countAll})
				done := got[len(got)-2].GetDone()
				if !done.GetTruncated() || done.GetRowCount() != tt.count || done.GetRowCountCapped() != tt.capped || done.HasCommandTag() == tt.capped || len(got[2].GetRows().GetRows()) != 7 {
					t.Fatalf("done = %v, rows = %d", done, len(got[2].GetRows().GetRows()))
				}
			})
		}
	})

	t.Run("an error carries its position and stops the batch", func(t *testing.T) {
		got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT 1;\nSELECT * FORM pgtest.people;\nSELECT 2", MaxRows: 10})
		if got.kinds() != "started columns rows done started failed finished" {
			t.Fatalf("events = %s", got.kinds())
		}
		failed := got[5].GetFailed()
		if failed.GetIndex() != 1 || failed.GetError().GetCode() != "42601" || failed.GetError().GetPosition() != 10 {
			t.Fatalf("failed = %v", failed)
		}
		if got[4].GetStarted().GetOffset() != 10 {
			t.Fatalf("second statement offset = %d", got[4].GetStarted().GetOffset())
		}
	})

	t.Run("meta commands are rejected", func(t *testing.T) {
		err := engine.Run(ctx, db, engine.ExecParams{SQL: "\\dt", MaxRows: 10}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "meta-commands") {
			t.Fatalf("error = %v", err)
		}
		if err := engine.Run(ctx, db, engine.ExecParams{SQL: "-- nothing", MaxRows: 10}, func(*dbselectv1.ExecuteQueryResponse) error { return nil }); !errors.Is(err, engine.ErrEmptyQuery) {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("explain analyze rolls back", func(t *testing.T) {
		got := collect(t, db, ctx, engine.ExecParams{SQL: "INSERT INTO pgtest.nokey VALUES ('rolled back')", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		if got.kinds() != "started done finished" {
			t.Fatalf("events = %s: %v", got.kinds(), got[1])
		}
		plan := got[1].GetDone().GetPlan()
		root := plan.GetRoot()
		if root.GetOperation() != "Insert" || root.GetRelation() != "nokey" || !root.HasActualRows() || root.GetLoops() != 1 ||
			!plan.HasExecutionMillis() || len(root.GetChildren()) != 1 || !strings.Contains(plan.GetRaw(), `"Node Type": "ModifyTable"`) {
			t.Fatalf("plan = %v", plan)
		}
		if n, _ := db.Count(ctx, "pgtest", "nokey", nil, "v = 'rolled back'"); n != 0 {
			t.Fatalf("explain analyze committed %d rows", n)
		}
	})

	t.Run("explain without running", func(t *testing.T) {
		got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT * FROM pgtest.nokey n WHERE v <> 'x' ORDER BY v", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
		plan := got[1].GetDone().GetPlan()
		sort, scan := plan.GetRoot(), plan.GetRoot().GetChildren()[0]
		if got.kinds() != "started done finished" || sort.GetOperation() != "Sort" || sort.GetProperties()[0].GetName() != "Sort Key" ||
			scan.GetOperation() != "Seq Scan" || scan.GetRelation() != "nokey n" || !scan.HasEstimatedRows() || !scan.HasCost() ||
			scan.HasActualRows() || plan.HasExecutionMillis() || !slices.ContainsFunc(scan.GetProperties(), func(p *dbselectv1.PlanProperty) bool {
			return p.GetName() == "Filter" && strings.Contains(p.GetValue(), "<>")
		}) {
			t.Fatalf("plan = %v", plan)
		}
	})

	t.Run("explain analyze measures what a node read", func(t *testing.T) {
		got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT * FROM pgtest.nokey ORDER BY v", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		sort := got[1].GetDone().GetPlan().GetRoot()
		scan := sort.GetChildren()[0]
		read, memory := engine.MeasureOf(scan, engine.MeasureRead), engine.MeasureOf(sort, engine.MeasureMemory)
		if read.GetValue() <= 0 || read.GetValue() != read.GetTotal() || int(read.GetValue())%1024 != 0 || read.GetUnit() != dbselectv1.PlanUnit_PLAN_UNIT_BYTES ||
			engine.MeasureOf(sort, engine.MeasureRead).GetTotal() < read.GetTotal() || memory.GetValue() <= 0 || memory.HasTotal() {
			t.Fatalf("scan = %v, sort = %v", scan, sort)
		}
	})

	t.Run("a typed explain is its plan for a caller that draws plans", func(t *testing.T) {
		got := collect(t, db, ctx, engine.ExecParams{SQL: "EXPLAIN (ANALYZE, COSTS off) INSERT INTO pgtest.nokey VALUES ('typed'); SELECT 1", MaxRows: 10, Plans: true})
		if got.kinds() != "started done started columns rows done finished" {
			t.Fatalf("events = %s: %v", got.kinds(), got[1])
		}
		done := got[1].GetDone()
		root := done.GetPlan().GetRoot()
		if done.GetCommandTag() != "EXPLAIN" || root.GetOperation() != "Insert" || !root.HasActualRows() || root.HasCost() || !done.GetPlan().HasExecutionMillis() {
			t.Fatalf("plan = %v", done.GetPlan())
		}
		// It ran as it was written, so what it wrote stays.
		if n, _ := db.Count(ctx, "pgtest", "nokey", nil, "v = 'typed'"); n != 1 {
			t.Fatalf("a typed EXPLAIN ANALYZE kept %d rows", n)
		}
		collect(t, db, ctx, engine.ExecParams{SQL: "DELETE FROM pgtest.nokey WHERE v = 'typed'", MaxRows: 10})

		for name, p := range map[string]engine.ExecParams{
			"a caller that draws none":       {SQL: "EXPLAIN SELECT 1", MaxRows: 10},
			"an EXPLAIN that names a format": {SQL: "EXPLAIN (FORMAT YAML) SELECT 1", MaxRows: 10, Plans: true},
		} {
			if got := collect(t, db, ctx, p); got.kinds() != "started columns rows done finished" || got[3].GetDone().HasPlan() {
				t.Errorf("%s: events = %s", name, got.kinds())
			}
		}
	})

	t.Run("an error under EXPLAIN is placed in what was written", func(t *testing.T) {
		for name, tc := range map[string]struct {
			p        engine.ExecParams
			position uint32
		}{
			"Explain's":           {engine.ExecParams{SQL: "SELECT * FORM pgtest.people", Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN}, 10},
			"a typed EXPLAIN's":   {engine.ExecParams{SQL: "EXPLAIN SELECT * FORM pgtest.people", Plans: true}, 18},
			"with typed options":  {engine.ExecParams{SQL: "EXPLAIN (COSTS off)  SELECT * FORM pgtest.people", Plans: true}, 31},
			"a typed EXPLAIN run": {engine.ExecParams{SQL: "EXPLAIN SELECT * FORM pgtest.people"}, 18},
		} {
			tc.p.MaxRows = 10
			got := collect(t, db, ctx, tc.p)
			if got.kinds() != "started failed finished" || got[1].GetFailed().GetError().GetCode() != "42601" || got[1].GetFailed().GetError().GetPosition() != tc.position {
				t.Errorf("%s: events = %s, failed = %v", name, got.kinds(), got[1].GetFailed())
			}
		}
	})

	t.Run("cancel stops the running statement", func(t *testing.T) {
		done := make(chan events, 1)
		go func() {
			var out events
			_ = engine.Run(ctx, db, engine.ExecParams{QueryID: "q1", SQL: "SELECT pg_sleep(10); SELECT 1", MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
				out = append(out, e)
				return nil
			})
			done <- out
		}()
		deadline := time.Now().Add(5 * time.Second)
		for !db.Cancel("q1") {
			if time.Now().After(deadline) {
				t.Fatal("query never registered")
			}
			time.Sleep(10 * time.Millisecond)
		}
		select {
		case got := <-done:
			if got.kinds() != "started failed finished" || !got.finished().GetCancelled() || got[1].GetFailed().GetError().GetCode() != "57014" {
				t.Fatalf("events = %s, finished = %v", got.kinds(), got.finished())
			}
		case <-time.After(5 * time.Second):
			t.Fatal("cancel did not stop the query")
		}
		if got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1}); got.kinds() != "started columns rows done finished" {
			t.Fatalf("pool unusable after cancel: %s", got.kinds())
		}
	})
}

// A cancel that comes before the backend has begun the statement still stops it, and leaves the connection usable.
func TestCancelBeforeTheStatement(t *testing.T) { eachServer(t, testCancelBeforeTheStatement) }

func testCancelBeforeTheStatement(t *testing.T, url string) {
	conn, err := testDB(t, url).pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	pc := conn.Conn().PgConn()
	c := &canceler{conn: pc, hangUpAfter: cancelFor}
	c.HandleCancel(t.Context())
	time.Sleep(cancelArrives / 2)
	_, err = pc.Exec(t.Context(), "SELECT pg_sleep(20)").ReadAll()
	c.HandleUnwatchAfterCancel()
	if qe := describe(err); qe.GetCode() != "57014" {
		t.Fatalf("the statement ended with %v", err)
	}
	if _, err := pc.Exec(t.Context(), "SELECT 1").ReadAll(); err != nil {
		t.Errorf("the connection after it: %v", err)
	}
}

// A read-only query must not write on a session that may: it is how an AI client's query tool runs on a
// connection whose access is read-write.
func TestReadOnlyQuery(t *testing.T) { eachServer(t, testReadOnlyQuery) }

func testReadOnlyQuery(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()
	count := func() uint64 {
		t.Helper()
		n, err := db.Count(ctx, "pgtest", "nokey", nil, "")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := collect(t, db, ctx, engine.ExecParams{SQL: "INSERT INTO pgtest.nokey VALUES ('kept')", MaxRows: 1}); got.kinds() != "started done finished" {
		t.Fatalf("seeding: %s", got.kinds())
	}
	before := count()

	refused := map[string]struct {
		sql  string
		code string
	}{
		"a write":                          {sql: "INSERT INTO pgtest.nokey VALUES ('no')", code: "25006"},
		"a write inside a read":            {sql: "WITH gone AS (DELETE FROM pgtest.nokey RETURNING v) SELECT count(*) FROM gone", code: "25006"},
		"a table":                          {sql: "CREATE TABLE pgtest.made (v int)", code: "25006"},
		"a block that turns read-only off": {sql: "DO $$ BEGIN SET LOCAL transaction_read_only = off; DELETE FROM pgtest.nokey; END $$", code: "25001"},
		"a function that turns it off":     {sql: "SELECT set_config('transaction_read_only', 'off', true), (SELECT count(*) FROM pgtest.nokey)", code: "25001"},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			got := collect(t, db, ctx, engine.ExecParams{SQL: tc.sql, MaxRows: 10, ReadOnly: true})
			failed := got[len(got)-2].GetFailed()
			if !strings.HasSuffix(got.kinds(), "failed finished") || strings.Contains(got.kinds(), "done") {
				t.Fatalf("events = %s: %v", got.kinds(), got)
			}
			if code := failed.GetError().GetCode(); code != tc.code {
				t.Errorf("code = %s, want %s: %v", code, tc.code, failed.GetError())
			}
		})
	}

	t.Run("more than one statement", func(t *testing.T) {
		err := engine.Run(ctx, db, engine.ExecParams{SQL: "SELECT 1; DELETE FROM pgtest.nokey", MaxRows: 10, ReadOnly: true}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
		if !errors.Is(err, engine.ErrManyStatements) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("the server refuses statements the splitter took for one", func(t *testing.T) {
		conn, err := db.pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
		var got events
		err = db.runReadOnly(ctx, conn.Conn().PgConn(), 0, &engine.Bound{SQL: "COMMIT; DELETE FROM pgtest.nokey"}, engine.ExecParams{MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
			got = append(got, e)
			return nil
		})
		if !errors.Is(err, engine.ErrStop) || got.kinds() != "failed" || got[0].GetFailed().GetError().GetCode() != "42601" {
			t.Errorf("err = %v, events = %v", err, got)
		}
	})

	t.Run("what a statement sets does not reach the next", func(t *testing.T) {
		sessionless(t, url)
		for _, sql := range []string{"SET default_transaction_read_only = off", "SET SESSION CHARACTERISTICS AS TRANSACTION READ WRITE", "SET TRANSACTION READ WRITE", "COMMIT"} {
			if got := collect(t, db, ctx, engine.ExecParams{SQL: sql, MaxRows: 10, ReadOnly: true}); got.kinds() != "started done finished" {
				t.Errorf("%s: %s: %v", sql, got.kinds(), got)
			}
			// Every connection of the pool, so the one the statement ran on is among them.
			for range 8 {
				got := collect(t, db, ctx, engine.ExecParams{SQL: "INSERT INTO pgtest.nokey VALUES ('no')", MaxRows: 10, ReadOnly: true})
				if got.kinds() != "started failed finished" {
					t.Fatalf("a write after %s: %s", sql, got.kinds())
				}
			}
		}
	})

	t.Run("a read", func(t *testing.T) {
		tests := map[string]struct {
			countAll bool
			count    uint64
			tag      string
		}{
			"stops at the rows kept":               {count: 7},
			"counts every row for a run that asks": {countAll: true, count: 50, tag: "SELECT 50"},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT id, name FROM pgtest.people ORDER BY id", MaxRows: 7, ReadOnly: true, CountAll: tt.countAll})
				if got.kinds() != "started columns rows done finished" {
					t.Fatalf("events = %s: %v", got.kinds(), got)
				}
				done := got[3].GetDone()
				if !done.GetTruncated() || done.GetRowCount() != tt.count || done.GetCommandTag() != tt.tag || done.GetRowCountCapped() == tt.countAll || len(got[2].GetRows().GetRows()) != 7 {
					t.Errorf("done = %v", done)
				}
				if columns := got[1].GetColumns().GetColumns(); len(columns) != 2 || columns[1].GetDataType() != "text" {
					t.Errorf("columns = %v", columns)
				}
			})
		}
	})

	t.Run("a read's time is its statement's", func(t *testing.T) {
		got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT pg_sleep(0.05)", MaxRows: 1, ReadOnly: true})
		if got.kinds() != "started columns rows done finished" {
			t.Fatalf("events = %s: %v", got.kinds(), got)
		}
		if ms := got[3].GetDone().GetDurationMillis(); ms < 50 {
			t.Errorf("duration = %d ms, want at least 50", ms)
		}
	})

	if after := count(); after != before {
		t.Errorf("read-only queries changed nokey from %d rows to %d", before, after)
	}
	t.Run("the connections write again afterwards", func(t *testing.T) {
		for range 8 {
			if got := collect(t, db, ctx, engine.ExecParams{SQL: "INSERT INTO pgtest.nokey VALUES ('yes')", MaxRows: 1}); got.kinds() != "started done finished" {
				t.Fatalf("events = %s: %v", got.kinds(), got)
			}
		}
	})
}

// manyRows is a read of more rows than a socket's buffers hold, so the server is still sending them when the
// read ends.
var manyRows = enginetest.Reads{SQL: "SELECT g FROM generate_series(1, 200000) AS g", Rows: 200000}

func TestParameters(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		enginetest.BindsParameters(t, enginetest.Parameters{
			DB:       testDB(t, url),
			Table:    "pgtest.nokey",
			Decimal:  "12345678901234567890.123456789",
			Exponent: "1500",
			True:     "t",
			Date:     "2026-01-31",
			DateTime: "2026-01-31 14:30:00",
			Zoned:    "2026-01-31 12:30:00.25+00",
			Explains: true,
			Limit:    "SELECT v FROM pgtest.nokey LIMIT :n OFFSET :n",
		})
	})
}

// A statement holding the server's own $1 beside a :name would have both take one value.
func TestParametersBesideOwn(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		got := collect(t, testDB(t, url), t.Context(), engine.ExecParams{
			SQL: "SELECT $1, :a", MaxRows: 1, AskParameters: true,
			Parameters: []*dbselectv1.QueryParameter{enginetest.Param("a", dbselectv1.ParameterType_PARAMETER_TYPE_TEXT, "1")},
		})
		if got.kinds() != "started failed finished" || !strings.Contains(got[1].GetFailed().GetError().GetMessage(), "holds $1 beside a :name") {
			t.Errorf("events = %s: %v", got.kinds(), got)
		}
	})
}

// A refusal is placed in the text as it was written, past the placeholders that were bound in it.
func TestParametersPosition(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		got := collect(t, testDB(t, url), t.Context(), engine.ExecParams{
			SQL: "SELECT :a_long_name::text, missing", MaxRows: 1, AskParameters: true,
			Parameters: []*dbselectv1.QueryParameter{enginetest.Param("a_long_name", dbselectv1.ParameterType_PARAMETER_TYPE_AUTO, "1")},
		})
		refused := got[1].GetFailed().GetError()
		if refused.GetPosition() != 28 || refused.GetHint() != "" || len(refused.GetParameters()) != 1 || refused.GetParameters()[0].GetSentAs() != "$1" {
			t.Errorf("events = %s: %v", got.kinds(), got)
		}
	})
}

// PostgreSQL knows no type for a value that stands alone, so the refusal says to choose one.
func TestParametersUntyped(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		db := testDB(t, url)
		p := engine.ExecParams{SQL: "SELECT :v IS NULL AS v", MaxRows: 1, AskParameters: true}
		p.Parameters = []*dbselectv1.QueryParameter{enginetest.Param("v", dbselectv1.ParameterType_PARAMETER_TYPE_AUTO, "1")}
		if got := collect(t, db, t.Context(), p); got.kinds() != "started failed finished" || !strings.Contains(got[1].GetFailed().GetError().GetHint(), "the type of :v") {
			t.Errorf("events = %s: %v", got.kinds(), got)
		}
		p.Parameters = []*dbselectv1.QueryParameter{enginetest.Param("v", dbselectv1.ParameterType_PARAMETER_TYPE_TEXT, "1")}
		if got := collect(t, db, t.Context(), p); got.kinds() != "started columns rows done finished" {
			t.Errorf("events = %s: %v", got.kinds(), got)
		}
	})
}

func TestConsole(t *testing.T) { eachServer(t, testConsole) }

func testConsole(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()
	enginetest.Console(t, enginetest.Consoles{
		DB:        db,
		Schema:    "pgtest",
		Name:      "nokey",
		Table:     "pgtest.nokey",
		Sleep:     "SELECT pg_sleep(10)",
		Cancelled: dbselectv1.TransactionState_TRANSACTION_STATE_FAILED,
		Many:      manyRows,
		Returning: "INSERT INTO pgtest.nokey (v) SELECT 'console' FROM generate_series(1, 10) RETURNING v",
	})

	held := func(t *testing.T, key int) bool {
		t.Helper()
		var held bool
		if err := db.pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_locks WHERE locktype = 'advisory' AND objid = $1)", key).Scan(&held); err != nil {
			t.Fatal(err)
		}
		return held
	}
	console, err := db.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(console.Close)

	t.Run("what a run sets is there for the next", func(t *testing.T) {
		sessionless(t, url)
		enginetest.Run(t, console, "SET search_path = pg_catalog")
		got := collectOn(t, console, engine.ExecParams{SQL: "SHOW search_path", MaxRows: 1})
		if path := got[2].GetRows().GetRows()[0].GetCells()[0].GetText(); path != "pg_catalog" {
			t.Errorf("search_path = %s", path)
		}
		enginetest.Run(t, console, "RESET search_path")
	})

	t.Run("a lock lasts until the console closes", func(t *testing.T) {
		sessionless(t, url)
		other, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		enginetest.Run(t, other, "SELECT pg_advisory_lock(4204)")
		if !held(t, 4204) {
			t.Fatal("the lock is not held")
		}
		other.Close()
		// The server ends a closed connection's session, and frees its locks, after the close returns.
		for deadline := time.Now().Add(5 * time.Second); held(t, 4204); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the lock outlived its console")
			}
		}
	})

	t.Run("explain analyze takes back only its statement", func(t *testing.T) {
		enginetest.Run(t, console, "BEGIN")
		enginetest.Run(t, console, "INSERT INTO pgtest.nokey VALUES ('kept')")
		got := collectOn(t, console, engine.ExecParams{SQL: "INSERT INTO pgtest.nokey VALUES ('analyzed')", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		if got.kinds() != "started done finished" || got.finished().GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_OPEN {
			t.Fatalf("events = %s, finished = %v", got.kinds(), got.finished())
		}
		rows := collectOn(t, console, engine.ExecParams{SQL: "SELECT v FROM pgtest.nokey WHERE v IN ('kept', 'analyzed')", MaxRows: 10})
		if got := rows[2].GetRows().GetRows(); len(got) != 1 || got[0].GetCells()[0].GetText() != "kept" {
			t.Errorf("rows in the transaction = %v", got)
		}
		if err := console.(engine.Transactor).Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a connection the server ends is lost", func(t *testing.T) {
		victim, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer victim.Close()
		// Through a pooler, the server's connection is the console's while it holds a transaction.
		enginetest.Run(t, victim, "BEGIN")
		pid := collectOn(t, victim, engine.ExecParams{SQL: "SELECT pg_backend_pid()", MaxRows: 1})[2].GetRows().GetRows()[0].GetCells()[0].GetText()
		enginetest.Run(t, console, "SELECT pg_terminate_backend("+pid+")")
		collectOn(t, victim, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1})
		if !victim.Lost() {
			t.Fatal("the console is not lost")
		}
		if err := victim.Execute(ctx, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1}, func(*dbselectv1.ExecuteQueryResponse) error { return nil }); !errors.Is(err, engine.ErrConnectionLost) {
			t.Errorf("a run on it: %v", err)
		}
	})
}

func collectOn(t *testing.T, console engine.Console, p engine.ExecParams) events {
	t.Helper()
	var out events
	if err := console.Execute(t.Context(), p, func(e *dbselectv1.ExecuteQueryResponse) error {
		out = append(out, e)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// A session's advisory lock outlives a rollback, and what a statement sets outlives the statement: engine.Run
// leaves neither for the next call.
func TestRun(t *testing.T) { eachServer(t, testRun) }

func testRun(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()
	for name, readOnly := range map[string]bool{"a read-only call's advisory lock": true, "a call's advisory lock": false} {
		t.Run(name, func(t *testing.T) {
			sessionless(t, url)
			if got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT pg_advisory_lock(4201)", MaxRows: 1, ReadOnly: readOnly}); got.kinds() != "started columns rows done finished" {
				t.Fatalf("events = %s: %v", got.kinds(), got)
			}
			// A closed session's locks go as its backend exits, which the close does not wait for: taking the lock does.
			err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '10s'"); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(4201)")
				return err
			})
			if err != nil {
				t.Errorf("the lock outlived its call: %v", err)
			}
		})
	}

	t.Run("what a call sets", func(t *testing.T) {
		sessionless(t, url)
		if got := collect(t, db, ctx, engine.ExecParams{SQL: "SET search_path = pg_catalog", MaxRows: 1}); got.kinds() != "started done finished" {
			t.Fatalf("SET: %s: %v", got.kinds(), got)
		}
		got := collect(t, db, ctx, engine.ExecParams{SQL: "SHOW search_path", MaxRows: 1})
		if got.kinds() != "started columns rows done finished" {
			t.Fatalf("SHOW: %s: %v", got.kinds(), got)
		}
		if path := got[2].GetRows().GetRows()[0].GetCells()[0].GetText(); path == "pg_catalog" {
			t.Errorf("search_path = %s", path)
		}
	})
}

func TestCountLimit(t *testing.T) { eachServer(t, testCountLimit) }

func testCountLimit(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()
	const many = "SELECT generate_series(1, 100000000)"
	tests := map[string]struct {
		params engine.ExecParams
		rows   int
		count  uint64
		capped bool
	}{
		"stops a longer result":           {params: engine.ExecParams{SQL: many, MaxRows: 7, CountLimit: 50}, rows: 7, count: 50, capped: true},
		"stops a longer read-only result": {params: engine.ExecParams{SQL: many, MaxRows: 7, CountLimit: 50, ReadOnly: true}, rows: 7, count: 50, capped: true},
		"at the rows kept":                {params: engine.ExecParams{SQL: many, MaxRows: 50, CountLimit: 50}, rows: 50, count: 50, capped: true},
		"leaves a result of its own size": {params: engine.ExecParams{SQL: "SELECT generate_series(1, 50)", MaxRows: 2, CountLimit: 50}, rows: 2, count: 50},
		"stops a read that counts all":    {params: engine.ExecParams{SQL: many, MaxRows: 7, CountLimit: 50, CountAll: true}, rows: 7, count: 50, capped: true},
		"is the rows kept without one":    {params: engine.ExecParams{SQL: many, MaxRows: 7}, rows: 7, count: 7, capped: true},
		"is the rows kept, read-only":     {params: engine.ExecParams{SQL: many, MaxRows: 7, ReadOnly: true}, rows: 7, count: 7, capped: true},
		"is none for a run that asks":     {params: engine.ExecParams{SQL: "SELECT generate_series(1, 5000)", MaxRows: 2, CountAll: true}, rows: 2, count: 5000},
		"is none for a write":             {params: engine.ExecParams{SQL: "UPDATE pgtest.people SET name = name RETURNING id", MaxRows: 2}, rows: 2, count: 50},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			got := collect(t, db, ctx, tt.params)
			if got.kinds() != "started columns rows done finished" {
				t.Fatalf("events = %s: %v", got.kinds(), got)
			}
			done := got[3].GetDone()
			if len(got[2].GetRows().GetRows()) != tt.rows || done.GetRowCount() != tt.count || done.GetRowCountCapped() != tt.capped || !done.GetTruncated() || done.HasCommandTag() == tt.capped {
				t.Errorf("rows = %d, done = %v", len(got[2].GetRows().GetRows()), done)
			}
			// A hundred million rows read to their end would take far longer.
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("took %s", took)
			}
		})
	}
	// Every connection of the pool, so those a statement was stopped on are among them.
	for range 8 {
		if got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1}); got.kinds() != "started columns rows done finished" {
			t.Fatalf("a statement afterwards: %s: %v", got.kinds(), got)
		}
	}
}

func TestActivityAndDatabases(t *testing.T) { eachServer(t, testActivityAndDatabases) }

func testActivityAndDatabases(t *testing.T, url string) {
	db := testDB(t, url)
	listed, err := db.Activity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if since := time.Since(listed.ReadTime); since < -time.Minute || since > time.Minute {
		t.Errorf("read at %v, the server's clock", listed.ReadTime)
	}
	backends := listed.Backends
	self := 0
	for _, b := range backends {
		if b.GetIsSelf() {
			self++
			if b.GetApplicationName() != "dbselect/test" || !b.GetClient() {
				t.Fatalf("self backend = %v", b)
			}
		}
	}
	if self == 0 && !serverOf(url).renames {
		t.Fatal("no self backend")
	}

	t.Run("a session changed since it was listed is not signalled", func(t *testing.T) {
		ctx := t.Context()
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		// A transaction holds a pooler's server connection, so its state is the console's alone.
		enginetest.Run(t, console, "BEGIN")
		pid := collectOn(t, console, engine.ExecParams{SQL: "SELECT pg_backend_pid()", MaxRows: 1})[2].GetRows().GetRows()[0].GetCells()[0].GetText()
		read, err := db.Activity(ctx)
		backends := read.Backends
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(backends, func(b *dbselectv1.BackendActivity) bool { return fmt.Sprint(b.GetPid()) == pid })
		if i < 0 {
			t.Fatalf("backend %s is not listed", pid)
		}
		listed := engine.Session{PID: backends[i].GetPid(), StateChange: backends[i].GetStateChangeTime().AsTime()}
		stale := listed
		stale.StateChange = stale.StateChange.Add(-time.Millisecond)
		if err := db.Terminate(ctx, stale); !errors.Is(err, engine.ErrSessionChanged) {
			t.Fatalf("terminate a stale session: %v", err)
		}
		if err := db.CancelQuery(ctx, stale); !errors.Is(err, engine.ErrSessionChanged) {
			t.Fatalf("cancel a stale session's statement: %v", err)
		}
		if err := db.CancelQuery(ctx, listed); err != nil {
			t.Fatalf("cancel the session as listed: %v", err)
		}
		if state := engine.TransactionOf(console); console.Lost() || state != dbselectv1.TransactionState_TRANSACTION_STATE_OPEN {
			t.Fatalf("lost = %v, transaction = %s", console.Lost(), state)
		}
	})

	databases, err := db.Databases(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	current := false
	for _, d := range databases {
		if d.GetCurrent() {
			current = true
			if d.GetName() != db.Info().Database || d.GetSizeBytes() == 0 {
				t.Fatalf("current database = %v", d)
			}
		}
	}
	if !current {
		t.Fatal("current database not listed")
	}

	clone, err := db.Clone(t.Context(), db.Info().Database)
	if err != nil {
		t.Fatal(err)
	}
	defer clone.Close()
	if clone.Info().Database != db.Info().Database || clone.Info().Username != db.Info().Username {
		t.Fatalf("clone info = %v", clone.Info())
	}
}

func TestLockWaits(t *testing.T) { eachServer(t, testLockWaits) }

func testLockWaits(t *testing.T, url string) {
	db := testDB(t, url)
	enginetest.LockWaits(t, enginetest.Chain{
		DB:     db.wrap(),
		Make:   []string{"CREATE TABLE pgtest.lock_chain (id integer PRIMARY KEY, n integer NOT NULL)", "INSERT INTO pgtest.lock_chain VALUES (1, 0)"},
		Drop:   []string{"DROP TABLE IF EXISTS pgtest.lock_chain"},
		Begin:  "BEGIN",
		ID:     "SELECT pg_catalog.pg_backend_pid()",
		Update: "UPDATE pgtest.lock_chain SET n = n + 1 WHERE id = 1",
		Alter:  []string{"ALTER TABLE pgtest.lock_chain ADD COLUMN extra integer"},
		Every:  true,
	})
}

func TestCascadeWalk(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) { enginetest.Cascade(t, enginetest.Cascades{DB: testDB(t, url).wrap()}) })
}

func TestCascade(t *testing.T) { eachServer(t, testCascade) }

func testCascade(t *testing.T, url string) {
	db := testDB(t, url)
	ctx := t.Context()

	// Person 1 owns pets 1 and 2 (cascade), pet 1 has two visits (no action), and people 3 and 4 name person 1 as
	// their mentor (no action).
	preview, err := db.PreviewDelete(ctx, "pgtest", "people", []*dbselectv1.RowKey{key("1")})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*dbselectv1.DependentRows{}
	for _, d := range preview {
		got[d.GetName()] = d
	}
	cases := map[string]struct {
		rows     uint64
		depth    uint32
		onDelete string
		via      string
	}{
		"people": {rows: 3, depth: 0},
		"pets":   {rows: 2, depth: 1, onDelete: "cascade", via: "people"},
		"visits": {rows: 2, depth: 2, onDelete: "no action", via: "pets"},
	}
	for name, want := range cases {
		d := got[name]
		if d == nil || d.GetRowCount() != want.rows || d.GetDepth() != want.depth || d.GetOnDelete() != want.onDelete || d.GetViaName() != want.via {
			t.Fatalf("%s = %v, want %+v", name, d, want)
		}
	}
	if _, _, err := commit(ctx, db, "people", engine.Changes{Deletes: []*dbselectv1.RowKey{key("1")}}); describe(err).GetCode() != "23503" {
		t.Fatalf("plain delete error = %v", err)
	}
	if n, _ := db.Count(ctx, "pgtest", "people", nil, ""); n != 50 {
		t.Fatalf("preview or failed delete changed rows: %d", n)
	}

	// The updates and the inserts share the cascade's transaction: refused, they take the deletes with them.
	changes := engine.Changes{
		Deletes: []*dbselectv1.RowKey{key("1")},
		Updates: []*dbselectv1.RowUpdate{set(key("2"), "name", cell("renamed"))},
		Inserts: []*dbselectv1.NewRow{person("refused", cell("angry"))},
	}
	if _, _, _, err := db.ApplyCascade(ctx, "pgtest", "people", changes); describe(err).GetCode() != "22P02" {
		t.Fatalf("an invalid enum value: err = %v", err)
	}
	for table, want := range map[string]uint64{"people": 50, "pets": 3, "visits": 3} {
		if n, _ := db.Count(ctx, "pgtest", table, nil, ""); n != want {
			t.Fatalf("%s has %d rows after a refused cascade, want %d", table, n, want)
		}
	}

	changes.Inserts = []*dbselectv1.NewRow{person("added", cell("happy"))}
	total, statements, deleted, err := db.ApplyCascade(ctx, "pgtest", "people", changes)
	if err != nil {
		t.Fatal(err)
	}
	sql := strings.Join(statements, "\n")
	if total != 9 || len(deleted) != 3 || deleted[0].GetName() != "people" || deleted[2].GetName() != "visits" || !strings.Contains(sql, "-- 2 rows referencing") {
		t.Fatalf("cascade = %d rows, %v, %q", total, deleted, sql)
	}
	if last := statements[len(statements)-2:]; !strings.HasPrefix(last[0], "UPDATE") || !strings.HasPrefix(last[1], "INSERT") {
		t.Fatalf("the updates and inserts do not follow the deletes: %q", sql)
	}
	for table, want := range map[string]uint64{"people": 48, "pets": 1, "visits": 1} {
		if n, _ := db.Count(ctx, "pgtest", table, nil, ""); n != want {
			t.Fatalf("%s has %d rows after the cascade, want %d", table, n, want)
		}
	}
}

// The databases of a server are listed whatever is dropped meanwhile.
func TestDatabasesDroppedMeanwhile(t *testing.T) {
	url := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("DBSELECT_TEST_DATABASE_URL is not set")
	}
	db := testDB(t, url)
	var dropping sync.WaitGroup
	for i := range 3 {
		dropping.Go(func() {
			name := "dbselect_dropped_" + strconv.Itoa(i)
			for range 40 {
				for _, sql := range []string{"DROP DATABASE IF EXISTS " + name, "CREATE DATABASE " + name + " STRATEGY wal_log", "DROP DATABASE " + name} {
					if _, err := db.pool.Exec(t.Context(), sql); err != nil {
						t.Error(err)
						return
					}
				}
			}
		})
	}
	dropped := make(chan struct{})
	go func() {
		dropping.Wait()
		close(dropped)
	}()
	for {
		select {
		case <-dropped:
			return
		default:
		}
		if got, err := db.Databases(t.Context()); err != nil || len(got) == 0 {
			t.Errorf("listed %d: %v", len(got), err)
		}
	}
}
