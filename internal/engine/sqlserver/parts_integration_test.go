package sqlserver

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCompareParts compares what a view has beside its query, the indexes that ALTER VIEW drops among them.
func TestCompareParts(t *testing.T) { eachServer(t, testCompareParts) }

func testCompareParts(t *testing.T, _, url string) {
	db := openAs(t, url, "dbselect")
	enginetest.ClausesSuite(t, comparing(db), enginetest.Clauses{
		Source: []string{
			"CREATE TABLE {schema}.alike (id int NOT NULL, a int, b int)",
			"CREATE VIEW {schema}.alike_v WITH SCHEMABINDING AS SELECT id, a, b FROM {schema}.alike",
			"CREATE UNIQUE CLUSTERED INDEX z_first ON {schema}.alike_v (id DESC)",
			"CREATE INDEX a_second ON {schema}.alike_v (a) INCLUDE (id)",
			"CREATE INDEX b_third ON {schema}.alike_v (b)",
			"CREATE TRIGGER {schema}.alike_t ON {schema}.alike_v INSTEAD OF DELETE AS SELECT 1",
			"CREATE VIEW {schema}.made_v WITH SCHEMABINDING AS SELECT id FROM {schema}.alike",
			"CREATE UNIQUE CLUSTERED INDEX made_i ON {schema}.made_v (id)",
			"CREATE TRIGGER {schema}.made_t ON {schema}.made_v INSTEAD OF DELETE AS SELECT 1",
			temporal("kept", "b int DEFAULT 1"),
			temporal("made", ""),
		},
		Target: []string{
			"CREATE TABLE {schema}.alike (id int NOT NULL, a int)",
			"CREATE VIEW {schema}.alike_v WITH SCHEMABINDING AS SELECT id, a FROM {schema}.alike",
			"CREATE UNIQUE CLUSTERED INDEX z_first ON {schema}.alike_v (id DESC)",
			"CREATE INDEX a_second ON {schema}.alike_v (a) INCLUDE (id)",
			temporal("kept", ""),
			temporal("gone", ""),
		},
		Made: []string{"table:alike/column:b", "view:alike_v/query", "view:alike_v/trigger:alike_t", "view:made_v", "view:made_v/trigger:made_t", "table:kept/column:b"},
		Hand: []string{"view:alike_v/index:b_third", "view:made_v/index:made_i", "table:made", "table:made_past", "table:gone", "table:gone_past"},
	})
}

// dropTemporal drops a schema's temporal tables and their histories, which the server refuses while they are versioned.
const dropTemporal = `DECLARE @drop NVARCHAR(MAX)
SELECT @drop = STRING_AGG(CAST(CONCAT('ALTER TABLE ', t, ' SET (SYSTEM_VERSIONING = OFF); DROP TABLE ', t, ', ', h) AS NVARCHAR(MAX)), N';') FROM (
  SELECT CONCAT(QUOTENAME(SCHEMA_NAME(schema_id)), '.', QUOTENAME(name)) AS t, CONCAT(QUOTENAME(OBJECT_SCHEMA_NAME(history_table_id)), '.', QUOTENAME(OBJECT_NAME(history_table_id))) AS h
  FROM sys.tables WHERE temporal_type = 2 AND schema_id = SCHEMA_ID('{schema}')
) d
EXEC (@drop)`

// temporal makes a table whose old rows name_past keeps.
func temporal(name, column string) string {
	return "CREATE TABLE {schema}." + name + ` (id int CONSTRAINT ` + name + `_pk PRIMARY KEY, a int,
  since datetime2 GENERATED ALWAYS AS ROW START HIDDEN NOT NULL, till datetime2 GENERATED ALWAYS AS ROW END HIDDEN NOT NULL,
  ` + strings.TrimLeft(column+", ", ", ") + `PERIOD FOR SYSTEM_TIME (since, till)) WITH (SYSTEM_VERSIONING = ON (HISTORY_TABLE = {schema}.` + name + "_past))"
}

// TestMigrationParts takes an indexed view and a temporal table there and back by files.
func TestMigrationParts(t *testing.T) { eachServer(t, testMigrationParts) }

func testMigrationParts(t *testing.T, _, url string) {
	view := func(columns, table string) []string {
		return []string{
			"CREATE TABLE {schema}.t (" + table + ")",
			"CREATE VIEW {schema}.v WITH SCHEMABINDING AS SELECT " + columns + " FROM {schema}.t",
			"CREATE UNIQUE CLUSTERED INDEX v_id ON {schema}.v (id)",
			"CREATE INDEX a_n ON {schema}.v (n)",
			"CREATE TRIGGER {schema}.v_t ON {schema}.v INSTEAD OF DELETE AS SELECT 1",
		}
	}
	enginetest.MigrationSuite(t, enginetest.Migrating{
		DB: openAs(t, url, "dbselect"), Driver: Driver{}, Schema: "dbselect_mig",
		Drop:  migrationDrop,
		Setup: []string{"CREATE SCHEMA {schema}"},
		Alike: alike,
		Pairs: map[string]enginetest.Pair{
			"a temporal table": {Old: []string{temporal("t", "")}, New: []string{temporal("t", "b int CONSTRAINT t_b DEFAULT 1")}},
			"an indexed view":  {Old: view("id, n", "id int NOT NULL, n int"), New: view("id, n, m", "id int NOT NULL, n int, m int")},
		},
	})
}
