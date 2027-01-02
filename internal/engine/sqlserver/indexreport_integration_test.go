package sqlserver

import (
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var reportSchema = []string{
	"CREATE SCHEMA report",
	"CREATE TABLE report.parents (id INT PRIMARY KEY, code INT NOT NULL)",
	"CREATE UNIQUE INDEX parents_code ON report.parents (code)",
	"INSERT INTO report.parents SELECT n, n FROM (SELECT ROW_NUMBER() OVER (ORDER BY (SELECT 1)) AS n FROM sys.all_columns) x WHERE n <= 2000",
	`CREATE TABLE report.t (id INT NOT NULL PRIMARY KEY NONCLUSTERED, a INT, b INT, c INT CONSTRAINT t_c UNIQUE, d VARCHAR(50), e VARCHAR(50), f INT, g INT, wide VARCHAR(200),
	  parent_id INT CONSTRAINT t_unindexed REFERENCES report.parents, parent_code INT CONSTRAINT t_partial REFERENCES report.parents (code),
	  kept_id INT CONSTRAINT t_kept REFERENCES report.parents)`,
	"INSERT INTO report.t SELECT id, id, id, id, code, code, id, id, REPLICATE('x', 200), id, id, id FROM report.parents",
	"CREATE TABLE report.scanned (id INT PRIMARY KEY, a INT, b INT, wide CHAR(400))",
	"INSERT INTO report.scanned SELECT id, id, id, 'x' FROM report.parents",
	"CREATE CLUSTERED INDEX t_rows ON report.t (a)",
	"CREATE INDEX [unused ]]d] ON report.t (d DESC) INCLUDE (g, b) WHERE (f > 5) WITH (FILLFACTOR = 70, PAD_INDEX = ON, DATA_COMPRESSION = PAGE)",
	"EXEC sys.sp_addextendedproperty @name = N'MS_Description', @value = N'it''s one', @level0type = N'SCHEMA', @level0name = N'report', @level1type = N'TABLE', @level1name = N't', @level2type = N'INDEX', @level2name = N'unused ]d'",
	"CREATE NONCLUSTERED COLUMNSTORE INDEX unused_columns ON report.t (a, b)",
	"CREATE UNIQUE INDEX unique_unread ON report.t (g, a)",
	"CREATE INDEX kept_fk ON report.t (kept_id)",
	"CREATE INDEX read_f ON report.t (f)", "CREATE INDEX twin_f ON report.t (f)", "CREATE INDEX twin_c ON report.t (c)",
	"CREATE INDEX start_e ON report.t (e)", "CREATE INDEX start_e_g ON report.t (e, g)",
	"CREATE INDEX near_direction ON report.t (e DESC)", "CREATE INDEX near_filter ON report.t (e) WHERE (g > 0)",
	"CREATE INDEX near_include ON report.t (e) INCLUDE (b)", "CREATE INDEX near_rows ON report.t (a)",
	"CREATE INDEX partial_code ON report.t (parent_code) WHERE (f > 5)",
	"CREATE INDEX disabled_b ON report.t (b)", "ALTER INDEX disabled_b ON report.t DISABLE",
	"GRANT VIEW DEFINITION ON SCHEMA::report TO dbselect_plain",
}

func TestIndexReport(t *testing.T) {
	eachAlone(t, func(t *testing.T, _, url string) {
		found := []string{
			"+duplicate twin_f for read_f", "+duplicate twin_c for t_c", "+redundant start_e for near_include",
			"+foreign_key t_parent_id_idx", "+foreign_key t_parent_code_idx", "+invalid disabled_b",
		}
		db, plain := openAs(t, url, "dbselect"), openAs(t, url, "dbselect_plain")
		enginetest.IndexReport(t, enginetest.Reported{
			DB:      db,
			Schemas: []string{"report"},
			Make:    reportSchema,
			Drop:    []string{"DROP TABLE report.t", "DROP TABLE report.scanned", "DROP TABLE report.parents", "DROP SCHEMA report"},
			Read: []string{
				"SELECT COUNT(a) FROM report.t WITH (INDEX (read_f)) WHERE f = 3",
				// A plan the server finds trivial suggests nothing: the subquery makes it look for one.
				"SELECT wide FROM report.scanned WHERE b = 7 AND 1 = (SELECT 1)",
				"SELECT wide FROM report.scanned WHERE b = 7 AND a > 5 AND 1 = (SELECT 1)",
			},
			Used:      []string{"near_", "start_"},
			Want:      append([]string{"+unused unused ]d", "unused unused_columns", "+missing scanned_b_a_idx"}, found...),
			Plain:     plain,
			PlainWant: found,
			Grant:     "STATE TO [dbselect_plain];",
			Lock:      []string{"BEGIN TRANSACTION", "ALTER TABLE report.t ADD locked INT"},
			Change:    []string{"SET LOCK_TIMEOUT 400", "ALTER TABLE report.t ALTER COLUMN wide VARCHAR(300)", "ALTER TABLE report.t ALTER COLUMN wide VARCHAR(200)"},
		})
		// A key whose parent the login may not see is told of all the same, and keeps the last index that serves it.
		enginetest.ExecCommitted(t, db, "DENY VIEW DEFINITION ON OBJECT::report.parents TO dbselect_plain")
		keys := enginetest.Facts(t, plain, []string{"report"}).Keys
		i := slices.IndexFunc(keys, func(k engine.KeyFact) bool { return k.Name == "t_kept" })
		if i < 0 || keys[i].RefTable != "" {
			t.Errorf("the key to a table the login may not see is number %d of %v, want it without its parent", i, keys)
		}
	})
}

func TestSlowQueries(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		enginetest.SlowQueries(t, enginetest.Slow{
			DB: openAs(t, url, "dbselect"),
			// No table: one whose statistics another suite moves is compiled again, and its count begins again.
			Query:  "SELECT COUNT(*) AS slow_marker FROM STRING_SPLIT(REPLICATE(CAST('a ' AS VARCHAR(MAX)), 20000), ' ')",
			Marker: "slow_marker",
			Plain:  openAs(t, url, "dbselect_plain"),
			Grant:  "STATE TO [dbselect_plain];",
		})
	})
}
