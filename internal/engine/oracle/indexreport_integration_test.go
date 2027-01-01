package oracle

import (
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var reportSchema = []string{
	"CREATE TABLE report_parents (id NUMBER PRIMARY KEY, code NUMBER NOT NULL UNIQUE)",
	"INSERT INTO report_parents SELECT LEVEL, LEVEL FROM dual CONNECT BY LEVEL <= 100",
	"CREATE TABLE report_unseen (id NUMBER PRIMARY KEY)",
	"INSERT INTO report_unseen SELECT id FROM report_parents",
	`CREATE TABLE report_t (id NUMBER, a NUMBER, b NUMBER, c NUMBER, d VARCHAR2(50), e VARCHAR2(50), f NUMBER, g NUMBER, k NUMBER,
	  parent_id NUMBER CONSTRAINT report_t_unindexed REFERENCES report_parents, reverse_id NUMBER CONSTRAINT report_t_reverse REFERENCES report_parents,
	  bitmap_id NUMBER CONSTRAINT report_t_bitmap REFERENCES report_parents, kept_id NUMBER CONSTRAINT report_t_kept REFERENCES report_parents,
	  unseen_id NUMBER CONSTRAINT report_t_unseen REFERENCES report_unseen)`,
	"INSERT INTO report_t SELECT id, id, id, id, id, id, id, id, id, id, id, id, id, id FROM report_parents",
	"COMMIT",
	// A primary key held by an index that is not unique, and longer than it.
	"CREATE INDEX report_key ON report_t (id, a)",
	"ALTER TABLE report_t ADD CONSTRAINT report_t_pk PRIMARY KEY (id) USING INDEX report_key",
	`CREATE INDEX "report Unused" ON report_t (d DESC, b) COMPRESS 1`,
	"CREATE INDEX report_unused_lower ON report_t (LOWER(d))",
	"CREATE UNIQUE INDEX report_unique ON report_t (g, a)",
	"CREATE INDEX report_kept ON report_t (kept_id)",
	"CREATE INDEX report_reverse ON report_t (reverse_id) REVERSE",
	"CREATE BITMAP INDEX report_bitmap ON report_t (bitmap_id)",
	// Oracle refuses a second index on the same columns unless one is hidden from the optimizer.
	"CREATE INDEX report_read_f ON report_t (f)", "CREATE INDEX report_twin_f ON report_t (f) REVERSE INVISIBLE", "CREATE BITMAP INDEX report_twin_g ON report_t (f) INVISIBLE",
	"CREATE INDEX report_start_e ON report_t (e)", "CREATE INDEX report_start_e_g ON report_t (e, g)",
	"CREATE INDEX report_near_direction ON report_t (e DESC)", "CREATE INDEX report_near_expression ON report_t (UPPER(e), g)",
	"CREATE INDEX report_hidden_c ON report_t (c, b) INVISIBLE", "CREATE INDEX report_start_c ON report_t (c)",
	"CREATE INDEX report_unusable ON report_t (k)", "ALTER INDEX report_unusable UNUSABLE",
	`CREATE TABLE report_parted (id NUMBER, a NUMBER, b NUMBER) PARTITION BY RANGE (id) (PARTITION p1 VALUES LESS THAN (50), PARTITION p2 VALUES LESS THAN (MAXVALUE))`,
	"INSERT INTO report_parted SELECT id, id, id FROM report_parents",
	"COMMIT",
	"CREATE INDEX report_near_local ON report_parted (a) LOCAL", "CREATE INDEX report_near_global ON report_parted (a, b)",
	"CREATE INDEX report_unused_local ON report_parted (b) LOCAL",
	"GRANT SELECT ON report_parents TO dbselect_plain", "GRANT SELECT ON report_t TO dbselect_plain", "GRANT SELECT ON report_parted TO dbselect_plain",
}

func TestIndexReport(t *testing.T) {
	eachEnd(t, func(t *testing.T, s server) {
		found := []string{
			"+invalid REPORT_UNUSABLE",
			"+foreign_key REPORT_T_PARENT_ID_IDX",
			"+foreign_key REPORT_T_UNSEEN_ID_IDX",
		}
		db, plain := open(t, s), openAs(t, s, "dbselect_plain", "")
		enginetest.IndexReport(t, enginetest.Reported{
			DB:      db,
			Schemas: []string{"DBSELECT"},
			Table:   "REPORT_",
			Make:    reportSchema,
			Drop:    []string{"DROP TABLE report_t PURGE", "DROP TABLE report_parted PURGE", "DROP TABLE report_parents PURGE", "DROP TABLE report_unseen PURGE"},
			// The server writes its counters down every 15 minutes, so what they say of these is not read here.
			Used: []string{"report_near_", "report_start_", "report_read_", "report_reverse", "report_bitmap"},
			Want: append([]string{
				"+unused report Unused", "+unused REPORT_UNUSED_LOWER", "+unused REPORT_UNUSED_LOCAL",
				"+unused REPORT_TWIN_F", "+unused REPORT_TWIN_G", "+unused REPORT_HIDDEN_C",
				"+redundant REPORT_START_E for REPORT_START_E_G",
			}, found...),
			Plain: plain,
			// Another login's index is defined for no login without the role, so it has no DROP.
			PlainWant: append([]string{"redundant REPORT_START_E for REPORT_START_E_G"}, found...),
			Grant:     `GRANT SELECT_CATALOG_ROLE TO "DBSELECT_PLAIN";`,
			Lock:      []string{"LOCK TABLE report_t IN EXCLUSIVE MODE"},
			Change:    []string{"ALTER SESSION SET DDL_LOCK_TIMEOUT = 0", "ALTER TABLE report_t MODIFY (b DEFAULT 1)"},
		})
		// A key whose parent the login may not see is told of all the same, and keeps the last index that serves it.
		for of, d := range map[string]engine.DB{"REPORT_UNSEEN": db, "": plain} {
			keys := enginetest.Facts(t, d, []string{"DBSELECT"}).Keys
			i := slices.IndexFunc(keys, func(k engine.KeyFact) bool { return k.Name == "REPORT_T_UNSEEN" })
			if i < 0 || keys[i].RefSchema != "DBSELECT" || keys[i].RefTable != of {
				t.Errorf("the key to a table that only its owner sees is number %d of %v, want its parent %q", i, keys, of)
			}
		}
	})
}

func TestSlowQueries(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		enginetest.SlowQueries(t, enginetest.Slow{
			DB:     open(t, s),
			Query:  "SELECT COUNT(*) AS slow_marker FROM all_tables",
			Marker: "slow_marker",
			Plain:  openAs(t, s, "dbselect_plain", ""),
			Grant:  `GRANT SELECT_CATALOG_ROLE TO "DBSELECT_PLAIN";`,
		})
	})
}
