package mysql

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// outline is a plan's nodes, one a line, indented by depth: operation, relation, detail, and the numbers set.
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
	b.WriteString("\n")
	for _, c := range n.GetChildren() {
		outline(c, depth+1, b)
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
	plan, err := mariadbPlan(text)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	outline(plan.GetRoot(), 0, &b)
	want := "Query block #1\n  Filesort\n    Temporary table\n      Nested loop\n        Table scan on b est actual\n        Single-row index lookup on a | using PRIMARY est actual\n"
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
