package oracle

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestDesign(t *testing.T) {
	t.Parallel()
	eachEnd(t, testDesign)
}

// testDesign designs in a user's schema, as system, who makes the user.
func testDesign(t *testing.T, s server) {
	enginetest.DesignSuite(t, enginetest.Designing{
		DB:      enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys")),
		Schema:  "DBSELECT_DSN",
		Integer: "NUMBER(10)",
		Fold:    strings.ToUpper,
		Drop:    []string{"DROP USER dbselect_dsn CASCADE"},
		Setup: []string{
			"CREATE USER dbselect_dsn IDENTIFIED BY dbselect QUOTA UNLIMITED ON USERS",
			"CREATE TABLE dbselect_dsn.dsn_live (id NUMBER(10) PRIMARY KEY, note VARCHAR2(40))",
			"CREATE TABLE dbselect_dsn.dsn_gone (id NUMBER(10) PRIMARY KEY)",
			"CREATE TABLE dbselect_dsn.dsn_refs (id NUMBER(10) PRIMARY KEY, gone_id NUMBER(10) CONSTRAINT dsn_refs_gone_fk REFERENCES dbselect_dsn.dsn_gone (id))",
		},
		AddColumn: "ALTER TABLE dbselect_dsn.dsn_b ADD (extra NUMBER(10))",
	})
}
