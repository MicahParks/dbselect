package postgres

import (
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const reportSchemaSQL = `
CREATE SCHEMA report;
CREATE TABLE report.parents (id INT PRIMARY KEY, code TEXT NOT NULL UNIQUE, a INT NOT NULL, b INT NOT NULL, UNIQUE (a, b));
CREATE TABLE report.t (
  id INT PRIMARY KEY, a INT, b INT, c INT, d TEXT, e TEXT, f INT, g INT, h INT, tags TEXT[], span INT4RANGE,
  parent_id INT CONSTRAINT t_unindexed REFERENCES report.parents,
  parent_code TEXT CONSTRAINT t_partial REFERENCES report.parents (code),
  kept_id INT CONSTRAINT t_kept REFERENCES report.parents,
  CONSTRAINT t_pair FOREIGN KEY (a, b) REFERENCES report.parents (a, b),
  CONSTRAINT t_c UNIQUE (c),
  EXCLUDE USING gist (span WITH &&)
);
INSERT INTO report.parents SELECT n, n::text, n, n FROM generate_series(1, 200) n;
INSERT INTO report.t (id, a, b, c, d, e, f, g, h, parent_id, parent_code, kept_id)
SELECT n, n, n, n, n::text, n::text, n, n, n, n, n::text, n FROM generate_series(1, 200) n;

-- Unused: one plain, one on an expression, one whose name needs quotes, with a comment.
CREATE INDEX unused_d ON report.t (d);
CREATE INDEX unused_lower ON report.t (lower(d)) WITH (fillfactor = 70) WHERE f > 5;
CREATE INDEX "Unused ""Q""" ON report.t (h DESC NULLS LAST) INCLUDE (g);
COMMENT ON INDEX report."Unused ""Q""" IS 'it''s one';
-- Not unused: a unique one, one a query reads, the clustered one, the last of a foreign key.
CREATE UNIQUE INDEX unique_unread ON report.t (g, h);
CREATE INDEX twin_f ON report.t (f);
CREATE INDEX read_f ON report.t (f);
CREATE INDEX clustered_h ON report.t (h, c);
ALTER TABLE report.t CLUSTER ON clustered_h;
CREATE INDEX kept_fk ON report.t (kept_id);
-- A foreign key of two columns, its index in the other order, unread and its last.
CREATE INDEX pair_fk ON report.t (b, a);
-- Duplicate: of a constraint's, and of the read one above.
CREATE INDEX twin_c ON report.t (c);
-- Redundant: the start of a read one. Its near misses are taken as read, so only their likeness could name them.
CREATE INDEX start_e ON report.t (e);
CREATE INDEX start_e_g ON report.t (e, g);
CREATE INDEX near_direction ON report.t (e DESC);
CREATE INDEX near_class ON report.t (e text_pattern_ops);
CREATE INDEX near_collation ON report.t (e COLLATE "C");
CREATE INDEX near_partial ON report.t (e) WHERE g > 0;
CREATE INDEX near_include ON report.t (e) INCLUDE (b);
CREATE INDEX near_hash ON report.t USING hash (e);
CREATE INDEX near_expression ON report.t (upper(e));
-- A foreign key whose one index is partial.
CREATE INDEX partial_code ON report.t (parent_code) WHERE f > 5;

CREATE TABLE report.parted (id INT, a INT, b INT, parent_id INT CONSTRAINT parted_unindexed REFERENCES report.parents) PARTITION BY RANGE (id);
CREATE TABLE report.parted_1 PARTITION OF report.parted FOR VALUES FROM (0) TO (100);
CREATE TABLE report.parted_2 PARTITION OF report.parted FOR VALUES FROM (100) TO (1000);
INSERT INTO report.parted SELECT n, n, n, n FROM generate_series(1, 200) n;
CREATE INDEX parted_read ON report.parted (a);
CREATE INDEX parted_unused ON report.parted (b);
CREATE INDEX parted_only ON ONLY report.parted (a, b);
ANALYZE`

func TestIndexReport(t *testing.T) {
	t.Parallel()
	eachServer(t, testIndexReport)
}

func testIndexReport(t *testing.T, url string) {
	sessionless(t, url)
	db := enginetest.OpenURL(t, Driver{}, url)
	enginetest.IndexReport(t, enginetest.Reported{
		DB:      db,
		Schemas: []string{"report"},
		Drop:    []string{"DROP SCHEMA IF EXISTS report CASCADE"},
		Make:    []string{reportSchemaSQL},
		Read: []string{
			"SET enable_seqscan = off; SELECT count(*) FROM report.t WHERE f = 5",
			"SET enable_seqscan = off; SELECT count(*) FROM report.parted WHERE a = 5",
		},
		Used: []string{"near_", "start_"},
		Want: []string{
			"+unused unused_d", "+unused unused_lower", `+unused Unused "Q"`, "+unused parted_unused",
			"+duplicate twin_f for read_f", "+duplicate twin_c for t_c", "+redundant start_e for near_include",
			"+foreign_key t_parent_id_idx", "+foreign_key t_parent_code_idx", "+foreign_key parted_parent_id_idx",
			"invalid parted_only",
		},
		Lock:   []string{"BEGIN", "LOCK TABLE report.t IN ACCESS EXCLUSIVE MODE"},
		Change: []string{"SET lock_timeout = '400ms'", "ALTER TABLE report.t ALTER COLUMN d SET STATISTICS 10"},
	})
}

// A server that does not load pg_stat_statements has the setting that would, and no statement.
func TestSlowQueries(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		db := enginetest.OpenURL(t, Driver{}, url)
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		slow := enginetest.Slow{DB: db, Off: "pg_stat_statements"}
		if libraries := enginetest.Value(t, console, "SHOW shared_preload_libraries"); strings.Contains(libraries, "pg_stat_statements") {
			enginetest.Run(t, console, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements")
			enginetest.Run(t, console, "DROP ROLE IF EXISTS report_plain")
			enginetest.Run(t, console, "CREATE ROLE report_plain LOGIN PASSWORD 'plain'")
			t.Cleanup(func() { enginetest.Exec(t, db, "DROP ROLE report_plain") })
			slow = enginetest.Slow{
				DB: db, Query: "SELECT count(*) AS slow_marker FROM generate_series(1, 20000)", Marker: "slow_marker",
				Plain: enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "report_plain", "plain")), Grant: "GRANT pg_read_all_stats TO",
			}
		}
		enginetest.SlowQueries(t, slow)
	})
}

// Each read is a transaction of its own, so a pooler that keeps a connection for no longer than one serves them all.
func TestIndexReportThroughAPooler(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		if !serverOf(url).pooler {
			t.Skip("the server is reached with no pooler")
		}
		testDB(t, url)
		db, err := Driver{}.Open(t.Context(), engine.Params{URL: url, Pooler: true, PoolSize: 2, ConnectTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		facts := enginetest.Facts(t, db, []string{"pgtest"})
		if len(facts.Tables) == 0 || len(facts.Indexes) == 0 || !facts.UseRead {
			t.Errorf("read %d tables and %d indexes, their use %v", len(facts.Tables), len(facts.Indexes), facts.UseRead)
		}
		enginetest.Judged(t, db, []string{"pgtest"}, facts)
		if _, err := db.(engine.QueryLister).QueryCounters(t.Context(), false); err != nil {
			t.Error(err)
		}
	})
}
