package mysql

import (
	"os"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var reportSchema = []string{
	"CREATE DATABASE report",
	// 8.4 wants a unique key under a foreign key until told otherwise.
	"SET @report = 1 /*!80400 , SESSION restrict_fk_on_non_standard_key = OFF */",
	"CREATE TABLE report.parents (id INT PRIMARY KEY, code VARCHAR(20) NOT NULL, KEY parents_code (code), KEY parents_code_id (code, id))",
	"INSERT INTO report.parents VALUES (1, '1'), (2, '2'), (3, '3'), (4, '4'), (5, '5')",
	`CREATE TABLE report.t (id INT PRIMARY KEY, a INT, b INT, c INT, d VARCHAR(50), e VARCHAR(50), f INT, g INT, words TEXT, parent_id INT, code VARCHAR(20),
	  UNIQUE KEY t_c (c),
	  KEY ` + "`unused ``q```" + ` (d(7), a) COMMENT 'it''s one, (two)', KEY unused_b (b),
	  UNIQUE KEY unique_unread (g, a),
	  KEY read_f (f), KEY twin_f (f), KEY twin_c (c), KEY twin_id (id),
	  KEY start_e (e), KEY start_e_g (e, g), KEY near_prefix (e(5)), KEY near_other_prefix (e(9), g),
	  FULLTEXT KEY unused_words (words),
	  KEY kept_parent (parent_id), KEY kept_code (code),
	  CONSTRAINT t_parent FOREIGN KEY (parent_id) REFERENCES report.parents (id),
	  CONSTRAINT t_code FOREIGN KEY (code) REFERENCES report.parents (code))`,
	"INSERT INTO report.t SELECT id, id, id, id, code, code, id, id, code, id, code FROM report.parents",
}

func TestIndexReport(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			mariadb := server.want == dbselectv1.Engine_ENGINE_MARIADB
			root := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			want := []string{"+duplicate twin_f for read_f", "+duplicate twin_c for t_c", "+redundant twin_id for PRIMARY", "+redundant start_e for start_e_g", "+unused unused `q`", "+unused unused_b", "+unused unused_words", "redundant parents_code for parents_code_id"}
			r := enginetest.Reported{
				DB:      root,
				Schemas: []string{"report"},
				// The login that may not read the counters may read the schema.
				Make:   append(slices.Clone(reportSchema), "GRANT ALL ON report.* TO dbselect@'%'"),
				Drop:   []string{"DROP DATABASE IF EXISTS report"},
				Read:   []string{"SELECT COUNT(a) FROM report.t FORCE INDEX (read_f) WHERE f = 3"},
				Used:   []string{"near_", "start_", "parents_"},
				Want:   want,
				Plain:  enginetest.OpenURL(t, Driver{}, raw),
				Grant:  "GRANT SELECT ON performance_schema.* TO 'dbselect'@'%';",
				Lock:   []string{"LOCK TABLES report.t WRITE"},
				Change: []string{"SET SESSION lock_wait_timeout = 1", "ALTER TABLE report.t ALTER COLUMN a SET DEFAULT 1", "ALTER TABLE report.t ALTER COLUMN a DROP DEFAULT"},
			}
			for _, w := range want {
				if !strings.Contains(w, "unused") {
					r.PlainWant = append(r.PlainWant, w)
				}
			}
			if mariadb {
				r.Plain, r.Gaps, r.Want = nil, []string{"userstat"}, r.PlainWant
			}
			enginetest.IndexReport(t, r)
			if !mariadb {
				t.Run("replicas", func(t *testing.T) {
					testReplicas(t, root.(*MySQL), enginetest.As(t, raw, "root", "dbselect"))
				})
			}
		})
	}
}

func TestSlowQueries(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			s := enginetest.Slow{
				DB:     enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect")),
				Query:  "SELECT COUNT(*) AS slow_marker FROM information_schema.SCHEMATA",
				Marker: "slow_marker",
				Plain:  enginetest.OpenURL(t, Driver{}, raw),
				Grant:  "GRANT SELECT ON performance_schema.* TO 'dbselect'@'%';",
			}
			if server.want == dbselectv1.Engine_ENGINE_MARIADB {
				s.Off = "performance_schema is off"
			}
			enginetest.SlowQueries(t, s)
		})
	}
}
