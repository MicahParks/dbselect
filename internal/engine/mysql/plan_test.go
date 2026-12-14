package mysql

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// outline is a plan's nodes, one a line, indented by depth: operation, relation, detail, the numbers set, the
// measures, and the marks.
func outline(n *dbselectv1.PlanNode, depth int, b *strings.Builder) {
	b.WriteString(strings.Repeat("  ", depth) + n.GetOperation())
	if n.GetRelation() != "" {
		b.WriteString(" on " + n.GetRelation())
	}
	if n.GetDetail() != "" {
		b.WriteString(" | " + n.GetDetail())
	}
	if n.HasEstimatedRows() {
		b.WriteString(" est")
	}
	if n.HasActualRows() {
		b.WriteString(" actual")
	}
	for _, m := range n.GetMeasures() {
		b.WriteString(" " + m.GetName() + "=" + strconv.FormatFloat(m.GetValue(), 'f', -1, 64))
	}
	for _, w := range n.GetWarnings() {
		b.WriteString(" !" + strings.ToLower(strings.TrimPrefix(w.String(), "PLAN_WARNING_")))
	}
	b.WriteString("\n")
	for _, c := range n.GetChildren() {
		outline(c, depth+1, b)
	}
}

func TestPlanOf(t *testing.T) {
	const tree = "-> Limit: 3 row(s)  (cost=0.35 rows=1) (actual time=0.02..0.03 rows=1 loops=1)\n    -> Table scan on people  (cost=0.35 rows=1) (actual time=0.01..0.02 rows=1 loops=1)\n"
	const block = `{"query_block": {"select_id": 1, "table": {"table_name": "people", "access_type": "ALL", "rows": 3, "filtered": 100}}}`
	for name, tc := range map[string]struct {
		engine dbselectv1.Engine
		query  string
		text   string
		// want is the plan's root, empty where the statement answers its rows.
		want string
	}{
		"MySQL's EXPLAIN ANALYZE":              {dbselectv1.Engine_ENGINE_MYSQL, "EXPLAIN ANALYZE SELECT 1", tree, "Limit"},
		"in lower case, after a comment":       {dbselectv1.Engine_ENGINE_MYSQL, "/* why */ explain analyze\nSELECT 1", tree, "Limit"},
		"with the tree named":                  {dbselectv1.Engine_ENGINE_MYSQL, "EXPLAIN ANALYZE FORMAT = tree SELECT 1", tree, "Limit"},
		"MySQL's EXPLAIN FORMAT=TREE":          {dbselectv1.Engine_ENGINE_MYSQL, "EXPLAIN FORMAT=TREE SELECT 1", tree, "Limit"},
		"MySQL's EXPLAIN":                      {dbselectv1.Engine_ENGINE_MYSQL, "EXPLAIN SELECT 1", "", ""},
		"MySQL's EXPLAIN of a table":           {dbselectv1.Engine_ENGINE_MYSQL, "EXPLAIN people", "", ""},
		"MySQL's EXPLAIN FORMAT=JSON":          {dbselectv1.Engine_ENGINE_MYSQL, "EXPLAIN FORMAT=JSON SELECT 1", "", ""},
		"MySQL's EXPLAIN ANALYZE FORMAT=JSON":  {dbselectv1.Engine_ENGINE_MYSQL, "EXPLAIN ANALYZE FORMAT=JSON SELECT 1", "", ""},
		"MySQL's ANALYZE TABLE":                {dbselectv1.Engine_ENGINE_MYSQL, "ANALYZE TABLE people", "", ""},
		"MySQL's EXPLAIN ANALYZE alone":        {dbselectv1.Engine_ENGINE_MYSQL, "EXPLAIN ANALYZE", "", ""},
		"MariaDB's ANALYZE FORMAT=JSON":        {dbselectv1.Engine_ENGINE_MARIADB, "ANALYZE FORMAT=JSON SELECT 1", block, "Query block #1"},
		"MariaDB's EXPLAIN FORMAT=JSON":        {dbselectv1.Engine_ENGINE_MARIADB, "explain format = json SELECT 1", block, "Query block #1"},
		"MariaDB's EXPLAIN":                    {dbselectv1.Engine_ENGINE_MARIADB, "EXPLAIN SELECT 1", "", ""},
		"MariaDB's ANALYZE of a statement":     {dbselectv1.Engine_ENGINE_MARIADB, "ANALYZE SELECT 1", "", ""},
		"MariaDB's ANALYZE TABLE":              {dbselectv1.Engine_ENGINE_MARIADB, "ANALYZE TABLE people", "", ""},
		"MariaDB's EXPLAIN FORMAT=TREE":        {dbselectv1.Engine_ENGINE_MARIADB, "EXPLAIN FORMAT=TREE SELECT 1", "", ""},
		"MariaDB's EXPLAIN ANALYZE, MySQL's":   {dbselectv1.Engine_ENGINE_MARIADB, "EXPLAIN ANALYZE FORMAT=JSON SELECT 1", "", ""},
		"a statement that only names EXPLAIN":  {dbselectv1.Engine_ENGINE_MYSQL, "SELECT 'EXPLAIN ANALYZE'", "", ""},
		"MySQL's tree asked of a JSON session": {dbselectv1.Engine_ENGINE_MYSQL, "EXPLAIN ANALYZE SELECT 1", `{"query": "SELECT 1"}`, "raw"},
	} {
		t.Run(name, func(t *testing.T) {
			read := (&DB{info: engine.Info{Engine: tc.engine}}).planOf(tc.query)
			if read == nil || tc.want == "" {
				if read != nil || tc.want != "" {
					t.Fatalf("a reader = %v, want the root %q", read != nil, tc.want)
				}
				return
			}
			// A reader given no page size asks the connection for one, which only MariaDB's ANALYZE does.
			if tc.engine == dbselectv1.Engine_ENGINE_MARIADB && strings.HasPrefix(tc.query, "ANALYZE") {
				return
			}
			plan, err := read(t.Context(), nil, tc.text)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "raw" {
				if plan.HasRoot() || plan.GetRaw() != tc.text {
					t.Errorf("plan = %v", plan)
				}
				return
			}
			if plan.GetRoot().GetOperation() != tc.want || plan.GetRaw() != tc.text {
				t.Errorf("root = %q", plan.GetRoot().GetOperation())
			}
		})
	}
}

