package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCompareRoutines(t *testing.T) { eachServer(t, testCompareRoutines) }

func testCompareRoutines(t *testing.T, _, url string) {
	var drop []string
	for _, view := range []string{"bound_view", "a_view", "old_view"} {
		drop = append(drop, "DROP VIEW IF EXISTS {schema}."+view)
	}
	drop = append(drop, "DROP FUNCTION IF EXISTS {schema}.rows_of", "DROP FUNCTION IF EXISTS {schema}.bound")
	for _, table := range []string{"made", "t"} {
		drop = append(drop, "DROP TABLE IF EXISTS {schema}."+table)
	}
	for _, function := range []string{"even", "odd", "twice", "gone", "either", "some_rows", "quoted"} {
		drop = append(drop, "DROP FUNCTION IF EXISTS {schema}."+function, "DROP PROCEDURE IF EXISTS {schema}."+function)
	}
	enginetest.CompareRoutines(t, enginetest.ComparingRoutines{
		DB:           openAs(t, url, "dbselect"),
		SourceSchema: "dbselect_cmpr_a",
		TargetSchema: "dbselect_cmpr_b",
		Drop:         append(drop, "DROP PROCEDURE IF EXISTS {schema}.add_one", "DROP PROCEDURE IF EXISTS {schema}.same", "DROP SCHEMA IF EXISTS {schema}"),
		Setup: []string{
			"CREATE SCHEMA {schema}",
			"CREATE TABLE {schema}.t (id int PRIMARY KEY, n int)",
			"CREATE PROCEDURE {schema}.same @a int = 1 AS\n-- as it was; and stays\nSELECT count(*) + @a FROM {schema}.t",
		},
		SourceOnly: []string{
			"CREATE FUNCTION {schema}.even(@n int) RETURNS bit AS BEGIN RETURN CASE WHEN @n = 0 THEN 1 ELSE {schema}.odd(@n - 1) END END",
			"CREATE FUNCTION {schema}.odd(@n int) RETURNS bit AS BEGIN RETURN CASE WHEN @n = 0 THEN 0 ELSE {schema}.even(@n - 1) END END",
			"CREATE FUNCTION {schema}.twice(@a int) RETURNS bigint AS BEGIN RETURN @a * 2 END",
			"CREATE TABLE {schema}.made (id int PRIMARY KEY, n int DEFAULT ({schema}.twice(1)), CONSTRAINT made_n CHECK ({schema}.twice(n) > 0))",
			"CREATE VIEW {schema}.a_view AS SELECT id, {schema}.even(id) AS even FROM {schema}.made",
			"CREATE FUNCTION {schema}.rows_of(@id int) RETURNS TABLE AS RETURN SELECT id, even FROM {schema}.a_view WHERE id = @id",
			"CREATE FUNCTION {schema}.bound() RETURNS int WITH SCHEMABINDING AS BEGIN RETURN (SELECT count(*) FROM {schema}.made) END",
			"CREATE VIEW {schema}.bound_view AS SELECT r.even, {schema}.bound() AS n FROM {schema}.rows_of(4) r",
			"CREATE PROCEDURE {schema}.add_one @id int AS INSERT INTO {schema}.made (id) VALUES (@id)",
			"CREATE FUNCTION {schema}.either() RETURNS int AS BEGIN RETURN 1 END",
			"CREATE FUNCTION {schema}.some_rows() RETURNS TABLE AS RETURN SELECT 1 AS n",
			"CREATE PROCEDURE {schema}.quoted AS SELECT 2 AS n",
		},
		TargetOnly: []string{
			"CREATE FUNCTION {schema}.twice(@a int) RETURNS int AS BEGIN RETURN @a + @a END",
			"GRANT EXECUTE ON {schema}.twice TO public",
			"CREATE FUNCTION {schema}.gone(@a int) RETURNS int WITH SCHEMABINDING AS BEGIN RETURN @a END",
			"CREATE VIEW {schema}.old_view WITH SCHEMABINDING AS SELECT {schema}.gone(n) AS n FROM {schema}.t",
			"CREATE PROCEDURE {schema}.either AS SELECT 1",
			"CREATE FUNCTION {schema}.some_rows() RETURNS @t TABLE (n int) AS BEGIN INSERT INTO @t VALUES (1) RETURN END",
			"SET QUOTED_IDENTIFIER OFF",
			"CREATE PROCEDURE {schema}.quoted AS SELECT 1 AS n",
			"SET QUOTED_IDENTIFIER ON",
		},
		Want: []string{
			"routine:even add", "routine:odd add", "routine:twice change", "table:made add", "view:a_view add", "routine:rows_of add",
			"routine:bound add", "view:bound_view add", "routine:add_one add", "routine:quoted change",
			"routine:gone drop", "view:old_view drop", "routine:either change by hand", "routine:some_rows change by hand",
		},
		Keeps: "SELECT o.name, p.permission_name, m.uses_quoted_identifier FROM sys.objects o JOIN sys.sql_modules m ON m.object_id = o.object_id LEFT JOIN sys.database_permissions p ON p.major_id = o.object_id WHERE o.schema_id = SCHEMA_ID('{schema}') AND o.name IN ('twice', 'quoted') ORDER BY 1",
		Calls: []string{"EXEC {schema}.add_one 4", "SELECT 1 / even FROM {schema}.bound_view WHERE n = 1"},
	})
}
