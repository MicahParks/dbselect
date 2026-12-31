package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestFill(t *testing.T) { eachServer(t, testFill) }

func testFill(t *testing.T, _, url string) {
	drop := []string{"ALTER TABLE {schema}.fill_teams DROP CONSTRAINT fill_teams_lead"}
	for _, name := range []string{
		"log", "numbered", "numbers", "types", "b", "a", "grants", "projects", "users", "tenants", "members", "teams", "staff", "profiles", "item_tags", "tags", "items", "orders", "products", "customers",
	} {
		drop = append(drop, "DROP TABLE IF EXISTS {schema}.fill_"+name)
	}
	enginetest.FillSuite(t, enginetest.Filling{
		DB:     openAs(t, url, "dbselect"),
		Schema: "dbselect_fill",
		Drop:   append(drop, "DROP SEQUENCE IF EXISTS {schema}.fill_numbers_seq", "DROP TYPE IF EXISTS {schema}.fill_amount", "DROP SCHEMA IF EXISTS {schema}"),
		Setup: []string{
			"CREATE SCHEMA {schema}", "CREATE SEQUENCE {schema}.fill_numbers_seq AS bigint START WITH 500", "CREATE TYPE {schema}.fill_amount FROM decimal(6,2)",
		},
		Words: map[string]string{
			"identity": "int IDENTITY", "int": "int", "varchar": "nvarchar", "number": "decimal", "moment": "datetime2", "wide": "varchar(200)",
		},
		Types: []string{
			"id bigint IDENTITY PRIMARY KEY", "tiny tinyint", "small smallint", "big bigint", "scaled decimal(12,4)", "cash money", "coins smallmoney", "single real", "ratio float", "ok bit",
			"note nvarchar(max)", "plain varchar(40)", "letter char(1)", "code nchar(2)", "raw varbinary(20)", "fixed binary(4)", "blobby varbinary(max)", "guid uniqueidentifier UNIQUE",
			"on_day date", "at_time time(3)", "made datetime", "minute smalldatetime", "made2 datetime2(3)", "made_tz datetimeoffset", "x xml", "node hierarchyid", "place geography", "shape geometry",
			"once_only nvarchar(30) UNIQUE", "amount {schema}.fill_amount", "doubled AS (small * 2)", "stamp rowversion",
		},
		Extra: []string{
			"CREATE TABLE {schema}.fill_numbers (id bigint NOT NULL CONSTRAINT fill_numbers_next DEFAULT NEXT VALUE FOR {schema}.fill_numbers_seq PRIMARY KEY, name nvarchar(60))",
			"CREATE TABLE {schema}.fill_numbered (id int IDENTITY PRIMARY KEY, number_id bigint NOT NULL REFERENCES {schema}.fill_numbers (id))",
		},
		Trigger: []string{"CREATE TRIGGER {schema}.fill_noted ON {schema}.fill_tags AFTER INSERT AS INSERT INTO {schema}.fill_log SELECT name FROM inserted"},
	})
}
