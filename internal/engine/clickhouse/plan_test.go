package clickhouse

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// outline is a plan's steps, one a line, indented by depth: the operation and its relation or detail.
func outline(n *dbselectv1.PlanNode, depth int, b *strings.Builder) {
	b.WriteString(strings.Repeat("  ", depth) + n.GetOperation())
	if n.GetRelation() != "" {
		b.WriteString(" on " + n.GetRelation())
	}
	if n.GetDetail() != "" {
		b.WriteString(" | " + n.GetDetail())
	}
	b.WriteString("\n")
	for _, c := range n.GetChildren() {
		outline(c, depth+1, b)
	}
}

// The fixture is ClickHouse 26.8's EXPLAIN PLAN json = 1, indexes = 1, description = 1 of a GROUP BY with an ORDER BY
// and a LIMIT, over a MergeTree table of 100,000 rows in granules of 1,024.
func TestPlan(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("testdata", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		ran      bool
		st       stats
		measures map[string]float64
	}{
		"a plan not run": {},
		"a statement run": {
			ran:      true,
			st:       stats{read: 11264, readBytes: 196608},
			measures: map[string]float64{"Rows read": 11264, engine.MeasureRead: 196608},
		},
		"a statement that read nothing": {ran: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			plan, err := jsonPlan(string(text))
			if err != nil {
				t.Fatal(err)
			}
			if tt.ran {
				counted(plan, 3, 4.5, tt.st)
			}
			var b strings.Builder
			outline(plan.GetRoot(), 0, &b)
			want := `Expression | Project names
  Limit | preliminary LIMIT
    Sorting | Sorting for ORDER BY
      Expression | (Before ORDER BY + Projection)
        Aggregating
          Expression | Before GROUP BY
            Expression | (WHERE + Change column names to column identifiers)
              ReadFromMergeTree on dbselect.plan_probe
`
			if b.String() != want {
				t.Errorf("got\n%s\nwant\n%s", b.String(), want)
			}
			root := plan.GetRoot()
			if len(root.GetMeasures()) != len(tt.measures) || len(root.GetWarnings()) > 0 || len(root.GetProperties()) > 0 {
				t.Errorf("root = %v", root)
			}
			for name, value := range tt.measures {
				if m := engine.MeasureOf(root, name); m.GetValue() != value || m.GetTotal() != value {
					t.Errorf("%s = %v", name, m)
				}
			}
			if tt.ran != root.HasActualRows() || tt.ran && (root.GetActualRows() != 3 || root.GetLoops() != 1 || plan.GetExecutionMillis() != 4.5) {
				t.Errorf("root = %v, plan = %v", root, plan)
			}
			var read *dbselectv1.PlanNode
			for n := root; n != nil; n = n.GetChildren()[0] {
				if len(n.GetChildren()) == 0 {
					read = n
					break
				}
			}
			if len(read.GetProperties()) != 1 || read.GetProperties()[0].GetValue() != "id; (id in [90001, +Inf)); parts 1 of 1; granules 11 of 98" {
				t.Errorf("the read's properties = %v", read.GetProperties())
			}
		})
	}
}
