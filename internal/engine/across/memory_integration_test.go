package across

import (
	"strings"
	"testing"
)

// TestWideRows sorts rows of a quarter of a megabyte: few rows take as much memory as many.
func TestWideRows(t *testing.T) {
	s := &testServers[0]
	p := s.place(t, "dbselect_across_wide")
	p.run(t, "CREATE VIEW "+p.quoted("wide")+" AS SELECT n AS id, repeat('0123456789abcdef', 16384) || n AS words FROM generate_series(1, 12000) n")
	c := s.connectionsOf(p.db)
	limits(t, &sqlMemory, 128<<20)
	for name, sql := range map[string]string{
		"rows of a table":  "SELECT id, words FROM postgres." + p.schema + ".wide ORDER BY words",
		"rows of no table": "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 100000000) SELECT i, hex(randomblob(50)) AS r FROM n ORDER BY r",
	} {
		t.Run(name, func(t *testing.T) {
			var out *outcome
			var err error
			most := peak(func() { out, err = run(t, c, sql, true) })
			if err == nil || !strings.Contains(err.Error(), "the statement needs more than 128 MB of memory to sort or group its rows") {
				t.Errorf("got %d rows and %v", len(out.rows), err)
			}
			t.Logf("%d MB of memory at most", most>>20)
			if most > 600<<20 {
				t.Errorf("it took %d MB of memory", most>>20)
			}
		})
	}
}
