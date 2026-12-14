package trino

import (
	"os"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// operators are a plan's operators in the order the tree is walked, each indented under its parent.
func operators(node *dbselectv1.PlanNode, depth int) []string {
	out := []string{strings.Repeat(" ", depth) + node.GetOperation()}
	for _, child := range node.GetChildren() {
		out = append(out, operators(child, depth+1)...)
	}
	return out
}

func find(node *dbselectv1.PlanNode, operation, relation string) *dbselectv1.PlanNode {
	if node.GetOperation() == operation && node.GetRelation() == relation {
		return node
	}
	for _, child := range node.GetChildren() {
		if found := find(child, operation, relation); found != nil {
			return found
		}
	}
	return nil
}

func property(node *dbselectv1.PlanNode, name string) string {
	for _, p := range node.GetProperties() {
		if p.GetName() == name {
			return p.GetValue()
		}
	}
	return ""
}

// The plans are a join of two tpch tables as Trino 484 printed it, its fragments joined at each remote source.
func TestJSONPlan(t *testing.T) {
	text, err := os.ReadFile("testdata/explain.json")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := jsonPlan(string(text))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Output",
		" TopN",
		"  LocalExchange",
		"   RemoteSource",
		"    TopNPartial",
		"     LocalExchange",
		"      TopNPartial",
		"       LocalExchange",
		"        TopNPartial",
		"         Aggregate",
		"          LocalExchange",
		"           RemoteSource",
		"            Aggregate",
		"             InnerJoin",
		"              Aggregate",
		"               ScanFilter",
		"              LocalExchange",
		"               RemoteSource",
		"                ScanFilterProject",
	}
	if got := operators(plan.GetRoot(), 0); !slices.Equal(got, want) {
		t.Errorf("operators:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if plan.GetRaw() != string(text) {
		t.Error("the plan does not keep what Trino printed")
	}
	scan := find(plan.GetRoot(), "ScanFilterProject", "tpch:tiny:nation")
	if scan == nil {
		t.Fatal("no scan of nation")
	}
	if scan.GetEstimatedRows() != 5 || scan.GetCost() <= 0 {
		t.Errorf("the scan's estimate: %v rows, cost %v", scan.GetEstimatedRows(), scan.GetCost())
	}
	if !strings.Contains(scan.GetDetail(), "filterPredicate = (regionkey = bigint '1')") {
		t.Errorf("the scan's detail: %q", scan.GetDetail())
	}
	if got := property(scan, "Layout"); got != "nationkey:bigint, name:varchar(25)" {
		t.Errorf("the scan's layout: %q", got)
	}
	if got := property(scan, "regionkey"); got != "tpch:regionkey" {
		t.Errorf("the scan's regionkey: %q", got)
	}
}

func TestTextPlan(t *testing.T) {
	text, err := os.ReadFile("testdata/analyze.txt")
	if err != nil {
		t.Fatal(err)
	}
	plan := textPlan(string(text))
	want := []string{
		"TopN",
		" LocalExchange",
		"  RemoteSource",
		"   TopNPartial",
		"    LocalExchange",
		"     TopNPartial",
		"      LocalExchange",
		"       TopNPartial",
		"        Aggregate",
		"         LocalExchange",
		"          RemoteSource",
		"           Aggregate",
		"            InnerJoin",
		"             Aggregate",
		"              ScanFilter",
		"             LocalExchange",
		"              RemoteSource",
		"               ScanFilterProject",
	}
	if got := operators(plan.GetRoot(), 0); !slices.Equal(got, want) {
		t.Errorf("operators:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if plan.GetPlanningMillis() <= 0 || plan.GetExecutionMillis() <= 0 {
		t.Errorf("planning %v ms, execution %v ms", plan.GetPlanningMillis(), plan.GetExecutionMillis())
	}
	scan := find(plan.GetRoot(), "ScanFilter", "tpch:tiny:customer")
	if scan == nil {
		t.Fatal("no scan of customer")
	}
	if scan.GetActualRows() != 1500 || scan.GetEstimatedRows() != 1500 || scan.GetLoops() != 1 || scan.GetActualMillis() <= 0 || scan.GetCost() <= 0 {
		t.Errorf("the scan: %v rows of %v estimated, %v ms, cost %v", scan.GetActualRows(), scan.GetEstimatedRows(), scan.GetActualMillis(), scan.GetCost())
	}
	if !strings.HasPrefix(scan.GetDetail(), "dynamicFilters = ") {
		t.Errorf("the scan's detail: %q", scan.GetDetail())
	}
	if join := find(plan.GetRoot(), "InnerJoin", ""); join == nil || property(join, "Distribution") != "REPLICATED" {
		t.Errorf("the join's distribution: %v", join)
	}
	// The join was estimated at 300 rows and returned 20, and so did what read it, up to the aggregate that
	// groups them; the partial aggregate under it, at 1,500, returned 100. No limit cut them short, since the
	// top-N above reads all of its input.
	var off []string
	var walk func(n *dbselectv1.PlanNode)
	walk = func(n *dbselectv1.PlanNode) {
		if slices.Contains(n.GetWarnings(), dbselectv1.PlanWarning_PLAN_WARNING_MISESTIMATE) {
			off = append(off, n.GetOperation())
		}
		for _, child := range n.GetChildren() {
			walk(child)
		}
	}
	walk(plan.GetRoot())
	if want := []string{"LocalExchange", "Aggregate", "InnerJoin", "Aggregate"}; !slices.Equal(off, want) {
		t.Errorf("misestimates = %v, want %v", off, want)
	}
}

func TestFlow(t *testing.T) {
	for name, want := range map[string]engine.Flow{
		"Limit":             engine.Limits,
		"LimitPartial":      engine.Limits,
		"DistinctLimit":     engine.Limits,
		"TopN":              engine.Blocks,
		"TopNPartial":       engine.Blocks,
		"TopNRanking":       engine.Blocks,
		"Sort":              engine.Blocks,
		"PartialSort":       engine.Blocks,
		"Aggregate":         engine.Blocks,
		"Window":            engine.Blocks,
		"InnerJoin":         engine.Streams,
		"ScanFilterProject": engine.Streams,
		"LocalExchange":     engine.Streams,
	} {
		if got := flow(dbselectv1.PlanNode_builder{Operation: new(name)}.Build()); got != want {
			t.Errorf("%s: flow = %v, want %v", name, got, want)
		}
	}
}

func TestTextPlanUnread(t *testing.T) {
	plan := textPlan("a plan drawn some other way")
	if plan.GetRoot().GetOperation() != "Query" || plan.GetRaw() != "a plan drawn some other way" {
		t.Errorf("an unread plan: %v", plan)
	}
}

func TestUnits(t *testing.T) {
	durations := map[string]float64{"1.76ms": 1.76, "100.00us": 0.1, "0.00ns": 0, "2.00s": 2000, "1.50m": 90000, "1.00h": 3600000, "?": 0}
	for text, want := range durations {
		if got := milliseconds(text); got < want-1e-9 || got > want+1e-9 {
			t.Errorf("milliseconds(%q) = %v, want %v", text, got, want)
		}
	}
	quantities := map[string]float64{"1500": 1500, "6.18k": 6180, "2M": 2e6, "0": 0}
	for text, want := range quantities {
		if got, ok := quantity(text); !ok || got != want {
			t.Errorf("quantity(%q) = %v, %v, want %v", text, got, ok, want)
		}
	}
	if _, ok := quantity("?"); ok {
		t.Error("an unknown quantity was read")
	}
}
