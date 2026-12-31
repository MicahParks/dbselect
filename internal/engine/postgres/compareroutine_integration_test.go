package postgres

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCompareRoutines(t *testing.T) { eachServer(t, testCompareRoutines) }

func testCompareRoutines(t *testing.T, url string) {
	enginetest.CompareRoutines(t, enginetest.ComparingRoutines{
		DB:           testDB(t, url).wrap(),
		SourceSchema: "dbselect_cmpr_a",
		TargetSchema: "dbselect_cmpr_b",
		Drop:         []string{"DROP SCHEMA IF EXISTS {schema} CASCADE"},
		Setup: []string{
			"CREATE SCHEMA {schema}",
			"CREATE TABLE {schema}.t (id integer PRIMARY KEY, n integer)",
			"CREATE FUNCTION {schema}.same(a integer DEFAULT 1) RETURNS bigint LANGUAGE sql STABLE SET search_path TO {schema}, pg_temp AS 'SELECT count(*) + a FROM {schema}.t'",
			"CREATE AGGREGATE {schema}.total(integer) (SFUNC = int4pl, STYPE = integer)",
		},
		SourceOnly: []string{
			// Two that call each other: neither can be made first with its body checked.
			"CREATE FUNCTION {schema}.even(n integer) RETURNS boolean LANGUAGE sql AS 'SELECT true'",
			"CREATE FUNCTION {schema}.odd(n integer) RETURNS boolean LANGUAGE sql AS 'SELECT CASE WHEN n = 0 THEN false ELSE {schema}.even(n - 1) END'",
			"CREATE OR REPLACE FUNCTION {schema}.even(n integer) RETURNS boolean LANGUAGE sql AS 'SELECT CASE WHEN n = 0 THEN true ELSE {schema}.odd(n - 1) END'",
			"CREATE FUNCTION {schema}.twice(a integer) RETURNS integer LANGUAGE sql IMMUTABLE AS 'SELECT a * 2'",
			"CREATE FUNCTION {schema}.twice(a text) RETURNS text LANGUAGE sql IMMUTABLE AS 'SELECT a || a'",
			"CREATE FUNCTION {schema}.wider(a integer, b integer DEFAULT 1) RETURNS bigint LANGUAGE sql AS 'SELECT a + b::bigint'",
			"CREATE FUNCTION {schema}.renamed(b integer) RETURNS integer LANGUAGE sql AS 'SELECT b'",
			"CREATE TABLE {schema}.made (id integer PRIMARY KEY, n integer DEFAULT {schema}.twice(1), CONSTRAINT made_n CHECK ({schema}.twice(n) > 0))",
			"CREATE FUNCTION {schema}.label(r {schema}.made) RETURNS text LANGUAGE sql AS 'SELECT r.id::text'",
			"CREATE VIEW {schema}.a_view AS SELECT id, {schema}.label(m) AS label, {schema}.even(id) AS even FROM {schema}.made m",
			"CREATE FUNCTION {schema}.first(r {schema}.a_view) RETURNS text LANGUAGE sql AS 'SELECT r.label'",
			"CREATE FUNCTION {schema}.counted() RETURNS bigint LANGUAGE sql BEGIN ATOMIC SELECT count(*) FROM {schema}.a_view; END",
			"CREATE VIEW {schema}.b_view AS SELECT {schema}.first(v) AS first, {schema}.counted() AS n FROM {schema}.a_view v",
			"CREATE PROCEDURE {schema}.add_one(IN id integer) LANGUAGE plpgsql AS $$\nBEGIN\n  -- one row; no more\n  INSERT INTO {schema}.made (id) VALUES (id);\nEND\n$$",
			"CREATE FUNCTION {schema}.touch() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'",
			"CREATE TRIGGER touched BEFORE INSERT ON {schema}.made FOR EACH ROW EXECUTE FUNCTION {schema}.touch()",
			"CREATE FUNCTION {schema}.either() RETURNS integer LANGUAGE sql AS 'SELECT 1'",
		},
		TargetOnly: []string{
			"CREATE FUNCTION {schema}.twice(a integer) RETURNS integer LANGUAGE sql IMMUTABLE AS 'SELECT a + a'",
			"REVOKE ALL ON FUNCTION {schema}.twice(integer) FROM PUBLIC",
			"GRANT EXECUTE ON FUNCTION {schema}.twice(integer) TO pg_monitor WITH GRANT OPTION",
			"CREATE FUNCTION {schema}.wider(a integer, b integer DEFAULT 1) RETURNS integer LANGUAGE sql AS 'SELECT a + b'",
			"REVOKE ALL ON FUNCTION {schema}.wider(integer, integer) FROM PUBLIC",
			"GRANT EXECUTE ON FUNCTION {schema}.wider(integer, integer) TO pg_monitor WITH GRANT OPTION",
			"COMMENT ON FUNCTION {schema}.wider(integer, integer) IS 'it''s kept'",
			"CREATE FUNCTION {schema}.renamed(a integer) RETURNS integer LANGUAGE sql AS 'SELECT a'",
			"CREATE TABLE {schema}.old (id integer)",
			"CREATE FUNCTION {schema}.gone(r {schema}.old) RETURNS integer LANGUAGE sql AS 'SELECT r.id'",
			"CREATE FUNCTION {schema}.gone_too() RETURNS bigint LANGUAGE sql BEGIN ATOMIC SELECT count({schema}.gone(o)) FROM {schema}.old o; END",
			"CREATE VIEW {schema}.old_view AS SELECT {schema}.gone_too() AS n",
			"CREATE PROCEDURE {schema}.either() LANGUAGE sql AS 'SELECT 1'",
		},
		Want: []string{
			"routine:even(integer) add", "routine:odd(integer) add", "routine:twice(integer) change", "routine:twice(text) add",
			"routine:wider(integer, integer) change", "routine:renamed(integer) change", "table:made add", "routine:label(made) add",
			"view:a_view add", "routine:first(a_view) add", "routine:counted() add", "view:b_view add", "routine:add_one(integer) add",
			"routine:touch() add", "routine:either() change by hand",
			"table:old drop", "routine:gone(old) drop", "routine:gone_too() drop", "view:old_view drop",
		},
		Uncompared: []string{"total(integer)"},
		Keeps: `SELECT p.proname, r.rolname, (SELECT string_agg(a::text, ',' ORDER BY a::text) FROM unnest(p.proacl) a), obj_description(p.oid, 'pg_proc')
			FROM pg_proc p JOIN pg_roles r ON r.oid = p.proowner WHERE p.pronamespace = '{schema}'::regnamespace AND p.proname IN ('wider', 'renamed') OR p.oid = '{schema}.twice(integer)'::regprocedure ORDER BY 1`,
		Calls: []string{"CALL {schema}.add_one(4)", "INSERT INTO {schema}.made (id) SELECT 1 / (count(*) FILTER (WHERE even AND label = '4'))::int FROM {schema}.a_view"},
	})
}