func TestTreePlan(t *testing.T) {
	tests := map[string]struct {
		text string
		want string
	}{
		"a plan": {
			text: "-> Sort: a.v\n    -> Table scan on <temporary>\n        -> Nested loop inner join  (cost=1.15 rows=2)\n            -> Filter: (b.a_id is not null)  (cost=0.45 rows=2)\n                -> Table scan on b  (cost=0.45 rows=2)\n            -> Single-row index lookup on a using PRIMARY (id=b.a_id)  (cost=0.3 rows=1)\n",
			want: "Sort | a.v\n  Table scan on <temporary>\n    Nested loop inner join est\n      Filter | (b.a_id is not null) est\n        Table scan on b est\n      Single-row index lookup on a | using PRIMARY (id=b.a_id) est\n",
		},
		"analyzed": {
			text: "-> Sort: a.v  (actual time=0.439..0.439 rows=1 loops=1)\n    -> Filter: (a.v > 0)  (cost=0.3 rows=1) (actual time=0.00189..0.00201 rows=1 loops=2)\n    -> Table scan on c  (cost=0.3 rows=1) (never executed)\n",
			want: "Sort | a.v actual\n  Filter | (a.v > 0) est actual\n  Table scan on c est\n",
		},
		"one node": {
			text: "-> <not executable by iterator executor>\n",
			want: "<not executable by iterator executor>\n",
		},
		"one node without its arrow, as MySQL 8.0 prints it": {
			text: "<not executable by iterator executor>\n",
			want: "<not executable by iterator executor>\n",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			plan, err := treePlan(tt.text)
			if err != nil {
				t.Fatal(err)
			}
			var b strings.Builder
			outline(plan.GetRoot(), 0, &b)
			if b.String() != tt.want {
				t.Errorf("got\n%s\nwant\n%s", b.String(), tt.want)
			}
		})
	}
	plan, _ := treePlan(tests["analyzed"].text)
	if root := plan.GetRoot(); root.GetActualMillis() != 0.439 || root.GetLoops() != 1 || plan.GetExecutionMillis() != 0.439 ||
		root.GetChildren()[0].GetLoops() != 2 || root.GetChildren()[1].GetLoops() != 0 {
		t.Errorf("analyzed = %v", plan)
	}
}

