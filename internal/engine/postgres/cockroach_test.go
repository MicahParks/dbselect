package postgres

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// cockroachAnalyzed is EXPLAIN ANALYZE as CockroachDB 26.4 printed it.
const cockroachAnalyzed = `planning time: 679µs
execution time: 612µs
distribution: local
plan type: custom
rows decoded from KV: 5 (225 B, 2 gRPC calls)

• lookup join (streamer)
│ sql nodes: n1
│ execution time: 193µs
│ actual row count: 3
│ estimated row count: 3
│ table: people@people_pkey
│ equality: (owner_id) = (id)
│ equality cols are key
│
└── • filter
    │ actual row count: 3
    │ estimated row count: 3
    │ filter: owner_id < 10
    │
    └── • scan
          actual row count: 3
          estimated row count: 1,250 (100% of the table; stats collected 19 seconds ago)
          table: pets@pets_pkey
          spans: FULL SCAN`

// cockroachPlanned is a plain EXPLAIN of a join with two children, one of whose tables has no statistics.
const cockroachPlanned = `distribution: local

• merge join
│ equality: (id) = (owner_id)
│
├── • scan
│     missing stats
│     table: people@people_pkey
│
└── • scan
      estimated row count: 3
      table: pets@pets_owner_idx`

func TestCockroachPlanOf(t *testing.T) {
	analyzed, err := cockroachPlanOf(cockroachAnalyzed)
	if err != nil {
		t.Fatal(err)
	}
	join := analyzed.GetRoot()
	if analyzed.GetPlanningMillis() != 0.679 || analyzed.GetExecutionMillis() != 0.612 || analyzed.GetRaw() != cockroachAnalyzed {
		t.Errorf("plan = %v", analyzed)
	}
	if join.GetOperation() != "lookup join (streamer)" || join.GetRelation() != "people" || join.GetDetail() != "using people_pkey" ||
		join.GetActualRows() != 3 || join.GetEstimatedRows() != 3 || join.GetActualMillis() != 0.193 {
		t.Errorf("join = %v", join)
	}
	if got := names(join.GetProperties()); !slices.Equal(got, []string{"distribution", "plan type", "rows decoded from KV", "sql nodes", "equality", "note"}) {
		t.Errorf("join's properties = %v", got)
	}
	if len(join.GetChildren()) != 1 || len(join.GetChildren()[0].GetChildren()) != 1 {
		t.Fatalf("join's children = %v", join.GetChildren())
	}
	scan := join.GetChildren()[0].GetChildren()[0]
	if scan.GetRelation() != "pets" || scan.GetEstimatedRows() != 1250 || !slices.ContainsFunc(scan.GetProperties(), func(p *dbselectv1.PlanProperty) bool {
		return p.GetName() == "estimate" && p.GetValue() == "100% of the table; stats collected 19 seconds ago"
	}) {
		t.Errorf("scan = %v", scan)
	}

	planned, err := cockroachPlanOf(cockroachPlanned)
	if err != nil {
		t.Fatal(err)
	}
	children := planned.GetRoot().GetChildren()
	if len(children) != 2 || children[0].GetRelation() != "people" || children[1].GetRelation() != "pets" || len(children[0].GetChildren()) != 0 {
		t.Fatalf("children = %v", children)
	}
	if got := children[0].GetProperties(); len(got) != 1 || got[0].GetValue() != "missing stats" {
		t.Errorf("a table without statistics = %v", got)
	}

	if _, err := cockroachPlanOf("distribution: local\n"); err == nil {
		t.Error("a plan of no node was read")
	}
}

// cockroachVerbose is EXPLAIN ANALYZE (VERBOSE) as CockroachDB 26.4 printed it, less the lines the test does not
// read, with a sort's disk usage as its documentation prints one.
const cockroachVerbose = `planning time: 672µs
execution time: 4.7s
distribution: local
max sql temp disk usage: 1.0 MiB

• limit
│ count: 5000
│ actual row count: 5,000
│ estimated row count: 5,000
│
└── • sort
    │ sql nodes: n1
    │ execution time: 4.6s
    │ estimated max memory allocated: 100 KiB
    │ estimated max sql temp disk usage: 1.0 MiB
    │ sql cpu time: 4.6s
    │ actual row count: 5,000
    │ estimated row count: 333 (missing stats)
    │ order: +count_rows,-id
    │
    └── • group (streaming)
        │ execution time: 3ms
        │ estimated max memory allocated: 198 KiB
        │ actual row count: 19,990
        │ estimated row count: 333 (missing stats)
        │ group by: id
        │
        └── • scan
              sql nodes: n1
              KV time: 82ms
              KV contention time: 0µs
              KV rows decoded: 19,990
              KV bytes read: 6.3 MiB
              estimated max memory allocated: 6.4 MiB
              sql cpu time: 4ms
              actual row count: 19,990
              estimated row count: 333 (missing stats)
              table: planview@planview_pkey
              spans: /11-`

