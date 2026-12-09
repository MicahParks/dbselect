package postgres

import (
	"encoding/json"
	"errors"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// shown are the keys a node's own fields hold, or that say nothing a reader of the plan needs.
var shown = map[string]bool{
	"Node Type": true, "Relation Name": true, "Schema": true, "Alias": true, "CTE Name": true, "Function Name": true,
	"Index Name": true, "Join Type": true, "Scan Direction": true, "Plan Rows": true, "Total Cost": true,
	"Actual Rows": true, "Actual Total Time": true, "Actual Loops": true, "Plans": true, "Startup Cost": true,
	"Plan Width": true, "Actual Startup Time": true, "Parallel Aware": true, "Async Capable": true,
	"Parent Relationship": true,
}

// planOf converts EXPLAIN (FORMAT JSON)'s one value.
func planOf(text string) (*dbselectv1.Plan, error) {
	v, err := engine.DecodeOrdered([]byte(text))
	if err != nil {
		return nil, err
	}
	roots, _ := v.([]any)
	if len(roots) == 0 {
		return nil, errors.New("the plan is empty")
	}
	root, _ := roots[0].(engine.Object)
	top, _ := root.Get("Plan").(engine.Object)
	if top == nil {
		return nil, errors.New("the plan has no Plan")
	}
	plan := dbselectv1.Plan_builder{Root: node(top), Raw: proto.String(text)}.Build()
	if ms, ok := root.Number("Planning Time"); ok {
		plan.SetPlanningMillis(ms)
	}
	if ms, ok := root.Number("Execution Time"); ok {
		plan.SetExecutionMillis(ms)
	}
	return plan, nil
}

func node(o engine.Object) *dbselectv1.PlanNode {
	n := dbselectv1.PlanNode_builder{Operation: proto.String(o.String("Node Type"))}.Build()
	relation := o.String("Relation Name")
	for _, key := range []string{"CTE Name", "Function Name"} {
		if relation == "" {
			relation = o.String(key)
		}
	}
	if alias := o.String("Alias"); alias != "" && alias != relation {
		relation += " " + alias
	}
	n.SetRelation(relation)
	var detail []string
	if index := o.String("Index Name"); index != "" {
		detail = append(detail, "using "+index)
	}
	if join := o.String("Join Type"); join != "" {
		detail = append(detail, strings.ToLower(join)+" join")
	}
	if dir := o.String("Scan Direction"); dir == "Backward" {
		detail = append(detail, "backward")
	}
	n.SetDetail(strings.Join(detail, " "))
	if v, ok := o.Number("Plan Rows"); ok {
		n.SetEstimatedRows(v)
	}
	if v, ok := o.Number("Total Cost"); ok {
		n.SetCost(v)
	}
	if v, ok := o.Number("Actual Rows"); ok {
		n.SetActualRows(v)
	}
	if v, ok := o.Number("Actual Total Time"); ok {
		n.SetActualMillis(v)
	}
	if v, ok := o.Number("Actual Loops"); ok {
		n.SetLoops(v)
	}
	var props []*dbselectv1.PlanProperty
	for _, f := range o {
		if shown[f.Key] || zero(f.Value) {
			continue
		}
		props = append(props, engine.Property(f.Key, engine.PlanText(f.Value)))
	}
	n.SetProperties(props)
	children, _ := o.Get("Plans").([]any)
	for _, c := range children {
		if child, ok := c.(engine.Object); ok {
			n.SetChildren(append(n.GetChildren(), node(child)))
		}
	}
	return n
}

// zero is a counter at nothing or a flag that is off, which PostgreSQL lists for every node that could have one.
func zero(v any) bool {
	switch v := v.(type) {
	case bool:
		return !v
	case json.Number:
		f, err := v.Float64()
		return err == nil && f == 0
	}
	return false
}
