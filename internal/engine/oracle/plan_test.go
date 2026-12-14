package oracle

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// outline is a plan's nodes, one a line, indented by depth: the operation, its relation, what it did, the measures
// it took itself, and its marks.
func outline(n *dbselectv1.PlanNode, depth int, b *strings.Builder) {
	b.WriteString(strings.Repeat("  ", depth) + n.GetOperation())
	if n.GetRelation() != "" {
		b.WriteString(" on " + n.GetRelation())
	}
	if n.HasEstimatedRows() {
		b.WriteString(" est=" + strconv.FormatFloat(n.GetEstimatedRows(), 'f', -1, 64))
	}
	if n.HasActualRows() {
		b.WriteString(" rows=" + strconv.FormatFloat(n.GetActualRows(), 'f', -1, 64) + " loops=" + strconv.FormatFloat(n.GetLoops(), 'f', -1, 64))
	}
	for _, m := range n.GetMeasures() {
		if m.GetValue() == 0 {
			continue
		}
		b.WriteString(" " + m.GetName() + "=" + strconv.FormatFloat(m.GetValue(), 'f', -1, 64))
	}
	for _, w := range n.GetWarnings() {
		b.WriteString(" !" + strings.ToLower(strings.TrimPrefix(w.String(), "PLAN_WARNING_")))
	}
	for _, p := range n.GetProperties() {
		if p.GetName() == "Work area" {
			b.WriteString(" (" + p.GetValue() + ")")
		}
	}
	b.WriteString("\n")
	for _, c := range n.GetChildren() {
		outline(c, depth+1, b)
	}
}

// fixture reads a plan's rows as Oracle returned them, tab-separated under a header, NULL for no value.
func fixture(t *testing.T, name string) []planRow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")[1:]
	rows := make([]planRow, len(lines))
	for i, line := range lines {
		f := strings.Split(line, "\t")
		text := func(i int) sql.NullString {
			if i >= len(f) || f[i] == "NULL" {
				return sql.NullString{}
			}
			return sql.NullString{String: f[i], Valid: true}
		}
		number := func(i int) sql.NullFloat64 {
			s := text(i)
			if !s.Valid {
				return sql.NullFloat64{}
			}
			v, err := strconv.ParseFloat(s.String, 64)
			if err != nil {
				t.Fatalf("%s line %d: %v", name, i+2, err)
			}
			return sql.NullFloat64{Float64: v, Valid: true}
		}
		r := &rows[i]
		r.id, r.parent = int64(number(0).Float64), int64(number(1).Float64)
		r.operation = f[2]
		r.options, r.owner, r.object, r.alias = text(3), text(4), text(5), text(6)
		r.cardinality, r.cost, r.bytes = number(7), number(8), number(9)
		r.access, r.filter, r.partitionStart, r.partitionStop = text(10), text(11), text(12), text(13)
		r.starts, r.output, r.elapsed = number(14), number(15), number(16)
		r.crGets, r.cuGets, r.diskReads, r.diskWrites, r.memory = number(17), number(18), number(19), number(20), number(21)
		r.execution = text(22)
	}
	return rows
}

