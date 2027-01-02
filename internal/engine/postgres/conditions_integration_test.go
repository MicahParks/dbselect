package postgres

import (
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// conditioned are the values of the types PostgreSQL and CockroachDB share.
var conditioned = []enginetest.Sought{
	{Type: "INT", Value: "-5", Other: "5"}, {Type: "BIGINT", Value: "9223372036854775807", Other: "1"}, {Type: "NUMERIC", Value: "1.50", Other: "1.51"}, {Type: "NUMERIC", Value: "'NaN'", Other: "1"},
	{Type: "REAL", Value: "0.1", Other: "0.2"}, {Type: "REAL", Value: "'NaN'", Other: "0.2"}, {Type: "DOUBLE PRECISION", Value: "0.1", Other: "0.2"}, {Type: "DOUBLE PRECISION", Value: "'-Infinity'", Other: "'Infinity'"},
	{Type: "BOOLEAN", Value: "TRUE", Other: "FALSE"}, {Type: "OID", Value: "'1'", Other: "'2'"},
	{Type: "TEXT", Value: `'C:\temp\it''s'`, Other: "'C'"}, {Type: "TEXT", Value: "repeat('it''s', 50)", Other: "''"}, {Type: "VARCHAR(20)", Value: "''", Other: "'a'"}, {Type: "CHAR(5)", Value: "'ab'", Other: "'abc'"}, {Type: "NAME", Value: "'a'", Other: "'b'"},
	{Type: "TEXT[]", Value: `ARRAY['a,b', NULL, '"c\']`, Other: "ARRAY['a']"}, {Type: "INT[]", Value: "ARRAY[1, 2]", Other: "ARRAY[2, 1]"}, {Type: "NUMERIC(10,2)[]", Value: "ARRAY[1.5]", Other: "ARRAY[2.5]"},
	{Type: "UUID", Value: "'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11'", Other: "'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a12'"}, {Type: "BYTEA", Value: `'\x00ff'`, Other: `'\x00'`},
	{Type: "DATE", Value: "'2024-01-15'", Other: "'2024-01-16'"}, {Type: "TIME", Value: "'10:30:00.5'", Other: "'10:30'"}, {Type: "TIMETZ", Value: "'10:30:00+05:30'", Other: "'10:30+05'"},
	{Type: "TIMESTAMP(3)", Value: "'2024-01-15 10:30:00.123'", Other: "'2024-01-15 10:30:00'"}, {Type: "TIMESTAMPTZ", Value: "'2024-01-15 10:30:00.123456+05:30'", Other: "'2024-01-15 10:30:00.123456+05'"},
	{Type: "INTERVAL", Value: "'1 year -2 days 03:04:05.6'", Other: "'1 year'"},
	{Type: "JSONB", Value: `'{"a": 1.50, "b": [null, "it''s \\ "]}'`, Other: `'{"a": 1}'`}, {Type: "JSONB", Value: `'"a"'`, Other: `'1'`},
	{Type: "INET", Value: "'10.0.0.1/8'", Other: "'10.0.0.1'"}, {Type: "BIT(3)", Value: "B'101'", Other: "B'100'"}, {Type: "VARBIT(8)", Value: "B'101'", Other: "B'1010'"},
	{Type: "TSVECTOR", Value: "'a:1 b:2'", Other: "'a:1'"}, {Type: "TSQUERY", Value: "'a & b'", Other: "'a'"}, {Type: "REFCURSOR", Value: "'a'", Other: "'b'"},
	{Type: "REGCLASS", Value: "'pg_catalog.pg_class'", Other: "'pg_catalog.pg_type'"}, {Type: "REGPROC[]", Value: "'{}'", Other: "NULL"},
	{Type: `"Conditioned Mood"`, Value: "'so so'", Other: "'glad'"}, {Type: `"Conditioned Mood"[]`, Value: `ARRAY['so so'::"Conditioned Mood"]`, Other: "'{}'"},
}

// postgresAlone are those of the types that PostgreSQL alone has.
var postgresAlone = []enginetest.Sought{
	{Type: "JSONB[]", Value: `ARRAY['{"a": 1}'::JSONB]`, Other: "'{}'"}, {Type: "REGTYPE", Value: "'integer'", Other: "'text'"}, {Type: "MONEY", Value: "'-1234.5'", Other: "'1'"}, {Type: `"char"`, Value: "'a'", Other: "'b'"}, {Type: "INT[][]", Value: "'[0:1][1:2]={{1,2},{3,4}}'", Other: "'{{1,2},{3,4}}'"},
	{Type: "JSON", Value: `'{"a": 1,  "b": [null, "it''s \\ "]}'`, Other: `'{"a": 1}'`}, {Type: "JSON[]", Value: `ARRAY['{"a": 1}'::JSON]`, Other: "'{}'"},
	{Type: "XML", Value: "'<a>it''s</a>'", Other: "'<a/>'"}, {Type: "JSONPATH", Value: "'$.a[*]'", Other: "'$.b'"},
	{Type: "POINT", Value: "'(1.5,-2)'", Other: "'(1,2)'"}, {Type: "POINT[]", Value: "ARRAY['(1.5,-2)'::POINT]", Other: "'{}'"}, {Type: "LINE", Value: "'{1,2,3}'", Other: "'{1,2,4}'"}, {Type: "LSEG", Value: "'[(0,0),(1,1)]'", Other: "'[(0,0),(1,1.0000001)]'"},
	{Type: "BOX", Value: "'(1,1),(0,0)'", Other: "'(3,3),(2,2)'"}, {Type: "PATH", Value: "'((0,0),(1,1))'", Other: "'((5,5),(6,6))'"}, {Type: "POLYGON", Value: "'((0,0),(1,1),(1,0))'", Other: "'((0,0),(2,2),(2,0))'"}, {Type: "CIRCLE", Value: "'<(0,0),1>'", Other: "'<(5,5),1>'"},
	{Type: "CIDR", Value: "'10.0.0.0/8'", Other: "'10.0.0.0/9'"}, {Type: "MACADDR", Value: "'08:00:2b:01:02:03'", Other: "'08:00:2b:01:02:04'"}, {Type: "MACADDR8", Value: "'08:00:2b:01:02:03:04:05'", Other: "'08:00:2b:01:02:03:04:06'"},
	{Type: "INT4RANGE", Value: "'[1,5)'", Other: "'[1,6)'"}, {Type: "TSTZRANGE", Value: "'[2024-01-15 10:30+00,)'", Other: "'empty'"}, {Type: "NUMMULTIRANGE", Value: "'{[1,2),[3,4)}'", Other: "'{}'"},
	{Type: "PG_LSN", Value: "'16/B374D848'", Other: "'0/0'"}, {Type: "XID", Value: "'7'", Other: "'8'"}, {Type: "TID", Value: "'(0,1)'", Other: "'(0,2)'"}, {Type: "PG_SNAPSHOT", Value: "'10:20:10,14'", Other: "'10:20:'"}, {Type: "ACLITEM[]", Value: "'{=r/dbselect}'", Other: "'{}'"},
	{Type: "INT2VECTOR", Value: "'1 2'", Other: "'2 1'"}, {Type: "OIDVECTOR", Value: "'1 2'", Other: "'2 1'"},
	{Type: `"Conditioned Pair"`, Value: `ROW(1, 'a, b', '{"a": 1}')`, Other: "ROW(1, NULL, NULL)"}, {Type: `"Conditioned Pair"[]`, Value: `ARRAY[ROW(1, 'a', NULL)::"Conditioned Pair"]`, Other: "'{}'"},
	{Type: "conditioned_json", Value: `'{"a": 1}'`, Other: "'{}'"}, {Type: "conditioned_mood", Value: "'so so'", Other: "'glad'"}, {Type: "conditioned_number", Value: "1.5", Other: "2"}, {Type: "conditioned_number[]", Value: "'{1.5}'", Other: "'{}'"},
}

func testConditions(t *testing.T, db *DB, sought []enginetest.Sought, types ...string) {
	drop := []string{"DROP TABLE IF EXISTS conditioned", "DROP DOMAIN IF EXISTS conditioned_json, conditioned_mood, conditioned_number", `DROP TYPE IF EXISTS "Conditioned Pair", "Conditioned Mood"`}
	if len(types) == 1 {
		drop = slices.Delete(drop, 1, 2)
	}
	enginetest.Exec(t, db, append(drop, types...)...)
	t.Cleanup(func() { enginetest.Exec(t, db, drop...) })
	enginetest.Conditions(t, enginetest.Conditioned{DB: db, Schema: "public", Sought: sought})
}

const moods = `CREATE TYPE "Conditioned Mood" AS ENUM ('so so', 'glad')`

// extended are those of extensions, which leave the = of every other type as it is.
var extended = []enginetest.Sought{
	{Type: "CITEXT", Value: "'It''s'", Other: "'its'"}, {Type: "CITEXT[]", Value: "ARRAY['a'::CITEXT]", Other: "'{}'"}, {Type: "HSTORE", Value: `'a=>1, "b c"=>NULL'`, Other: "''"}, {Type: "LTREE", Value: "'a.b'", Other: "'a'"},
}

// TestConditions finds rows where another login has made an = for each type that lacks one of exactly its own, and where
// no one has made any but extensions.
func TestConditions(t *testing.T) {
	types := []string{moods, `CREATE TYPE "Conditioned Pair" AS (n INT, "a text" TEXT, j JSON)`,
		"CREATE DOMAIN conditioned_json AS JSON", `CREATE DOMAIN conditioned_mood AS "Conditioned Mood"`, "CREATE DOMAIN conditioned_number AS NUMERIC(10,2) CHECK (VALUE > 0)"}
	sought := slices.Concat(conditioned, postgresAlone)
	eachServer(t, func(t *testing.T, url string) {
		testConditions(t, openDB(t, url), sought, types...)
	})
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		db := openDB(t, ownDatabase(t, url, "conditions_db"))
		enginetest.ExecCommitted(t, db, "CREATE EXTENSION citext", "CREATE EXTENSION hstore", "CREATE EXTENSION ltree")
		testConditions(t, db, slices.Concat(sought, extended), types...)
		r, err := db.Relation(t.Context(), "public", "conditioned")
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range r.GetColumns() {
			if c.GetEqualSchema() != "" {
				t.Errorf("the = of %s is written as one of %s", c.GetName(), c.GetEqualSchema())
			}
		}
	})
}

func TestCockroachConditions(t *testing.T) {
	for name, raw := range cockroachServers(t) {
		t.Run(name, func(t *testing.T) { testConditions(t, cockroachDB(t, raw), conditioned, moods) })
	}
}
