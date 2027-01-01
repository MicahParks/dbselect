package postgres

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const partTrigger = "CREATE FUNCTION {schema}.part_tf() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'"

// TestCompareParts compares what a view has beside its query, and tables that have their columns from another.
func TestCompareParts(t *testing.T) { eachServer(t, testCompareParts) }

func testCompareParts(t *testing.T, url string) {
	db := testDB(t, url).wrap()
	t.Run("views", func(t *testing.T) {
		enginetest.ClausesSuite(t, comparing(db), enginetest.Clauses{
			Source: []string{
				"CREATE TABLE {schema}.b (id integer, c text)", partTrigger,
				"CREATE VIEW {schema}.fresh AS SELECT id, c FROM {schema}.b",
				"ALTER VIEW {schema}.fresh ALTER COLUMN c SET DEFAULT 'x'",
				"COMMENT ON COLUMN {schema}.fresh.c IS 'its c'",
				"CREATE TRIGGER fresh_t INSTEAD OF INSERT ON {schema}.fresh FOR EACH ROW EXECUTE FUNCTION {schema}.part_tf()",
				"CREATE VIEW {schema}.grown AS SELECT id, c FROM {schema}.b",
				"ALTER VIEW {schema}.grown ALTER COLUMN id SET DEFAULT 7",
				"ALTER VIEW {schema}.grown ALTER COLUMN c SET DEFAULT 'y'",
				"CREATE TRIGGER grown_t INSTEAD OF INSERT OR UPDATE ON {schema}.grown FOR EACH ROW EXECUTE FUNCTION {schema}.part_tf()",
				"CREATE MATERIALIZED VIEW {schema}.held AS SELECT id, c FROM {schema}.b",
				"CREATE UNIQUE INDEX held_id ON {schema}.held (id)",
			},
			Target: []string{
				"CREATE TABLE {schema}.b (id integer, c text)", partTrigger,
				"CREATE VIEW {schema}.grown AS SELECT id FROM {schema}.b",
				"ALTER VIEW {schema}.grown ALTER COLUMN id SET DEFAULT 6",
				"COMMENT ON COLUMN {schema}.grown.id IS 'old'",
				"CREATE TRIGGER grown_t INSTEAD OF INSERT ON {schema}.grown FOR EACH ROW EXECUTE FUNCTION {schema}.part_tf()",
				"CREATE TRIGGER grown_old INSTEAD OF DELETE ON {schema}.grown FOR EACH ROW EXECUTE FUNCTION {schema}.part_tf()",
				"CREATE MATERIALIZED VIEW {schema}.held AS SELECT id, c FROM {schema}.b",
			},
			Made: []string{
				"view:fresh", "view:fresh/column:c", "view:fresh/comment:c", "view:fresh/trigger:fresh_t",
				"view:grown/query", "view:grown/column:id", "view:grown/column:c", "view:grown/comment:id", "view:grown/trigger:grown_t", "view:grown/trigger:grown_old",
			},
			Hand: []string{"view:held/query"},
		})
	})
	t.Run("children", func(t *testing.T) {
		enginetest.ClausesSuite(t, comparing(db), enginetest.Clauses{
			Source: append([]string{
				partTrigger,
				"CREATE TABLE {schema}.ev (id bigint NOT NULL, at date NOT NULL, n integer DEFAULT 2, note text DEFAULT 'x', CONSTRAINT ev_key PRIMARY KEY (id, at), CONSTRAINT ev_note CHECK (note <> '')) PARTITION BY RANGE (at)",
				"CREATE INDEX ev_n ON {schema}.ev (n)",
				"CREATE TRIGGER ev_t AFTER INSERT OR UPDATE ON {schema}.ev FOR EACH ROW EXECUTE FUNCTION {schema}.part_tf()",
				"CREATE TABLE {schema}.ev_2 PARTITION OF {schema}.ev FOR VALUES FROM ('2027-01-01') TO ('2028-01-01')",
				"ALTER TABLE {schema}.ev_2 ALTER COLUMN note SET DEFAULT 'two'",
				"CREATE TABLE {schema}.ev_3 PARTITION OF {schema}.ev FOR VALUES FROM ('2028-01-01') TO ('2030-01-01')",
				"CREATE INDEX ev_3_own ON {schema}.ev_3 (note)",
			}, children("id bigint, n integer, CONSTRAINT base_n CHECK (n > 0)")...),
			Target: append([]string{
				partTrigger,
				"CREATE TABLE {schema}.ev (id integer, at date NOT NULL, n integer, gone text) PARTITION BY RANGE (at)",
				"CREATE INDEX ev_at ON {schema}.ev (at)",
				"CREATE TRIGGER ev_t AFTER INSERT ON {schema}.ev FOR EACH ROW EXECUTE FUNCTION {schema}.part_tf()",
				"CREATE TABLE {schema}.ev_2 PARTITION OF {schema}.ev FOR VALUES FROM ('2027-01-01') TO ('2028-01-01')",
				"CREATE TABLE {schema}.ev_3 PARTITION OF {schema}.ev FOR VALUES FROM ('2028-01-01') TO ('2029-01-01')",
			}, children("id integer, old text, CONSTRAINT base_old CHECK (id < 9)")...),
			Made: []string{
				"table:ev/column:id", "table:ev/column:n", "table:ev/column:note", "table:ev/column:gone", "table:ev/key:ev_key", "table:ev/check:ev_note",
				"table:ev/index:ev_n", "table:ev/index:ev_at", "table:ev/trigger:ev_t", "table:ev_3/index:ev_3_own",
				"table:base/column:id", "table:base/column:n", "table:base/column:old", "table:base/check:base_n", "table:base/check:base_old",
			},
			Hand:  []string{"table:ev_3/options"},
			Later: []string{"table:ev_2/column:note"},
		})
	})
}

