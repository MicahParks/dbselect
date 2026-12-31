package postgres

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestDesign(t *testing.T) { eachServer(t, testDesign) }

func testDesign(t *testing.T, url string) {
	enginetest.DesignSuite(t, enginetest.Designing{
		DB:      testDB(t, url).wrap(),
		Schema:  "dbselect_dsn",
		Integer: "integer",
		Drop:    []string{"DROP SCHEMA IF EXISTS dbselect_dsn CASCADE"},
		Setup: []string{
			"CREATE SCHEMA dbselect_dsn",
			"CREATE TABLE dbselect_dsn.dsn_live (id integer PRIMARY KEY, note text)",
			"CREATE TABLE dbselect_dsn.dsn_gone (id integer PRIMARY KEY)",
			"CREATE TABLE dbselect_dsn.dsn_refs (id integer PRIMARY KEY, gone_id integer CONSTRAINT dsn_refs_gone_fk REFERENCES dbselect_dsn.dsn_gone (id))",
		},
		AddColumn: "ALTER TABLE dbselect_dsn.dsn_b ADD COLUMN extra integer",
	})
}
