package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestDesign(t *testing.T) { eachServer(t, testDesign) }

func testDesign(t *testing.T, _, url string) {
	enginetest.DesignSuite(t, enginetest.Designing{
		DB:      openAs(t, url, "dbselect"),
		Schema:  "dbselect_dsn",
		Integer: "int",
		Drop: []string{
			"ALTER TABLE dbselect_dsn.dsn_a DROP CONSTRAINT IF EXISTS dsn_a_b_fk, dsn_a_live_fk",
			"DROP TABLE IF EXISTS dbselect_dsn.dsn_b, dbselect_dsn.dsn_renamed, dbselect_dsn.dsn_live, dbselect_dsn.dsn_refs, dbselect_dsn.dsn_gone, dbselect_dsn.dsn_a",
			"DROP SCHEMA IF EXISTS dbselect_dsn",
		},
		Setup: []string{
			"CREATE SCHEMA dbselect_dsn",
			"CREATE TABLE dbselect_dsn.dsn_live (id int PRIMARY KEY, note varchar(40))",
			"CREATE TABLE dbselect_dsn.dsn_gone (id int PRIMARY KEY)",
			"CREATE TABLE dbselect_dsn.dsn_refs (id int PRIMARY KEY, gone_id int CONSTRAINT dsn_refs_gone_fk REFERENCES dbselect_dsn.dsn_gone (id))",
		},
		AddColumn: "ALTER TABLE dbselect_dsn.dsn_b ADD extra int",
	})
}
