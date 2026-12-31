package sqlite

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestIndexReport(t *testing.T) {
	db, _ := prepared(t)
	enginetest.IndexReport(t, enginetest.Reported{
		DB:      db,
		Schemas: []string{Schema},
		Table:   "report_",
		Make: []string{
			"CREATE TABLE report_parents (id INTEGER PRIMARY KEY, code TEXT NOT NULL UNIQUE)",
			`CREATE TABLE report_t (id INTEGER PRIMARY KEY REFERENCES report_parents, a INT, b INT, c INT UNIQUE, e TEXT, f INT, g INT, n TEXT COLLATE NOCASE REFERENCES report_parents (code),
			  parent_id INT REFERENCES report_parents, partial_id INT REFERENCES report_parents, kept_id INT REFERENCES report_parents)`,
			"CREATE TABLE report_pairs (a INT, b INT, PRIMARY KEY (a, b)) WITHOUT ROWID",
			"CREATE INDEX kept_fk ON report_t (kept_id)", "CREATE INDEX kept_n ON report_t (n)",
			"CREATE INDEX partial_fk ON report_t (partial_id) WHERE f > 5",
			"CREATE INDEX f_one ON report_t (f)", "CREATE INDEX f_two ON report_t (f)", "CREATE INDEX twin_c ON report_t (c)",
			"CREATE INDEX start_e ON report_t (e)", "CREATE INDEX start_e_g ON report_t (e, g)",
			"CREATE INDEX near_direction ON report_t (e DESC)", "CREATE INDEX near_collation ON report_t (e COLLATE NOCASE)",
			"CREATE INDEX near_partial ON report_t (e) WHERE g > 0", "CREATE UNIQUE INDEX near_unique ON report_t (e) WHERE g > 1",
			"CREATE INDEX lower_one ON report_t (lower(e), a)", "CREATE INDEX \"lower \"\"two\" ON report_t(LOWER( e ), a)",
			"CREATE INDEX lower_three ON report_t (lower(e) /* the same */, a)",
			"CREATE INDEX near_expression ON report_t (upper(e), a)", "CREATE INDEX pairs_a ON report_pairs (a)",
		},
		Drop: []string{"DROP TABLE report_t", "DROP TABLE report_pairs", "DROP TABLE report_parents"},
		Want: []string{
			"+duplicate f_two for f_one", "+duplicate lower_three for lower_one", "+duplicate twin_c for sqlite_autoindex_report_t_1", "+redundant start_e for start_e_g",
			"+redundant pairs_a for sqlite_autoindex_report_pairs_1",
			"+foreign_key report_t_parent_id_idx", "+foreign_key report_t_partial_id_idx",
		},
	})
}

func TestIndexParts(t *testing.T) {
	parts, filter := indexParts(`CREATE UNIQUE INDEX "x (" ON t (a, lower( b ) DESC, substr(c, 1, 2)) WHERE a > (1) AND b = 'where ('`)
	if len(parts) != 3 || parts[0] != "a" || parts[1] != "lower ( b ) DESC" || parts[2] != "substr ( c , 1 , 2 )" || filter != "a > ( 1 ) AND b = 'where ('" {
		t.Errorf("parts %q, filter %q", parts, filter)
	}
}
