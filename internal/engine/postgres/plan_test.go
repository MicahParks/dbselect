package postgres

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	spill       = dbselectv1.PlanWarning_PLAN_WARNING_SPILL
	diskRead    = dbselectv1.PlanWarning_PLAN_WARNING_DISK_READ
	misestimate = dbselectv1.PlanWarning_PLAN_WARNING_MISESTIMATE
)

// captured is a plan as PostgreSQL 19 printed it, converted on its 8 kB blocks.
func captured(t *testing.T, name string) *dbselectv1.Plan {
	t.Helper()
	text, err := os.ReadFile("testdata/plans/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planOf(string(text), 8192)
	if err != nil {
		t.Fatal(err)
	}
	if plan.GetRaw() != string(text) {
		t.Errorf("%s: the raw plan is not what PostgreSQL printed", name)
	}
	return plan
}

// marked are the operations a warning is on, in the plan's order.
func marked(root *dbselectv1.PlanNode, w dbselectv1.PlanWarning) []string {
	var out []string
	for _, n := range enginetest.PlanNodes(root) {
		if slices.Contains(n.GetWarnings(), w) {
			out = append(out, n.GetOperation())
		}
	}
	return out
}

// measure is a node's measure as its own value and its total, -1 for a total it has none of.
func measure(n *dbselectv1.PlanNode, name string) [2]float64 {
	m := engine.MeasureOf(n, name)
	if m == nil {
		return [2]float64{-1, -1}
	}
	if !m.HasTotal() {
		return [2]float64{m.GetValue(), -1}
	}
	return [2]float64{m.GetValue(), m.GetTotal()}
}

func property(n *dbselectv1.PlanNode, name string) string {
	for _, p := range n.GetProperties() {
		if p.GetName() == name {
			return p.GetValue()
		}
	}
	return ""
}

func TestPlanOfReference(t *testing.T) {
	plan := captured(t, "reference")
	nodes := enginetest.PlanNodes(plan.GetRoot())
	if len(nodes) != 7 || plan.GetPlanningMillis() != 0.389 || plan.GetExecutionMillis() != 3741.18 {
		t.Fatalf("plan of %d nodes, planning %v, execution %v", len(nodes), plan.GetPlanningMillis(), plan.GetExecutionMillis())
	}
	limit, topSort, gather, sort, aggregate, scan := nodes[0], nodes[1], nodes[3], nodes[4], nodes[5], nodes[6]

	t.Run("a node under a Gather ran in its workers and the leader", func(t *testing.T) {
		var parallel []uint32
		for _, n := range nodes {
			parallel = append(parallel, n.GetParallel())
		}
		if !slices.Equal(parallel, []uint32{0, 0, 0, 0, 3, 3, 3}) {
			t.Errorf("parallel = %v", parallel)
		}
		if gather.GetOperation() != "Gather Merge" || sort.GetLoops() != 3 || sort.GetActualMillis() != 3359.248 {
			t.Errorf("gather = %v, sort = %v", gather.GetOperation(), sort)
		}
	})

	t.Run("reads are bytes, a node's own beside its total", func(t *testing.T) {
		const block = 8192
		for name, tc := range map[string]struct {
			node *dbselectv1.PlanNode
			name string
			want [2]float64
		}{
			"the scan read the table":           {scan, engine.MeasureRead, [2]float64{(87 + 847088) * block, (87 + 847088) * block}},
			"the scan's reads missed the cache": {scan, engine.MeasureDiskRead, [2]float64{847088 * block, 847088 * block}},
			"the limit read nothing itself":     {limit, engine.MeasureRead, [2]float64{0, (120 + 847088) * block}},
			"the gather read nothing itself":    {gather, engine.MeasureDiskRead, [2]float64{0, 847088 * block}},
			"the top sort wrote its own run":    {topSort, measureTempWritten, [2]float64{(301070 - 298822) * block, 301070 * block}},
			"the aggregate wrote its batches":   {aggregate, measureTempWritten, [2]float64{288364 * block, 288364 * block}},
			"the top sort's space is on disk":   {topSort, engine.MeasureDisk, [2]float64{17912 * 1024, -1}},
			"the top sort used no memory":       {topSort, engine.MeasureMemory, [2]float64{-1, -1}},
			"each process's sort is added":      {sort, engine.MeasureDisk, [2]float64{3 * 27808 * 1024, -1}},
			"each process's hash is added":      {aggregate, engine.MeasureMemory, [2]float64{3 * 6289 * 1024, -1}},
			"each process's batches are added":  {aggregate, engine.MeasureDisk, [2]float64{(407600 + 396296 + 400440) * 1024, -1}},
			"a counter at zero is no measure":   {scan, measureTempWritten, [2]float64{-1, -1}},
		} {
			if got := measure(tc.node, tc.name); got != tc.want {
				t.Errorf("%s: %s of %s = %v, want %v", name, tc.name, tc.node.GetOperation(), got, tc.want)
			}
		}
	})

	t.Run("what spilled and what read from disk are marked", func(t *testing.T) {
		if got := marked(plan.GetRoot(), spill); !slices.Equal(got, []string{"Sort", "Sort", "Partial HashAggregate"}) {
			t.Errorf("spills = %v", got)
		}
		if got := marked(plan.GetRoot(), diskRead); !slices.Equal(got, []string{"Parallel Seq Scan"}) {
			t.Errorf("disk reads = %v", got)
		}
		if got := marked(plan.GetRoot(), misestimate); len(got) != 0 {
			t.Errorf("misestimates = %v", got)
		}
	})

	t.Run("a worker is a line, and what became a measure is no property", func(t *testing.T) {
		if got := property(aggregate, "Worker 1"); got != "HashAgg Batches: 17; Peak Memory Usage: 6289 kB; Disk Usage: 400440 kB" {
			t.Errorf("the aggregate's worker = %q", got)
		}
		if got := property(sort, "Worker 0"); got != "Sort Method: external merge; Sort Space Used: 27808 kB; Sort Space Type: Disk" {
			t.Errorf("the sort's worker = %q", got)
		}
		for _, n := range nodes {
			for _, p := range n.GetProperties() {
				if p.GetName() == "Workers" || strings.Contains(p.GetValue(), `"Key"`) || strings.HasSuffix(p.GetName(), "Blocks") ||
					p.GetName() == "Sort Space Used" || p.GetName() == "Disk Usage" || p.GetName() == "Peak Memory Usage" {
					t.Errorf("%s has the property %s: %s", n.GetOperation(), p.GetName(), p.GetValue())
				}
			}
		}
		if got := property(scan, "Worker 0"); got != "" || property(scan, "Filter") == "" {
			t.Errorf("the scan's worker = %q, its properties = %v", got, scan.GetProperties())
		}
		if got := property(sort, "Sort Method"); got != "external merge" {
			t.Errorf("the sort's method = %q", got)
		}
	})
}

func TestPlanOfCaptured(t *testing.T) {
	t.Run("a leader that took no part is not counted", func(t *testing.T) {
		plan := captured(t, "workers")
		nodes := enginetest.PlanNodes(plan.GetRoot())
		sort, scan := nodes[2], nodes[4]
		if sort.GetParallel() != 2 || scan.GetParallel() != 2 || nodes[1].GetParallel() != 0 {
			t.Errorf("parallel = %d, %d, %d", nodes[1].GetParallel(), sort.GetParallel(), scan.GetParallel())
		}
		if got := measure(sort, engine.MeasureMemory); got != [2]float64{2 * 25 * 1024, -1} {
			t.Errorf("the sort's memory = %v", got)
		}
		want := "Actual Startup Time: 0.157 ms; Actual Total Time: 1779.356 ms; Actual Rows: 746744.00; Actual Loops: 1; Shared Hit Blocks: 5423; Shared Read Blocks: 415821"
		if got := property(scan, "Worker 0"); got != want {
			t.Errorf("the scan's worker = %q", got)
		}
	})

	t.Run("a plan that did not run has estimates alone", func(t *testing.T) {
		plan := captured(t, "estimated")
		if plan.HasExecutionMillis() || plan.HasPlanningMillis() {
			t.Errorf("times = %v, %v", plan.GetPlanningMillis(), plan.GetExecutionMillis())
		}
		for _, n := range enginetest.PlanNodes(plan.GetRoot()) {
			if len(n.GetMeasures()) != 0 || len(n.GetWarnings()) != 0 || n.HasParallel() || n.HasActualRows() || n.HasActualMillis() || n.HasLoops() || !n.HasEstimatedRows() || !n.HasCost() {
				t.Errorf("%s = %v", n.GetOperation(), n)
			}
		}
	})

	t.Run("a scan a LIMIT stopped is no misestimate", func(t *testing.T) {
		plan := captured(t, "limit")
		scan := plan.GetRoot().GetChildren()[0]
		if scan.GetEstimatedRows() < 1e7 || scan.GetActualRows() != 10 || len(marked(plan.GetRoot(), misestimate)) != 0 {
			t.Errorf("scan = %v", scan)
		}
		// Three blocks from disk are too few to mark.
		if got := measure(scan, engine.MeasureDiskRead); got != [2]float64{3 * 8192, 3 * 8192} || len(scan.GetWarnings()) != 0 {
			t.Errorf("the scan's disk reads = %v, warnings = %v", got, scan.GetWarnings())
		}
	})
}

// written is a plan of one node a level, the first the root, each given as PostgreSQL's keys.
func written(nodes ...string) string {
	text := ""
	for i := len(nodes) - 1; i >= 0; i-- {
		plans := ""
		if text != "" {
			plans = `, "Plans": [` + text + `]`
		}
		text = `{` + nodes[i] + plans + `}`
	}
	return `[{"Plan": ` + text + `, "Execution Time": 1}]`
}

func TestPlanOfWarnings(t *testing.T) {
	ran := func(kind string, estimated, actual int, more string) string {
		return `"Node Type": "` + kind + `", "Plan Rows": ` + strconv.Itoa(estimated) + `, "Actual Rows": ` + strconv.Itoa(actual) + `, "Actual Loops": 1` + more
	}
	for name, tc := range map[string]struct {
		plan        string
		blockSize   float64
		misestimate []string
		spill       []string
		diskRead    []string
	}{
		"ten times over the estimate": {
			plan:        written(ran("Seq Scan", 10, 100, "")),
			misestimate: []string{"Seq Scan"},
		},
		"ten times under the estimate": {
			plan:        written(ran("Seq Scan", 1000, 100, "")),
			misestimate: []string{"Seq Scan"},
		},
		"nine times off is no misestimate": {
			plan: written(ran("Seq Scan", 900, 100, "")),
		},
		"a node that never ran is not marked": {
			plan: written(`"Node Type": "Index Scan", "Plan Rows": 5000, "Actual Rows": 0, "Actual Loops": 0`),
		},
		"under a LIMIT that got its rows, fewer rows are its cut": {
			plan: written(ran("Limit", 10, 10, ""), ran("Nested Loop", 5000, 10, ""), ran("Seq Scan", 9000, 12, "")),
		},
		"under a LIMIT, more rows than estimated are still marked": {
			plan:        written(ran("Limit", 10, 10, ""), ran("Seq Scan", 2, 500, "")),
			misestimate: []string{"Seq Scan"},
		},
		"a LIMIT that ran out of rows cut nothing": {
			plan:        written(ran("Limit", 10, 3, ""), ran("Seq Scan", 9000, 3, "")),
			misestimate: []string{"Seq Scan"},
		},
		"a sort under a LIMIT reads all of its input": {
			plan:        written(ran("Limit", 10, 10, ""), ran("Sort", 9000, 10, ""), ran("Seq Scan", 9000, 20, "")),
			misestimate: []string{"Seq Scan"},
		},
		"a hashed aggregate blocks and a sorted one streams": {
			plan: written(ran("Limit", 1, 1, ""), ran("Aggregate", 500, 1, `, "Strategy": "Sorted"`), ran("Aggregate", 500, 2, `, "Strategy": "Hashed"`),
				ran("Seq Scan", 500, 7, "")),
			misestimate: []string{"Seq Scan"},
		},
		"a megabyte read from disk on 16 kB blocks": {
			plan:      written(ran("Seq Scan", 1, 1, `, "Shared Hit Blocks": 10, "Shared Read Blocks": 64`)),
			blockSize: 16384,
			diskRead:  []string{"Seq Scan"},
		},
		"the same blocks at 8 kB are under a megabyte": {
			plan:      written(ran("Seq Scan", 1, 1, `, "Shared Hit Blocks": 10, "Shared Read Blocks": 64`)),
			blockSize: 8192,
		},
		"reads mostly from the cache": {
			plan: written(ran("Seq Scan", 1, 1, `, "Shared Hit Blocks": 5000, "Shared Read Blocks": 4000`)),
		},
		"a parent's reads are its child's": {
			plan:     written(ran("Sort", 1, 1, `, "Shared Read Blocks": 4000`), ran("Seq Scan", 1, 1, `, "Local Read Blocks": 4000`)),
			diskRead: []string{"Seq Scan"},
		},
		"a hash in several batches spilled": {
			plan:  written(ran("Hash Join", 1, 1, ""), ran("Hash", 1, 1, `, "Hash Batches": 4, "Peak Memory Usage": 4096`)),
			spill: []string{"Hash"},
		},
		"a hash in one batch did not": {
			plan: written(ran("Hash Join", 1, 1, ""), ran("Hash", 1, 1, `, "Hash Batches": 1, "Peak Memory Usage": 4096`)),
		},
		"a sort in memory did not spill": {
			plan: written(ran("Sort", 1, 1, `, "Sort Space Used": 25, "Sort Space Type": "Memory"`)),
		},
		"temporary writes of its own are a spill": {
			plan:  written(ran("Materialize", 1, 1, `, "Temp Written Blocks": 30`), ran("Seq Scan", 1, 1, `, "Temp Written Blocks": 10`)),
			spill: []string{"Materialize", "Seq Scan"},
		},
		"a store that went to disk": {
			plan:  written(ran("WindowAgg", 1, 1, `, "Storage": "Disk", "Maximum Storage": 2048`)),
			spill: []string{"WindowAgg"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			plan, err := planOf(tc.plan, tc.blockSize)
			if err != nil {
				t.Fatal(err)
			}
			for w, want := range map[dbselectv1.PlanWarning][]string{misestimate: tc.misestimate, spill: tc.spill, diskRead: tc.diskRead} {
				if got := marked(plan.GetRoot(), w); !slices.Equal(got, want) {
					t.Errorf("%v on %v, want %v", w, got, want)
				}
			}
		})
	}
}

func TestPlanOfOperations(t *testing.T) {
	for name, tc := range map[string]struct {
		node string
		want string
	}{
		"a node type as it is":           {`"Node Type": "Index Only Scan"`, "Index Only Scan"},
		"a parallel-aware node":          {`"Node Type": "Seq Scan", "Parallel Aware": true`, "Parallel Seq Scan"},
		"a node that is not":             {`"Node Type": "Seq Scan", "Parallel Aware": false`, "Seq Scan"},
		"a plain aggregate":              {`"Node Type": "Aggregate", "Strategy": "Plain", "Partial Mode": "Simple"`, "Aggregate"},
		"a sorted aggregate":             {`"Node Type": "Aggregate", "Strategy": "Sorted", "Partial Mode": "Finalize"`, "Finalize GroupAggregate"},
		"a hashed aggregate in a worker": {`"Node Type": "Aggregate", "Strategy": "Hashed", "Partial Mode": "Partial", "Parallel Aware": false`, "Partial HashAggregate"},
		"a mixed aggregate":              {`"Node Type": "Aggregate", "Strategy": "Mixed"`, "MixedAggregate"},
		"a hashed set operation":         {`"Node Type": "SetOp", "Strategy": "Hashed"`, "HashSetOp"},
		"a sorted set operation":         {`"Node Type": "SetOp", "Strategy": "Sorted"`, "SetOp"},
		"a table changed, by how":        {`"Node Type": "ModifyTable", "Operation": "Update"`, "Update"},
		"a parallel hash":                {`"Node Type": "Hash", "Parallel Aware": true`, "Parallel Hash"},
	} {
		t.Run(name, func(t *testing.T) {
			plan, err := planOf(written(tc.node), 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := plan.GetRoot(); got.GetOperation() != tc.want || len(got.GetProperties()) != 0 {
				t.Errorf("operation = %q, properties = %v", got.GetOperation(), got.GetProperties())
			}
		})
	}
}

func TestPlanOfMeasures(t *testing.T) {
	plan, err := planOf(written(
		`"Node Type": "Incremental Sort", "Actual Loops": 1, "I/O Read Time": 4.5, "Shared I/O Read Time": 1, "Local I/O Write Time": 2, "WAL Bytes": 300, "WAL Records": 2,
		 "Full-sort Groups": {"Group Count": 1, "Sort Methods Used": ["quicksort"], "Sort Space Memory": {"Average Sort Space Used": 20, "Peak Sort Space Used": 30}},
		 "Pre-sorted Groups": {"Group Count": 2, "Sort Space Memory": {"Peak Sort Space Used": 40}, "Sort Space Disk": {"Peak Sort Space Used": 50}}`,
		`"Node Type": "Seq Scan", "Actual Loops": 1, "Shared I/O Read Time": 1.5`,
	), 0)
	if err != nil {
		t.Fatal(err)
	}
	sort := plan.GetRoot()
	for name, want := range map[string][2]float64{
		"I/O read time":      {4, 5.5},
		"I/O write time":     {2, 2},
		"WAL":                {300, 300},
		engine.MeasureMemory: {40 * 1024, -1},
		engine.MeasureDisk:   {50 * 1024, -1},
	} {
		if got := measure(sort, name); got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	if m := engine.MeasureOf(sort, "I/O read time"); m.GetUnit() != dbselectv1.PlanUnit_PLAN_UNIT_MILLIS {
		t.Errorf("unit = %v", m.GetUnit())
	}
	if got := property(sort, "Full-sort Groups"); got != "Group Count: 1; Sort Methods Used: quicksort; Sort Space Memory: Average Sort Space Used: 20; Peak Sort Space Used: 30" {
		t.Errorf("groups = %q", got)
	}
	if got := property(sort, "WAL Records"); got != "2" {
		t.Errorf("WAL records = %q", got)
	}
}

func TestTypedExplain(t *testing.T) {
	for name, tc := range map[string]struct {
		sql       string
		cockroach bool
		typed     string
		head      int
		added     int
		none      bool
	}{
		"a bare EXPLAIN": {
			sql:   "EXPLAIN SELECT 1",
			typed: "EXPLAIN (FORMAT JSON) SELECT 1", head: 22, added: 14,
		},
		"the words before the statement": {
			sql:   "explain analyze verbose\nSELECT 1",
			typed: "EXPLAIN (ANALYZE, VERBOSE, FORMAT JSON) SELECT 1", head: 40, added: 16,
		},
		"its options are kept": {
			sql:   "EXPLAIN (ANALYZE, BUFFERS off, settings) SELECT 1",
			typed: "EXPLAIN (ANALYZE, BUFFERS off, settings, FORMAT JSON) SELECT 1", head: 54, added: 13,
		},
		"a comment before it": {
			sql:   "-- why\nEXPLAIN /* now */ SELECT 1",
			typed: "EXPLAIN (FORMAT JSON) /* now */ SELECT 1", head: 22, added: 7,
		},
		"a query in parentheses is no option list": {
			sql:   "EXPLAIN (SELECT 1)",
			typed: "EXPLAIN (FORMAT JSON) (SELECT 1)", head: 22, added: 14,
		},
		"a format of its own keeps its rows":  {sql: "EXPLAIN (ANALYZE, FORMAT YAML) SELECT 1", none: true},
		"FORMAT TEXT keeps its rows":          {sql: "EXPLAIN (format text) SELECT 1", none: true},
		"an option it does not know":          {sql: "EXPLAIN (ANALYZE, SOMEDAY) SELECT 1", none: true},
		"no EXPLAIN":                          {sql: "SELECT 'EXPLAIN'", none: true},
		"a name that starts with it":          {sql: "EXPLAINED", none: true},
		"EXPLAIN alone":                       {sql: "EXPLAIN", none: true},
		"CockroachDB's EXPLAIN":               {sql: "EXPLAIN SELECT 1", cockroach: true, typed: "EXPLAIN SELECT 1"},
		"CockroachDB's EXPLAIN ANALYZE":       {sql: "EXPLAIN ANALYZE SELECT 1", cockroach: true, typed: "EXPLAIN ANALYZE SELECT 1"},
		"CockroachDB's VERBOSE":               {sql: "EXPLAIN ANALYZE (VERBOSE) SELECT 1", cockroach: true, typed: "EXPLAIN ANALYZE (VERBOSE) SELECT 1"},
		"CockroachDB's other options":         {sql: "EXPLAIN (OPT) SELECT 1", cockroach: true, none: true},
		"CockroachDB's DISTSQL":               {sql: "EXPLAIN ANALYZE (DISTSQL) SELECT 1", cockroach: true, none: true},
		"CockroachDB's EXPLAIN of nothing":    {sql: "EXPLAIN ANALYZE", cockroach: true, none: true},
		"CockroachDB keeps a query's parens":  {sql: "EXPLAIN (SELECT 1)", cockroach: true, none: true},
		"CockroachDB reads no other FORMAT":   {sql: "EXPLAIN (VERBOSE, TYPES) SELECT 1", cockroach: true, none: true},
		"CockroachDB's statement is as typed": {sql: " explain select 1 ", cockroach: true, typed: " explain select 1 "},
	} {
		t.Run(name, func(t *testing.T) {
			d := &DB{cockroach: tc.cockroach}
			typed, head, added, ok := d.typedExplain(tc.sql)
			if ok == tc.none || typed != tc.typed || head != tc.head || added != tc.added {
				t.Errorf("typedExplain(%q) = %q, %d, %d, %v", tc.sql, typed, head, added, ok)
			}
		})
	}
}
