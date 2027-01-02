package postgres

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func TestPlannable(t *testing.T) {
	for name, tt := range map[string]struct {
		sql         string
		calls, rows uint64
		want        string
		known       bool
	}{
		"no limit":                       {"SELECT * FROM t WHERE a = $1;", 4, 8, "SELECT * FROM t WHERE a = $1", true},
		"a limit's parameter":            {"SELECT * FROM t WHERE a = $1 LIMIT $2", 4, 38, "SELECT * FROM t WHERE a = $1 LIMIT 10", true},
		"one before others":              {"SELECT * FROM t WHERE a = $1 LIMIT $2 -- $2 $3", 4, 40, "SELECT * FROM t WHERE a = $1 LIMIT 10 -- $2 $3", true},
		"characters of several bytes":    {"SELECT 'é' FROM \"ü\" LIMIT $1", 1, 5, "SELECT 'é' FROM \"ü\" LIMIT 5", true},
		"parameters after it":            {"SELECT * FROM (SELECT 1) x LIMIT $1 /* $2 */ FOR READ ONLY $2 $13", 1, 5, "SELECT * FROM (SELECT 1) x LIMIT 5 /* $2 */ FOR READ ONLY $1 $12", true},
		"never run":                      {"SELECT * FROM t LIMIT $1", 0, 0, "SELECT * FROM t LIMIT $1", false},
		"it returned none":               {"SELECT * FROM t LIMIT $1", 9, 0, "SELECT * FROM t LIMIT $1", false},
		"an offset":                      {"SELECT * FROM t LIMIT $1 OFFSET $2", 1, 5, "SELECT * FROM t LIMIT $1 OFFSET $2", false},
		"a subquery's":                   {"SELECT * FROM (SELECT * FROM t LIMIT $1) x", 1, 5, "SELECT * FROM (SELECT * FROM t LIMIT $1) x", false},
		"a subquery's beside its own":    {"SELECT * FROM (SELECT * FROM t LIMIT $1) x LIMIT $2", 1, 5, "SELECT * FROM (SELECT * FROM t LIMIT $1) x LIMIT 5", false},
		"the same parameter used before": {"SELECT * FROM t WHERE a = $1 LIMIT $1", 1, 5, "SELECT * FROM t WHERE a = $1 LIMIT $1", false},
		"a number":                       {"SELECT * FROM t LIMIT 3", 1, 5, "SELECT * FROM t LIMIT 3", true},
		"all":                            {"SELECT * FROM t LIMIT ALL", 1, 5, "SELECT * FROM t LIMIT ALL", true},
		"a fetch":                        {"SELECT * FROM t FETCH FIRST 5 ROWS ONLY", 1, 5, "SELECT * FROM t FETCH FIRST 5 ROWS ONLY", true},
		"a fetch's parameter":            {"SELECT * FROM t FETCH FIRST $1 ROWS ONLY", 1, 5, "SELECT * FROM t FETCH FIRST $1 ROWS ONLY", false},
		"in a string":                    {"SELECT 'LIMIT $1' FROM t", 1, 5, "SELECT 'LIMIT $1' FROM t", true},
	} {
		t.Run(name, func(t *testing.T) {
			q := engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new(tt.sql), Calls: new(tt.calls), Rows: new(tt.rows)}.Build()}
			if got := plannableOf(q); got.sql != tt.want || got.known != tt.known {
				t.Errorf("planned as %q, %v, want %q, %v", got.sql, got.known, tt.want, tt.known)
			}
		})
	}
}
