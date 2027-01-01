package postgres

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestMigrationClient runs a migration's files in psql, whatever their text holds.
func TestMigrationClient(t *testing.T) { eachServer(t, testMigrationClient) }

func testMigrationClient(t *testing.T, url string) {
	if serverOf(url).pooler {
		t.Skip("a pooler's container has no psql")
	}
	// The client takes the file for another character set than its own.
	psql := enginetest.Within(t, url, []string{"PGCLIENTENCODING=LATIN1", "PGTZ=America/New_York"}, `psql -X -q -v ON_ERROR_STOP=1 -U "$username" -d "$database" -f "$file"`)
	db := testDB(t, url).wrap()
	m := enginetest.Migrating{
		DB: db, Driver: Driver{}, Schema: "dbselect_client", Client: psql,
		Drop:  []string{"DROP SCHEMA IF EXISTS {schema} CASCADE"},
		Setup: []string{"CREATE SCHEMA {schema}"},
		Pairs: map[string]enginetest.Pair{
			"lines a client misreads": {
				Old: []string{`CREATE TABLE {schema}.t (id integer, a integer[], "USER" integer)`},
				New: []string{
					`CREATE TABLE {schema}.t (id integer, a integer[], "USER" integer, "\q" text DEFAULT '` + enginetest.Commented() + `')`,
					"COMMENT ON TABLE {schema}.t IS '" + enginetest.Commented() + "'",
					"CREATE FUNCTION {schema}.f() RETURNS text LANGUAGE sql AS $hostile$" + enginetest.Program() + "SELECT '" + enginetest.Commented() + "'$hostile$",
					`CREATE VIEW {schema}.v AS SELECT a[1:"USER"] AS slice, 'x'::"char" AS one, ` + enginetest.Named("id", "go", "delimiter") + " FROM {schema}.t",
				},
			},
		},
	}
	enginetest.MigrationSuite(t, m)

	t.Run("refused half way", enginetest.Refusal{
		Migrating: m, Whole: true, Says: "could not create unique index",
		Old: []string{
			"CREATE TABLE {schema}.t (id integer, a integer)", "INSERT INTO {schema}.t VALUES (1, 1), (2, 1)",
			"CREATE TABLE {schema}.gone (id integer)",
		},
		New: []string{"CREATE TABLE {schema}.t (id integer, a integer UNIQUE, b integer)"},
	}.Refuse)

	t.Run("a time read in no one's zone", enginetest.Asked{
		Migrating: m,
		Old:       []string{"CREATE TABLE {schema}.t (at timestamp)", "INSERT INTO {schema}.t VALUES ('2026-06-01 12:00')"},
		New:       []string{"CREATE TABLE {schema}.t (at timestamptz)"},
		Query:     "SELECT extract(epoch FROM at)::bigint::text FROM {schema}.t", Up: "1780315200", Down: "1780315200",
	}.Ask)
}
