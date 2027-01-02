package mysql

import (
	"os"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestMigrationClient runs a migration's files in the servers' own clients, whatever their text holds.
func TestMigrationClient(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			raw = enginetest.As(t, raw, "root", "dbselect")
			db := enginetest.OpenURL(t, Driver{}, raw)
			// The client takes the file for another character set than its own.
			client := enginetest.Within(t, raw, nil, `MYSQL_PWD=$password $(command -v mariadb || echo mysql) --comments --default-character-set=latin1 -u "$username" mysql < "$file"`)
			text := strings.ReplaceAll(enginetest.Commented(), `\`, `\\`)
			m := enginetest.Migrating{
				DB: db, Driver: Driver{}, Schema: "dbselect_client", Client: client,
				Drop: []string{"DROP DATABASE IF EXISTS {schema}"}, Setup: []string{"CREATE DATABASE {schema}"},
				Pairs: map[string]enginetest.Pair{
					"lines a client misreads": {
						Old: []string{"CREATE TABLE {schema}.t (id integer)"},
						New: []string{
							"CREATE TABLE {schema}.t (id integer, `\\q` varchar(4000) DEFAULT '" + text + "' COMMENT '" + text + "') COMMENT '" + text + "'",
							"CREATE VIEW {schema}.v AS SELECT " + enginetest.Named("id", "go", "delimiter") + " FROM {schema}.t",
							"CREATE PROCEDURE {schema}.p() BEGIN\n" + enginetest.Program() + "SELECT '" + text + "'; SELECT " + enginetest.Named("id", "go") + " FROM t; END",
							"CREATE TRIGGER {schema}.g BEFORE INSERT ON {schema}.t FOR EACH ROW BEGIN\n" + enginetest.Program() + "SET NEW.id = 1; END",
						},
					},
				},
			}
			enginetest.MigrationSuite(t, m)
			t.Run("refused half way", enginetest.Refusal{
				Migrating: m, Says: "Duplicate entry",
				Old: []string{
					"CREATE TABLE {schema}.t (id integer, a integer)", "INSERT INTO {schema}.t VALUES (1, 1), (2, 1)",
					"CREATE TABLE {schema}.gone (id integer)",
				},
				New: []string{"CREATE TABLE {schema}.t (id integer, a integer UNIQUE, b integer)"},
			}.Refuse)
			t.Run("a trigger that is refused", enginetest.Refusal{
				Migrating: m, Whole: true, Says: "ERROR",
				Old: []string{
					"CREATE TABLE {schema}.t (id integer, a integer)",
					"CREATE TRIGGER {schema}.g BEFORE INSERT ON {schema}.t FOR EACH ROW SET NEW.a = 1",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id integer, a integer)",
					// The file's session does not read a space before the parenthesis so.
					"SET SESSION sql_mode = 'IGNORE_SPACE'",
					"CREATE TRIGGER {schema}.g BEFORE INSERT ON {schema}.t FOR EACH ROW SET NEW.a = (SELECT COUNT (*) FROM information_schema.SCHEMATA)",
				},
			}.Refuse)
			t.Run("a name that is the client's command", enginetest.Asked{
				Migrating: m,
				Old:       []string{"CREATE TABLE {schema}.t (id integer)"},
				New: []string{
					"CREATE TABLE {schema}.t (id integer)",
					"CREATE FUNCTION {schema}.f() RETURNS integer DETERMINISTIC BEGIN DECLARE\ndelimiter\ninteger DEFAULT 2; RETURN\ndelimiter\n; END",
				},
				Query: "SELECT {schema}.f()", Up: "2",
			}.Ask)
		})
	}
}