func TestMariaDBPlan(t *testing.T) {
	text := `{"query_optimization": {"r_total_time_ms": 0.08},
  "query_block": {"select_id": 1, "cost": 0.015, "r_loops": 1, "r_total_time_ms": 0.025,
    "filesort": {"sort_key": "a.v", "r_loops": 1, "r_total_time_ms": 0.003,
      "temporary_table": {"nested_loop": [
        {"table": {"table_name": "b", "access_type": "ALL", "loops": 1, "r_loops": 1, "rows": 2, "r_rows": 2,
          "cost": 0.011, "r_table_time_ms": 0.004, "r_other_time_ms": 0.002, "r_engine_stats": {"pages_accessed": 1},
          "attached_condition": "b.a_id is not null"}},
        {"table": {"table_name": "a", "access_type": "eq_ref", "possible_keys": ["PRIMARY", "v"], "key": "PRIMARY",
          "loops": 2, "r_loops": 2, "rows": 1, "r_rows": 1, "r_table_time_ms": 0.001, "r_other_time_ms": 0.005}}
      ]}}}}`
	plan, err := mariadbPlan(text, 16384)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	outline(plan.GetRoot(), 0, &b)
	want := "Query block #1\n  Filesort\n    Temporary table\n      Nested loop\n        Table scan on b est actual Read=16384\n        Single-row index lookup on a | using PRIMARY est actual\n"
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
	a := plan.GetRoot().GetChildren()[0].GetChildren()[0].GetChildren()[0].GetChildren()[1]
	props := map[string]string{}
	for _, p := range a.GetProperties() {
		props[p.GetName()] = p.GetValue()
	}
	if a.GetActualMillis() != 0.003 || a.GetLoops() != 2 || props["possible_keys"] != "PRIMARY, v" || plan.GetPlanningMillis() != 0.08 ||
		plan.GetExecutionMillis() != 0.025 {
		t.Errorf("table a = %v, plan = %v", a, plan)
	}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// marked are the operations of a plan marked as misestimated.
func marked(n *dbselectv1.PlanNode) []string {
	var ops []string
	for _, w := range n.GetWarnings() {
		if w == dbselectv1.PlanWarning_PLAN_WARNING_MISESTIMATE {
			ops = append(ops, n.GetOperation())
		}
	}
	for _, c := range n.GetChildren() {
		ops = append(ops, marked(c)...)
	}
	return ops
}

// The fixtures are MySQL 8.4's trees, and 8.0's where they say, over a table of 20,000 rows with one 'y'.
func TestTreeMisestimates(t *testing.T) {
	tests := map[string]struct {
		text string
		want string
	}{
		"a limit that ran out of rows cut nothing short": {text: fixture(t, "mysql-limit-ran-out.txt"), want: "Filter"},
		"a limit that got its rows":                      {text: fixture(t, "mysql-limit-cut.txt")},
		"a limit, its offset skipped":                    {text: fixture(t, "mysql-limit-offset.txt")},
		"a sort reads all of its input":                  {text: fixture(t, "mysql-sort-under-limit.txt")},
		"a hash join":                                    {text: fixture(t, "mysql-hash-join.txt"), want: "Inner hash join (s.label = concat('l',p.k))"},
		"8.0's hash join":                                {text: fixture(t, "mysql80-hash-join.txt"), want: "Inner hash join (s.label = concat('l',p.k))"},
		"under ten times":                                {text: fixture(t, "mysql-misestimate-below-ten.txt")},
		"a plan not run":                                 {text: fixture(t, "mysql-estimated.txt")},
		"a limit without an estimate": {
			text: "-> Limit: 3 row(s)  (actual time=0.1..0.1 rows=3 loops=1)\n    -> Filter: (t.v = 1)  (cost=10 rows=100) (actual time=0.1..0.1 rows=3 loops=1)\n",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			plan, err := treePlan(tt.text)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(marked(plan.GetRoot()), ", "); got != tt.want {
				t.Errorf("marked %q, want %q", got, tt.want)
			}
			if limit := plan.GetRoot(); strings.HasPrefix(limit.GetOperation(), "Limit") && strings.Contains(tt.text, "Limit: 3 row(s)  (actual") && limit.HasEstimatedRows() {
				t.Errorf("the limit kept the estimate it stood in for: %v", limit)
			}
		})
	}
}

