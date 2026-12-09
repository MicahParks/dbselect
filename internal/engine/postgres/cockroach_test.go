package postgres

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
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
