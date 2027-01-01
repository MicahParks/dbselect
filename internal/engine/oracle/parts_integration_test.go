package oracle

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCompareParts compares what a view has beside its query, the triggers that CREATE OR REPLACE VIEW drops among them.
func TestCompareParts(t *testing.T) { eachServer(t, testCompareParts) }

func testCompareParts(t *testing.T, s server) {
	db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys"))
	enginetest.ClausesSuite(t, comparing(db), enginetest.Clauses{
		Source: []string{
			"CREATE TABLE {schema}.t (id NUMBER(5), a NUMBER(5))",
			"CREATE VIEW {schema}.v AS SELECT id, a FROM {schema}.t",
			"COMMENT ON COLUMN {schema}.v.a IS 'its a'",
			"CREATE TRIGGER {schema}.v_kept INSTEAD OF INSERT ON {schema}.v BEGIN NULL; END;",
			"CREATE TRIGGER {schema}.v_off INSTEAD OF DELETE ON {schema}.v BEGIN NULL; END;",
			"ALTER TRIGGER {schema}.v_off DISABLE",
			"CREATE TRIGGER {schema}.v_new INSTEAD OF UPDATE ON {schema}.v BEGIN NULL; END;",
			"CREATE VIEW {schema}.w AS SELECT id FROM {schema}.t",
			"COMMENT ON COLUMN {schema}.w.id IS 'its id'",
			"CREATE TRIGGER {schema}.w_t INSTEAD OF INSERT ON {schema}.w BEGIN NULL; END;",
		},
		Target: []string{
			"CREATE TABLE {schema}.t (id NUMBER(5), a NUMBER(5))",
			"CREATE VIEW {schema}.v AS SELECT id FROM {schema}.t",
			"CREATE TRIGGER {schema}.v_kept INSTEAD OF INSERT ON {schema}.v BEGIN NULL; END;",
			"CREATE TRIGGER {schema}.v_off INSTEAD OF DELETE ON {schema}.v BEGIN NULL; END;",
			"ALTER TRIGGER {schema}.v_off DISABLE",
			"CREATE TRIGGER {schema}.v_gone INSTEAD OF UPDATE ON {schema}.v BEGIN NULL; END;",
		},
		Made: []string{"view:V/query", "view:V/comment:A", "view:V/trigger:V_NEW", "view:V/trigger:V_GONE", "view:W", "view:W/comment:ID", "view:W/trigger:W_T"},
	})
}

// TestMigrationParts takes a view with a trigger there and back by files.
func TestMigrationParts(t *testing.T) { eachServer(t, testMigrationParts) }

func testMigrationParts(t *testing.T, s server) {
	view := func(columns string) []string {
		return []string{
			"CREATE TABLE {schema}.t (id NUMBER(5), a NUMBER(5))",
			"CREATE VIEW {schema}.v AS SELECT " + columns + " FROM {schema}.t",
			"CREATE TRIGGER {schema}.v_t INSTEAD OF INSERT ON {schema}.v BEGIN NULL; END;",
			"ALTER TRIGGER {schema}.v_t DISABLE",
		}
	}
	enginetest.MigrationSuite(t, enginetest.Migrating{
		DB: enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys")), Driver: Driver{}, Schema: "DBSELECT_MIG", Alike: alike,
		Drop:  []string{"DROP USER {schema} CASCADE"},
		Setup: []string{"CREATE USER {schema} IDENTIFIED BY dbselect QUOTA UNLIMITED ON USERS"},
		Pairs: map[string]enginetest.Pair{"a view with a trigger": {Old: view("id"), New: view("id, a")}},
	})
}
