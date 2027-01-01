package sqlserver

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestMigrationClient runs a migration's files in sqlcmd, whatever their text holds.
func TestMigrationClient(t *testing.T) { eachOwned(t, testMigrationClient) }

func testMigrationClient(t *testing.T, _, url string) {
	const login = `PATH=$PATH:/opt/mssql-tools18/bin; sqlcmd -C -S localhost -U "$username" -P "$password" -d "$database" `
	m := enginetest.Migrating{
		DB: openAs(t, url, "dbselect"), Driver: Driver{}, Schema: "dbselect_client", Alike: alike,
		Client: enginetest.Within(t, url, nil, login+`-b -x -f 65001 -i "$file"`),
		Drop: []string{
			"DROP VIEW IF EXISTS {schema}.v", "DROP PROCEDURE IF EXISTS {schema}.p",
			"DROP TABLE IF EXISTS {schema}.t", "DROP TABLE IF EXISTS {schema}.gone", "DROP SCHEMA IF EXISTS {schema}",
		},
		Setup: []string{"CREATE SCHEMA {schema}"},
	}
	m.Pairs = map[string]enginetest.Pair{
		"lines a client misreads": {
			Old: []string{"CREATE TABLE {schema}.t (id integer)"},
			New: []string{
				"CREATE TABLE {schema}.t (id integer, [$(PATH)] nvarchar(max) DEFAULT N'" + enginetest.Commented() + "')",
				"EXEC sys.sp_addextendedproperty N'MS_Description', N'" + enginetest.Commented() + "', N'SCHEMA', N'{schema}', N'TABLE', N't'",
				"CREATE VIEW {schema}.v AS SELECT " + enginetest.Named("id", "delimiter") + " FROM {schema}.t",
				"CREATE PROCEDURE {schema}.p AS\n" + enginetest.Program() + "SELECT N'" + enginetest.Commented() + "' AS works",
			},
			// The server makes up the name of a default.
			Loses: []string{"default_name"},
		},
	}
	enginetest.MigrationSuite(t, m)

	refused := enginetest.Refusal{
		Migrating: m, Whole: true, Says: "duplicate key",
		Old: []string{
			"CREATE TABLE {schema}.t (id integer, a integer)", "INSERT INTO {schema}.t VALUES (1, 1), (2, 1)",
			"CREATE TABLE {schema}.gone (id integer)",
		},
		New: []string{"CREATE TABLE {schema}.t (id integer, a integer CONSTRAINT one UNIQUE, b integer)"},
	}
	t.Run("refused half way", refused.Refuse)
	uncompiled := refused
	uncompiled.New = []string{"CREATE TABLE {schema}.t (id integer, b integer)", "CREATE PROCEDURE {schema}.p AS SELECT 'é' AS works"}
	uncompiled.Says = "Incorrect syntax near"
	uncompiled.Break = func(up string) string { return strings.Replace(up, "AS works", "AS works )", 1) }
	t.Run("a batch that does not compile", uncompiled.Refuse)
	// With no -b the client goes on, and ends as if the file had run.
	uncompiled.Client = enginetest.Within(t, url, nil, login+`-x -f 65001 -i "$file"; exit 3`)
	t.Run("a batch that does not compile, gone on after", uncompiled.Refuse)
	misread := uncompiled
	misread.Client, misread.Break = enginetest.Within(t, url, nil, login+`-b -x -f 1252 -i "$file"`), nil
	misread.Says = "run sqlcmd with -f 65001"
	t.Run("read in another character set", misread.Refuse)
}
