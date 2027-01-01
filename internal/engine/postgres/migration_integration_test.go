package postgres

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestMigration(t *testing.T) { eachServer(t, testMigration) }

func testMigration(t *testing.T, url string) {
	db := testDB(t, url).wrap()
	t.Run("compared", func(t *testing.T) { enginetest.MigrateCompared(t, comparing(db), Driver{}, nil) })
	m := enginetest.Migrating{
		DB: db, Driver: Driver{}, Schema: "dbselect_mig",
		Drop:  []string{"DROP SCHEMA IF EXISTS {schema} CASCADE"},
		Setup: []string{"CREATE SCHEMA {schema}"},
		Pairs: map[string]enginetest.Pair{
			"a column of each kind": {
				Old: []string{
					"CREATE TABLE {schema}.t (id integer PRIMARY KEY, a text, gone integer DEFAULT 5 NOT NULL, n varchar(40))",
					"INSERT INTO {schema}.t VALUES (1, '12', 3, 'x')",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id bigint PRIMARY KEY, a integer NOT NULL, n varchar(80) DEFAULT 'it''s', new boolean DEFAULT true NOT NULL)",
					"INSERT INTO {schema}.t VALUES (1, 12, 'x', false)",
				},
				Says: []string{
					"down: The values of the column gone of t are not brought back: the column is made again, after the table's other columns, and every row has its default, 5 there.",
					"up: The column gone of t is dropped, with every value in it.",
					"up: Making the column a of t NOT NULL is refused while a row has NULL there.",
				},
			},
			"a key keeps its name with its table": {
				Old: []string{"CREATE TABLE {schema}.t (id integer CONSTRAINT the_key PRIMARY KEY, a varchar(20) COLLATE \"C\")"},
				New: []string{"CREATE TABLE {schema}.other (id integer PRIMARY KEY)"},
			},
			"what a key and an index are beyond their columns": {
				Old: []string{
					"CREATE TABLE {schema}.p (id integer PRIMARY KEY, code text, CONSTRAINT p_code UNIQUE (code) DEFERRABLE INITIALLY DEFERRED)",
					"CREATE UNLOGGED TABLE {schema}.t (id integer PRIMARY KEY, p_id integer, n integer, u integer, CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id) MATCH FULL DEFERRABLE INITIALLY DEFERRED, " +
						"CONSTRAINT t_u UNIQUE NULLS NOT DISTINCT (u))",
					"ALTER TABLE {schema}.t ADD CONSTRAINT t_n CHECK (n > 0) NOT VALID",
					"CREATE INDEX t_n_index ON {schema}.t (n) WITH (fillfactor = 70)",
					"CREATE UNIQUE INDEX t_nd ON {schema}.t (n) NULLS NOT DISTINCT",
				},
				New: []string{"CREATE TABLE {schema}.other (id integer PRIMARY KEY)"},
				Says: []string{
					"down: The constraint t_u of t is made without: NULLS NOT DISTINCT.",
					"down: The constraint t_p of t is made without: MATCH FULL, DEFERRABLE INITIALLY DEFERRED.",
					"down: The constraint t_n of t is made without: NOT VALID.",
					"down: The index t_nd of t is made without: NULLS NOT DISTINCT.",
					"down: The index t_n_index of t is made without: WITH (fillfactor='70').",
				},
				Loses: []string{"NOT VALID", "NULLS NOT DISTINCT", "MATCH FULL", "DEFERRABLE", "fillfactor", "CHECK (n > 0)", "t_n_index", "t_nd", "t_u", "FOREIGN KEY (p_id)", "UNIQUE (code)", "UNIQUE (u)"},
			},
			"a serial's sequence goes and comes with its table": {
				Old: []string{"CREATE TABLE {schema}.t (id serial PRIMARY KEY, note text)", "INSERT INTO {schema}.t (note) VALUES ('a')"},
				New: []string{"CREATE TABLE {schema}.other (id bigserial PRIMARY KEY)"},
				Says: []string{
					"down: The rows of the table t are not brought back: the table is made again empty.",
					"down: The table other is dropped, with every row in it.",
				},
			},
			"a view gives a column up, and one is over it": {
				Old: []string{
					"CREATE TABLE {schema}.t (id integer, a integer, b text)",
					"CREATE VIEW {schema}.v WITH (security_barrier=true) AS SELECT id, a FROM {schema}.t",
					"CREATE VIEW {schema}.a_over AS SELECT id FROM {schema}.v",
					"COMMENT ON VIEW {schema}.a_over IS 'over'",
					"COMMENT ON COLUMN {schema}.a_over.id IS 'its id'",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id integer, a integer, b text)",
					"CREATE VIEW {schema}.v WITH (security_barrier=true) AS SELECT id, a, b FROM {schema}.t",
					"CREATE VIEW {schema}.a_over AS SELECT id FROM {schema}.v",
					"COMMENT ON VIEW {schema}.a_over IS 'over'",
					"COMMENT ON COLUMN {schema}.a_over.id IS 'its id'",
				},
				Says: []string{"down: The view a_over is in the way of a change, so it is dropped and made again"},
			},
			"a view reads a column of another type": {
				Old: []string{"CREATE TABLE {schema}.t (id integer, a integer)", "CREATE VIEW {schema}.v AS SELECT id, a FROM {schema}.t WHERE a > 1"},
				New: []string{"CREATE TABLE {schema}.t (id integer, a bigint)", "CREATE VIEW {schema}.v AS SELECT id, a FROM {schema}.t WHERE a > 1"},
			},
			"keys, checks, and references": {
				Old: []string{
					"CREATE TABLE {schema}.p (id integer PRIMARY KEY, code text)",
					"CREATE TABLE {schema}.t (id integer, p_id integer, a integer, CONSTRAINT t_a CHECK (a > 0), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id))",
				},
				New: []string{
					"CREATE TABLE {schema}.p (id integer PRIMARY KEY, code text NOT NULL, CONSTRAINT p_code UNIQUE (code))",
					"CREATE TABLE {schema}.t (id integer PRIMARY KEY, p_id integer, a integer, code text, CONSTRAINT t_a CHECK (a > 1), " +
						"CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id) ON UPDATE CASCADE ON DELETE SET NULL, CONSTRAINT t_code FOREIGN KEY (code) REFERENCES {schema}.p (code))",
				},
			},
			"indexes the app makes, and does not": {
				Old: []string{"CREATE TABLE {schema}.t (id integer, a integer, b text)", "CREATE INDEX t_a ON {schema}.t (a)", "CREATE INDEX t_down ON {schema}.t (a, id)"},
				New: []string{
					"CREATE TABLE {schema}.t (id integer, a integer, b text)", "CREATE UNIQUE INDEX t_b ON {schema}.t (b, a) INCLUDE (id)",
					"CREATE INDEX t_part ON {schema}.t (a) WHERE a > 0", "CREATE INDEX t_down ON {schema}.t (a DESC, id)",
					"CREATE INDEX t_last ON {schema}.t (b DESC NULLS LAST)",
				},
				ByHand: []string{"up table:t/index:t_part", "up table:t/index:t_last", "back down table:t/index:t_part", "back down table:t/index:t_last"},
				Says:   []string{`up: CREATE INDEX "t_down" ON "dbselect_mig"."t" ("a" DESC, "id");`},
			},
			"enum types, sequences, and triggers": {
				Old: []string{
					"CREATE TYPE {schema}.mood AS ENUM ('sad', 'it''s ok')", "CREATE TABLE {schema}.t (id integer, m {schema}.mood DEFAULT 'sad')", "CREATE SEQUENCE {schema}.s INCREMENT 2",
					"CREATE FUNCTION {schema}.f() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
					"CREATE TRIGGER trg BEFORE INSERT ON {schema}.t FOR EACH ROW EXECUTE FUNCTION {schema}.f()",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id integer, m text)", "CREATE TYPE {schema}.size AS ENUM ('s', 'l')", "CREATE TABLE {schema}.u (s {schema}.size, l {schema}.size[])",
					"CREATE SEQUENCE {schema}.s INCREMENT 3 CACHE 5", "CREATE SEQUENCE {schema}.s2 START 10",
				},
				Says: []string{"back down: The number the sequence s2 had reached is not brought back: it starts again at 10."},
			},
			"routines": {
				Old: []string{
					"CREATE FUNCTION {schema}.f(a integer) RETURNS integer LANGUAGE sql AS $$SELECT a + 1$$", "CREATE FUNCTION {schema}.g(a integer) RETURNS integer LANGUAGE sql AS $$SELECT a$$",
					"CREATE PROCEDURE {schema}.p(a integer) LANGUAGE plpgsql AS $$BEGIN PERFORM {schema}.f(a); END;$$",
				},
				New: []string{
					"CREATE FUNCTION {schema}.f(a integer) RETURNS bigint LANGUAGE sql AS $$SELECT a + 1::bigint -- one more$$", "CREATE FUNCTION {schema}.h(a integer) RETURNS integer LANGUAGE sql AS $$SELECT a$$",
					"CREATE PROCEDURE {schema}.p(a integer) LANGUAGE plpgsql AS $$BEGIN PERFORM {schema}.h(a); END;$$",
				},
				Says: []string{"up: The routine f(integer) cannot be replaced where it is, so it is dropped and made again"},
			},
			"what the app leaves to hand": {
				Old: []string{"CREATE TABLE {schema}.t (id integer, a integer)", "CREATE MATERIALIZED VIEW {schema}.mv AS SELECT id FROM {schema}.t"},
				New: []string{
					"CREATE TABLE {schema}.t (id integer, a integer, twice integer GENERATED ALWAYS AS (a * 2) STORED)",
					"CREATE TABLE {schema}.made (id integer GENERATED BY DEFAULT AS IDENTITY, a integer, sum integer GENERATED ALWAYS AS (a + 1) STORED)",
				},
				ByHand: []string{
					"up table:t/column:twice", "up table:made/column:sum", "up view:mv",
					"back up view:mv", "back down table:made/column:sum", "back down table:t/column:twice",
				},
			},
			"names and text that would end a comment or a statement": {
				Old: []string{`CREATE TABLE {schema}."a;""b" (id integer)`},
				New: []string{
					`CREATE TABLE {schema}."a;""b" (id integer, "x` + "\n" + `y" text DEFAULT E'-- \n;')`,
					"CREATE TABLE {schema}.\"line\nDROP TABLE nothing;\" (id integer)",
					"CREATE INDEX part ON {schema}.\"line\nDROP TABLE nothing;\" (id) WHERE id > 0",
				},
				ByHand: []string{"up table:line\nDROP TABLE nothing;/index:part", "back down table:line\nDROP TABLE nothing;/index:part"},
			},
		},
	}
	if major(db.Info().ServerVersion) < 15 {
		// NULLS NOT DISTINCT is 15's.
		delete(m.Pairs, "what a key and an index are beyond their columns")
	}
	enginetest.MigrationSuite(t, m)
}