func children(columns string) []string {
	return []string{
		"CREATE TABLE {schema}.base (" + columns + ")",
		"CREATE TABLE {schema}.child (extra text) INHERITS ({schema}.base)",
		"CREATE TABLE {schema}.grandchild () INHERITS ({schema}.child)",
	}
}

// TestMigrationParts takes the same there and back by files.
func TestMigrationParts(t *testing.T) { eachServer(t, testMigrationParts) }

func testMigrationParts(t *testing.T, url string) {
	db := testDB(t, url).wrap()
	view := func(a string) []string {
		return []string{
			"CREATE TABLE {schema}.t (id integer, a " + a + ")",
			"CREATE VIEW {schema}.v AS SELECT id, a FROM {schema}.t WHERE a > 1",
			"ALTER VIEW {schema}.v ALTER COLUMN a SET DEFAULT 7",
		}
	}
	m := enginetest.Migrating{
		DB: db, Driver: Driver{}, Schema: "dbselect_mig",
		Drop:  []string{"DROP SCHEMA IF EXISTS {schema} CASCADE"},
		Setup: []string{"CREATE SCHEMA {schema}"},
		Pairs: map[string]enginetest.Pair{
			"a view in the way has a default": {Old: view("integer"), New: view("bigint")},
			"a partitioned table and its partition": {
				Old: []string{
					"CREATE TABLE {schema}.ev (id integer, at date NOT NULL, gone text) PARTITION BY RANGE (at)",
					"CREATE TABLE {schema}.ev_1 PARTITION OF {schema}.ev FOR VALUES FROM ('2026-01-01') TO ('2027-01-01')",
					"CREATE INDEX ev_at ON {schema}.ev (at)",
				},
				New: []string{
					"CREATE TABLE {schema}.ev (id bigint NOT NULL, at date NOT NULL, note text DEFAULT 'x', CONSTRAINT ev_key PRIMARY KEY (id, at)) PARTITION BY RANGE (at)",
					"CREATE TABLE {schema}.ev_1 PARTITION OF {schema}.ev FOR VALUES FROM ('2026-01-01') TO ('2027-01-01')",
					"CREATE INDEX ev_id ON {schema}.ev (id)",
				},
			},
			"a table that inherits": {
				Old: []string{"CREATE TABLE {schema}.base (id integer)", "CREATE TABLE {schema}.child (extra integer) INHERITS ({schema}.base)"},
				New: []string{"CREATE TABLE {schema}.base (id bigint, n integer, CONSTRAINT base_n CHECK (n > 0))", "CREATE TABLE {schema}.child (extra integer) INHERITS ({schema}.base)"},
			},
			"a view over a partition of a column of a new type": {
				Old: []string{
					"CREATE TABLE {schema}.ev (id integer, at date) PARTITION BY RANGE (at)",
					"CREATE TABLE {schema}.ev_1 PARTITION OF {schema}.ev FOR VALUES FROM ('2026-01-01') TO ('2027-01-01')",
					"CREATE VIEW {schema}.v AS SELECT id FROM {schema}.ev_1",
				},
				New: []string{
					"CREATE TABLE {schema}.ev (id bigint, at date) PARTITION BY RANGE (at)",
					"CREATE TABLE {schema}.ev_1 PARTITION OF {schema}.ev FOR VALUES FROM ('2026-01-01') TO ('2027-01-01')",
					"CREATE VIEW {schema}.v AS SELECT id FROM {schema}.ev_1",
				},
			},
			"an exclusion goes": {
				Old:    []string{"CREATE TABLE {schema}.t (id integer PRIMARY KEY, r int4range, n integer, CONSTRAINT t_ex EXCLUDE USING gist (r WITH &&))"},
				New:    []string{"CREATE TABLE {schema}.t (id integer PRIMARY KEY, n integer)"},
				ByHand: []string{"down table:t/exclusion:t_ex", "back up table:t/exclusion:t_ex"},
			},
			"keys over time": {
				Old: []string{
					"CREATE TABLE {schema}.room (id int4range, during daterange, CONSTRAINT room_pk PRIMARY KEY (id, during WITHOUT OVERLAPS))",
					"CREATE TABLE {schema}.book (id integer, room int4range, during daterange, CONSTRAINT book_fk FOREIGN KEY (room, PERIOD during) REFERENCES {schema}.room (id, PERIOD during))",
				},
				New: []string{"CREATE TABLE {schema}.other (id integer)"},
			},
		},
	}
	if major(db.Info().ServerVersion) < 18 {
		// A key WITHOUT OVERLAPS is 18's.
		delete(m.Pairs, "keys over time")
	}
	enginetest.MigrationSuite(t, m)
}
