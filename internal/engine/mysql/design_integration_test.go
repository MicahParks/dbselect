package mysql

import (
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestDesign designs in a database of its own, as root, who makes it.
func TestDesign(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			enginetest.DesignSuite(t, enginetest.Designing{
				DB:      enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect")),
				Schema:  "dbselect_dsn",
				Integer: "int",
				Drop:    []string{"DROP DATABASE IF EXISTS dbselect_dsn"},
				Setup: []string{
					"CREATE DATABASE dbselect_dsn",
					"CREATE TABLE dbselect_dsn.dsn_live (id int PRIMARY KEY, note varchar(40))",
					"CREATE TABLE dbselect_dsn.dsn_gone (id int PRIMARY KEY)",
					"CREATE TABLE dbselect_dsn.dsn_refs (id int PRIMARY KEY, gone_id int, CONSTRAINT dsn_refs_gone_fk FOREIGN KEY (gone_id) REFERENCES dbselect_dsn.dsn_gone (id))",
				},
				AddColumn: "ALTER TABLE dbselect_dsn.dsn_b ADD COLUMN extra int",
			})
		})
	}
}