// The fixtures are MariaDB 11.8's ANALYZE FORMAT=JSON, and 10.6's where they say: a filesort of 20,000 rows that
// merged passes from a file, a nested loop through a join buffer, a range read of a table not yet in the buffer
// pool, and an UPDATE; and 11.8's EXPLAIN.
func TestMariaDBMeasures(t *testing.T) {
	tests := map[string]struct {
		file     string
		pageSize float64
		want     string
	}{
		"a filesort that merged passes": {
			file:     "mariadb-filesort.json",
			pageSize: 16384,
			want: `Query block #1
  Nested loop
    Read sorted file actual
      Filesort Memory=31744 Sort passes=12 !spill
        Table scan on zz_probe est actual Read=35880960
`,
		},
		"10.6's filesort": {
			file:     "mariadb106-filesort.json",
			pageSize: 16384,
			want: `Query block #1
  Read sorted file actual
    Filesort Memory=31744 Sort passes=12 !spill
      Table scan on zz_probe est actual Read=35880960
`,
		},
		"a join buffer's size is planned, not measured": {
			file:     "mariadb-join-buffer.json",
			pageSize: 16384,
			want: `Query block #1
  Filesort
    Temporary table
      Nested loop
        Table scan on s est actual Read=16384
        Block nl join
          Table scan on p est actual Read=2785280
`,
		},
		"a table read from disk, more rows than estimated": {
			file:     "mariadb-cold.json",
			pageSize: 16384,
			want: `Query block #1
  Filesort
    Temporary table
      Nested loop
        Index range scan on cold | using PRIMARY est actual Read=39550976 Read from disk=39550976 Disk read time=124.5373871 !disk_read !misestimate
`,
		},
		"10.6's UPDATE": {
			file:     "mariadb106-update.json",
			pageSize: 16384,
			want: `Query block #1
  Index range scan on cold | using PRIMARY est actual Read=188088320 Read from disk=49152 Disk read time=1.553 Changed=68894720 !misestimate
`,
		},
		"a plan not run has no measures or marks": {
			file: "mariadb-explain.json",
			want: `Query block #1
  Nested loop
    Read sorted file
      Filesort
        Table scan on zz_probe est
`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			plan, err := mariadbPlan(fixture(t, tt.file), tt.pageSize)
			if err != nil {
				t.Fatal(err)
			}
			var b strings.Builder
			outline(plan.GetRoot(), 0, &b)
			if b.String() != tt.want {
				t.Errorf("got\n%s\nwant\n%s", b.String(), tt.want)
			}
		})
	}
}

func TestMariaDBSize(t *testing.T) {
	tests := map[string]struct {
		v    any
		want float64
	}{
		"bytes":     {v: "512", want: 512},
		"Kb":        {v: "31Kb", want: 31 << 10},
		"KiB":       {v: "31KiB", want: 31 << 10},
		"MiB":       {v: "16MiB", want: 16 << 20},
		"not size":  {v: "flat"},
		"no string": {v: nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := mariadbSize(tt.v); got != tt.want {
				t.Errorf("mariadbSize(%v) = %v, want %v", tt.v, got, tt.want)
			}
		})
	}
}