// The fixtures are V$SQL_PLAN_STATISTICS_ALL's rows on 26ai, and on 18c where it says, over a table of 100,000
// rows of 1,668 blocks, under a manual work area of 64 KB; 21c's are 18c's. The estimated plan is the merge join's
// first columns, PLAN_TABLE's.
func TestPlanTree(t *testing.T) {
	tests := map[string]struct {
		file string
		want string
	}{
		"a scan read from disk and misestimated": {
			file: "misestimate.tsv",
			want: `SELECT STATEMENT rows=1 loops=1
  SORT AGGREGATE est=1 rows=1 loops=1
    TABLE ACCESS FULL on ZZ_PLAN_PROBE est=1000 rows=100000 loops=1 Read=13664256 Read from disk=13631488 !disk_read !misestimate
`,
		},
		"a window sort that spilled reads its temporary segment, not from a table": {
			file: "window-sort-spill.tsv",
			want: `SELECT STATEMENT rows=1 loops=1
  SORT AGGREGATE est=1 rows=1 loops=1
    VIEW est=100000 rows=100000 loops=1
      WINDOW SORT est=100000 rows=100000 loops=1 Read=49152 Memory=49152 Disk=11395072 !spill (1 pass)
        TABLE ACCESS FULL on ZZ_PLAN_PROBE est=100000 rows=100000 loops=1 Read=13664256
`,
		},
		"18c's window sort": {
			file: "window-sort-spill-18c.tsv",
			want: `SELECT STATEMENT rows=1 loops=1
  SORT AGGREGATE est=1 rows=1 loops=1
    VIEW est=100000 rows=100000 loops=1
      WINDOW SORT est=100000 rows=100000 loops=1 Read=49152 Memory=49152 Disk=11395072 !spill (1 pass)
        TABLE ACCESS FULL on ZZ_PLAN_PROBE est=100000 rows=100000 loops=1 Read=13664256
`,
		},
		"a merge join's second sort ran once, probed for each row": {
			file: "merge-join.tsv",
			want: `SELECT STATEMENT rows=1000 loops=1
  HASH GROUP BY est=1000 rows=1000 loops=1 Memory=586752 Disk=13426688 !spill
    MERGE JOIN est=100000 rows=100000 loops=1
      SORT JOIN est=100000 rows=100000 loops=1 Read=16384 Memory=49152 Disk=1630208 !spill
        TABLE ACCESS FULL on ZZ_PLAN_PROBE A est=100000 rows=100000 loops=1 Read=13664256
      SORT JOIN est=100000 rows=100000 loops=1 Read=16384 Memory=66560 Disk=12099584 !spill
        TABLE ACCESS FULL on ZZ_PLAN_PROBE B est=100000 rows=100000 loops=1 Read=13664256
`,
		},
		"a top-N sort under a COUNT STOPKEY": {
			file: "stopkey.tsv",
			want: `SELECT STATEMENT rows=3 loops=1
  COUNT STOPKEY rows=3 loops=1
    VIEW est=100000 rows=3 loops=1
      SORT ORDER BY STOPKEY est=100000 rows=3 loops=1 Memory=2048
        TABLE ACCESS FULL on ZZ_PLAN_PROBE est=100000 rows=100000 loops=1 Read=13664256
`,
		},
		"18c's FETCH FIRST": {
			file: "rowlimit-18c.tsv",
			want: `SELECT STATEMENT rows=3 loops=1
  VIEW est=3 rows=3 loops=1
    WINDOW SORT PUSHED RANK est=100000 rows=3 loops=1 Memory=2048
      TABLE ACCESS FULL on ZZ_PLAN_PROBE est=100000 rows=100000 loops=1 Read=13664256
`,
		},
		"a plan not run has no measures or marks": {
			file: "estimated.tsv",
			want: `SELECT STATEMENT
  HASH GROUP BY est=1000
    MERGE JOIN est=100000
      SORT JOIN est=100000
        TABLE ACCESS FULL on ZZ_PLAN_PROBE A est=100000
      SORT JOIN est=100000
        TABLE ACCESS FULL on ZZ_PLAN_PROBE B est=100000
`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rows := fixture(t, tt.file)
			blockSize := 8192.0
			if !rows[0].starts.Valid {
				blockSize = 0
			}
			root, err := planTree(rows, blockSize)
			if err != nil {
				t.Fatal(err)
			}
			var b strings.Builder
			outline(root, 0, &b)
			if b.String() != tt.want {
				t.Errorf("got\n%s\nwant\n%s", b.String(), tt.want)
			}
		})
	}
}

func TestRownumLimit(t *testing.T) {
	tests := map[string]struct {
		filter string
		limit  float64
		ok     bool
	}{
		"at most":    {filter: "ROWNUM<=3", limit: 3, ok: true},
		"fewer than": {filter: "ROWNUM<4", limit: 3, ok: true},
		"a bind":     {filter: "ROWNUM<=:1"},
		"another":    {filter: `"N"<=3`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			limit, ok := rownumLimit(tt.filter)
			if limit != tt.limit || ok != tt.ok {
				t.Errorf("rownumLimit(%q) = %v, %v", tt.filter, limit, ok)
			}
		})
	}
}

// A plan's totals are its operations' with their children's, a work area's temporary reads left out.
func TestPlanTreeTotals(t *testing.T) {
	tests := map[string]struct {
		file           string
		read, fromDisk float64
	}{
		"a scan read from disk":                  {file: "misestimate.tsv", read: 1668 * 8192, fromDisk: 1664 * 8192},
		"work areas that read back what spilled": {file: "merge-join.tsv", read: 3340 * 8192},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			root, err := planTree(fixture(t, tt.file), 8192)
			if err != nil {
				t.Fatal(err)
			}
			if got := engine.MeasureOf(root, engine.MeasureRead).GetTotal(); got != tt.read {
				t.Errorf("read = %v", got)
			}
			if got := engine.MeasureOf(root, engine.MeasureDiskRead).GetTotal(); got != tt.fromDisk {
				t.Errorf("read from disk = %v", got)
			}
		})
	}
}