func TestCockroachPlanOfAnalyzed(t *testing.T) {
	plan, err := cockroachPlanOf(cockroachVerbose)
	if err != nil {
		t.Fatal(err)
	}
	nodes := enginetest.PlanNodes(plan.GetRoot())
	limit, sort, group, scan := nodes[0], nodes[1], nodes[2], nodes[3]

	t.Run("a node's time takes in its children's", func(t *testing.T) {
		for name, tc := range map[string]struct {
			node *dbselectv1.PlanNode
			want float64
		}{
			"a scan's is its KV time":          {scan, 82},
			"a group over it":                  {group, 85},
			"a sort over them":                 {sort, 4685},
			"a node CockroachDB times none of": {limit, 4685},
		} {
			if got := tc.node.GetActualMillis(); got != tc.want || tc.node.HasLoops() {
				t.Errorf("%s: %v ms, want %v", name, got, tc.want)
			}
		}
	})

	t.Run("sizes and KV times are measures", func(t *testing.T) {
		for name, tc := range map[string]struct {
			node *dbselectv1.PlanNode
			name string
			want [2]float64
		}{
			"the bytes a scan read":     {scan, engine.MeasureRead, [2]float64{6.3 * (1 << 20), -1}},
			"a scan's memory":           {scan, engine.MeasureMemory, [2]float64{6.4 * (1 << 20), -1}},
			"a scan's KV time":          {scan, cockroachKVTime, [2]float64{82, -1}},
			"a time of nothing is none": {scan, "KV contention time", [2]float64{-1, -1}},
			"a sort's memory":           {sort, engine.MeasureMemory, [2]float64{100 * 1024, -1}},
			"a sort's disk":             {sort, engine.MeasureDisk, [2]float64{1 << 20, -1}},
		} {
			if got := measure(tc.node, tc.name); got != tc.want {
				t.Errorf("%s: %v, want %v", name, got, tc.want)
			}
		}
		if got := names(scan.GetProperties()); !slices.Equal(got, []string{"sql nodes", "KV rows decoded", "sql cpu time", "estimate", "spans"}) {
			t.Errorf("the scan's properties = %v", got)
		}
	})

	t.Run("a spill and the estimates far off are marked", func(t *testing.T) {
		if got := marked(plan.GetRoot(), spill); !slices.Equal(got, []string{"sort"}) {
			t.Errorf("spills = %v", got)
		}
		if got := marked(plan.GetRoot(), misestimate); !slices.Equal(got, []string{"sort", "group (streaming)", "scan"}) {
			t.Errorf("misestimates = %v", got)
		}
		if got := marked(plan.GetRoot(), diskRead); len(got) != 0 {
			t.Errorf("disk reads = %v", got)
		}
	})

	t.Run("a plan that did not run has neither", func(t *testing.T) {
		planned, err := cockroachPlanOf(cockroachPlanned)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range enginetest.PlanNodes(planned.GetRoot()) {
			if n.HasActualMillis() || len(n.GetMeasures()) != 0 || len(n.GetWarnings()) != 0 {
				t.Errorf("%s = %v", n.GetOperation(), n)
			}
		}
	})
}

func names(properties []*dbselectv1.PlanProperty) []string {
	out := make([]string, len(properties))
	for i, p := range properties {
		out[i] = p.GetName()
	}
	return out
}

func TestCockroachEstimate(t *testing.T) {
	tests := map[string]struct {
		lines []string
		want  float64
	}{
		"the top node's": {lines: []string{"distribution: local", "", "• scan", "  estimated row count: 1,250 (100% of the table)", "  estimated row count: 9"}, want: 1250},
		"missing stats":  {lines: []string{"• scan", "  missing stats", "  table: t@t_pkey"}, want: 0},
		"none":           {lines: []string{"• values"}, want: 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rows := make([]*dbselectv1.Row, len(tt.lines))
			for i, line := range tt.lines {
				rows[i] = dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String(line)}.Build()}}.Build()
			}
			if got := cockroachEstimate(dbselectv1.ResultSet_builder{Rows: rows}.Build()); got != tt.want {
				t.Errorf("estimate = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCockroachURL(t *testing.T) {
	tests := map[string]struct {
		rest string
		want string
	}{
		"no port":        {rest: "user:pw@db.example.com/defaultdb?sslmode=verify-full", want: "postgresql://user:pw@db.example.com:26257/defaultdb?sslmode=verify-full"},
		"a port":         {rest: "user@localhost:26258/dbselect", want: "postgresql://user@localhost:26258/dbselect"},
		"an IPv6 host":   {rest: "root@[::1]/defaultdb", want: "postgresql://root@[::1]:26257/defaultdb"},
		"no host at all": {rest: "/defaultdb?host=/tmp", want: "postgresql:///defaultdb?host=/tmp"},
		"several hosts":  {rest: "user:pw@n1,n2:26258,[::1]/app", want: "postgresql://user:pw@n1:26257,n2:26258,[::1]:26257/app"},
		"no path":        {rest: "user@n1,n2", want: "postgresql://user@n1:26257,n2:26257"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := cockroachURL(tt.rest); got != tt.want {
				t.Errorf("url = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestCockroachServerVersion(t *testing.T) {
	tests := map[string]struct {
		version string
		want    string
		ok      bool
	}{
		"CockroachDB": {version: "CockroachDB CCL v26.4.1 (x86_64-pc-linux-gnu, built 2026/11/12 19:17:49, go1.26.10)", want: "26.4.1", ok: true},
		"PostgreSQL":  {version: "PostgreSQL 18.1 (Debian 18.1-1.pgdg13+2) on x86_64-pc-linux-gnu"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got, ok := cockroachServerVersion(tt.version); got != tt.want || ok != tt.ok {
				t.Errorf("version = %q, %v", got, ok)
			}
		})
	}
}
