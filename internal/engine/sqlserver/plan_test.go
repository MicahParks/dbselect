package sqlserver

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// outline is a plan's nodes, one a line, indented by depth: the operation, its relation, what it did, its measures,
// and its marks.
func outline(n *dbselectv1.PlanNode, depth int, b *strings.Builder) {
	b.WriteString(strings.Repeat("  ", depth) + n.GetOperation())
	if n.GetRelation() != "" {
		b.WriteString(" on " + n.GetRelation())
	}
	if n.HasActualRows() {
		b.WriteString(" rows=" + strconv.FormatFloat(n.GetActualRows(), 'f', -1, 64) + " loops=" + strconv.FormatFloat(n.GetLoops(), 'f', -1, 64) +
			" ms=" + strconv.FormatFloat(n.GetActualMillis(), 'f', -1, 64))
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

func fixtures(t *testing.T, names ...string) []string {
	t.Helper()
	var texts []string
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, strings.TrimSpace(string(b)))
	}
	return texts
}

func properties(n *dbselectv1.PlanNode) map[string]string {
	props := map[string]string{}
	for _, p := range n.GetProperties() {
		props[p.GetName()] = p.GetValue()
	}
	return props
}

// The fixtures are SQL Server 2025's showplans: STATISTICS XML of a row-mode sort and hash join that spilled, a
// parallel nested loop, a batch-mode sort that spilled under a TOP N sort, a scan misestimated, a TOP, and the batch-mode
// statement's SHOWPLAN_XML.
func TestPlanOf(t *testing.T) {
	tests := map[string]struct {
		files []string
		want  string
	}{
		"a sort that spilled": {
			files: []string{"sort-spill.xml"},
			want: `SELECT Memory grant=524288 Memory grant used=524288
  Compute Scalar
    Stream Aggregate rows=1 loops=1 ms=558
      Filter rows=14285 loops=1 ms=558
        Sequence Project rows=100000 loops=1 ms=554
          Segment rows=100000 loops=1 ms=548
            Sort rows=100000 loops=1 ms=544 Memory=524288 Disk=89219072 !spill
              Clustered Index Scan on #big rows=100000 loops=1 ms=14 Read=24150016
`,
		},
		"a hash join that spilled reads nothing of a table itself": {
			files: []string{"hash-spill.xml"},
			want: `SELECT Memory grant=2097152 Memory grant used=1015808
  Compute Scalar
    Hash Match rows=1000 loops=1 ms=70 Memory=360448
      Hash Match rows=100000 loops=1 ms=64 Memory=991232 Disk=2097152 !spill
        Clustered Index Scan on #big b rows=100000 loops=1 ms=11 Read=24150016
        Clustered Index Scan on #small s rows=1000 loops=1 ms=0 Read=40960
`,
		},
		"a parallel scan runs once on four threads, and the seek under it once a row": {
			files: []string{"parallel.xml"},
			want: `SELECT Memory grant=73728 Memory grant used=73728
  Compute Scalar
    Stream Aggregate rows=1 loops=1 ms=13
      Parallelism rows=4 loops=1 ms=13
        Stream Aggregate rows=4 loops=1 ms=11
          Nested Loops rows=33333 loops=1 ms=11
            Clustered Index Scan on #big b rows=33333 loops=1 ms=5 Read=24150016
            Clustered Index Seek on #small s rows=1 loops=33333 ms=0.00015000150001500014 Read=546127872
`,
		},
		"a batch-mode operator's time is its own, its children's added": {
			files: []string{"batch.xml"},
			want: `SELECT Memory grant=3465216 Memory grant used=3112960 Memory grant wait=3000
  Sort rows=10 loops=1 ms=5630
    Compute Scalar rows=1000 loops=1 ms=5630
      Stream Aggregate rows=1000 loops=1 ms=5629
        Sort rows=100000 loops=1 ms=5621 Memory=2146304 Disk=167182336 !spill
          Clustered Index Scan on #big rows=100000 loops=1 ms=10 Read=24150016
`,
		},
		"a misestimate, and a TOP's scan that its row goal estimated": {
			files: []string{"misestimate.xml", "top.xml"},
			want: `Batch
  SELECT
    Compute Scalar
      Stream Aggregate rows=1 loops=1 ms=10
        Clustered Index Scan on #big rows=100000 loops=1 ms=10 Read=24150016 !misestimate
  SELECT
    Top rows=3 loops=1 ms=0
      Clustered Index Scan on #big rows=3 loops=1 ms=0 Read=24576
`,
		},
		"a plan not run has no measures or marks": {
			files: []string{"estimated.xml"},
			want: `SELECT
  Sort
    Compute Scalar
      Stream Aggregate
        Sort
          Clustered Index Scan on #big
`,
		},
		"two statements": {
			files: []string{"estimated.xml", "estimated.xml"},
			want: `Batch
  SELECT
    Sort
      Compute Scalar
        Stream Aggregate
          Sort
            Clustered Index Scan on #big
  SELECT
    Sort
      Compute Scalar
        Stream Aggregate
          Sort
            Clustered Index Scan on #big
`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			plan, err := planOf(fixtures(t, tt.files...))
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

func TestPlanProperties(t *testing.T) {
	plan, err := planOf(fixtures(t, "batch.xml"))
	if err != nil {
		t.Fatal(err)
	}
	root := plan.GetRoot()
	sort := root.GetChildren()[0].GetChildren()[0].GetChildren()[0].GetChildren()[0]
	if got := properties(root)["Warning"]; got != "Grant Increase: 312 KB requested, 3384 KB granted, 3040 KB used" {
		t.Errorf("the statement's warning = %q", got)
	}
	if got := properties(sort)["Spill"]; got != "level 98" {
		t.Errorf("the sort's spill = %q", got)
	}
	plan, err = planOf(fixtures(t, "parallel.xml"))
	if err != nil {
		t.Fatal(err)
	}
	scan := plan.GetRoot().GetChildren()[0].GetChildren()[0].GetChildren()[0].GetChildren()[0].GetChildren()[0].GetChildren()[0]
	if got := properties(scan)["Threads"]; got != "4" {
		t.Errorf("the scan's threads = %q", got)
	}
}

func TestUnbracket(t *testing.T) {
	for name, want := range map[string]string{"[a b]": "a b", "[a]]b]": "a]b", "[a]]]": "a]", "": ""} {
		if got := unbracket(name); got != want {
			t.Errorf("%s is %s, want %s", name, got, want)
		}
	}
}
