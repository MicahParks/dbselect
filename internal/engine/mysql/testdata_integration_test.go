package mysql

import (
	"os"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestFill fills a database of its own, as root, who makes it.
func TestFill(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			f := enginetest.Filling{
				DB:     enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect")),
				Schema: "dbselect_fill",
				Drop:   []string{"DROP DATABASE IF EXISTS {schema}"},
				Setup:  []string{"CREATE DATABASE {schema} CHARACTER SET utf8mb4"},
				Words: map[string]string{
					"identity": "int AUTO_INCREMENT", "int": "int", "varchar": "varchar", "number": "decimal", "moment": "datetime", "wide": "varchar(100)",
				},
				Trigger: []string{"CREATE TRIGGER {schema}.fill_noted AFTER INSERT ON {schema}.fill_tags FOR EACH ROW INSERT INTO {schema}.fill_log VALUES (NEW.name)"},
				Unsafe:  "CREATE TABLE {schema}.fill_unsafe (id int PRIMARY KEY) ENGINE=MyISAM",
				Types: []string{
					"id bigint unsigned NOT NULL AUTO_INCREMENT PRIMARY KEY", "tiny tinyint", "utiny tinyint unsigned", "small smallint", "medium mediumint", "big bigint", "scaled decimal(12,4)",
					"single float", "ratio double", "ok tinyint(1)", "bits bit(5)", "note text", "letter char(1)", "short varchar(3)", "code char(2) UNIQUE", "raw varbinary(20)", "fixed binary(4)",
					"blobby blob", "doc json", "on_day date", "at_time time", "made datetime(3)", "stamped timestamp NULL", "touched timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP",
					"year_of year", "mood enum('fine','it''s so so','BAD') NOT NULL", "tags set('a','b','c')", "place point", "shape geometry", "doubled int GENERATED ALWAYS AS (small * 2) STORED",
				},
			}
			if server.want == dbselectv1.Engine_ENGINE_MARIADB {
				f.Setup = append(f.Setup, "CREATE SEQUENCE {schema}.fill_numbers_seq START WITH 500")
				f.Types = append(f.Types, "ip inet6")
				f.Extra = []string{
					"CREATE TABLE {schema}.fill_numbers (id bigint NOT NULL DEFAULT nextval({schema}.fill_numbers_seq) PRIMARY KEY, name varchar(60))",
					"CREATE TABLE {schema}.fill_numbered (id int AUTO_INCREMENT PRIMARY KEY, number_id bigint NOT NULL, CONSTRAINT fill_numbered_number FOREIGN KEY (number_id) REFERENCES {schema}.fill_numbers (id))",
				}
			}
			enginetest.FillSuite(t, f)
		})
	}
}
