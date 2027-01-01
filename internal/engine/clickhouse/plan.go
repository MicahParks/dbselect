package clickhouse

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const explainPrefix = "EXPLAIN PLAN json = 1, indexes = 1, description = 1 "

// prefixed is an error ClickHouse found in what it was sent: the customer's statement after a prefix of n bytes.
type prefixed struct {
	err error
	n   int
}

func (e *prefixed) Error() string { return e.err.Error() }

func (e *prefixed) Unwrap() error { return e.err }

// explain is EXPLAIN PLAN as JSON: the steps of the query's pipeline and the indexes each read selects by, with
// no costs, and the rows EXPLAIN ESTIMATE expects each table read to take. ANALYZE runs the statement where it
// may write nothing, reads its result to the end, and puts what the server counted on the root.
func (d *DB) explain(ctx context.Context, c *sql.Conn, query string, args []any, analyze bool) (*dbselectv1.Plan, error) {
	var text string
	if err := c.QueryRowContext(ctx, explainPrefix+query, args...).Scan(&text); err != nil {
		return nil, &prefixed{err: err, n: len(explainPrefix)}
	}
	plan, err := jsonPlan(text)
	if err != nil {
		return nil, err
	}
	estimates(plan.GetRoot(), d.estimates(ctx, c, query, args))
	if !analyze {
		return plan, nil
	}
	restore, err := readOnly(ctx, c, query)
	defer func() { _ = restore(ctx) }()
	if err != nil {
		return nil, err
	}
	release, err := whole(c)
	defer func() { _ = release() }()
	if err != nil {
		return nil, err
	}
	start := time.Now()
	rows, err := c.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var n uint64
	for rows.Next() {
		n++
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	took := float64(time.Since(start).Microseconds()) / 1000
	var st stats
	if err := raw(c, func(c *conn) { st = c.stats() }); err != nil {
		return nil, err
	}
	counted(plan, n, took, st)
	return plan, nil
}

// counted puts on the plan's root what the statement did: the rows it returned and its time, and the rows and bytes
// the server counted it reading, the whole statement's.
func counted(plan *dbselectv1.Plan, returned uint64, took float64, st stats) {
	root := plan.GetRoot()
	root.SetActualRows(float64(returned))
	root.SetActualMillis(took)
	root.SetLoops(1)
	var measures []*dbselectv1.PlanMeasure
	if st.read > 0 {
		measures = append(measures, engine.Inclusive("Rows read", dbselectv1.PlanUnit_PLAN_UNIT_COUNT, float64(st.read)))
	}
	if st.readBytes > 0 {
		measures = append(measures, engine.Inclusive(engine.MeasureRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, float64(st.readBytes)))
	}
	root.SetMeasures(measures)
	engine.OwnMeasures(root)
	plan.SetExecutionMillis(took)
}

// estimates are EXPLAIN ESTIMATE's rows by table: none where it cannot estimate the statement.
func (d *DB) estimates(ctx context.Context, c *sql.Conn, query string, args []any) map[string]float64 {
	out := map[string]float64{}
	rows, err := c.QueryContext(ctx, "EXPLAIN ESTIMATE "+query, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var database, table string
		var parts, n, marks float64
		if rows.Scan(&database, &table, &parts, &n, &marks) == nil {
			out[database+"."+table] += n
		}
	}
	return out
}

func estimates(node *dbselectv1.PlanNode, byTable map[string]float64) {
	if n, ok := byTable[node.GetRelation()]; ok {
		node.SetEstimatedRows(n)
	}
	for _, child := range node.GetChildren() {
		estimates(child, byTable)
	}
}

// jsonPlan reads EXPLAIN PLAN json = 1: an array holding one object whose Plan is the root step.
func jsonPlan(text string) (*dbselectv1.Plan, error) {
	v, err := engine.DecodeOrdered([]byte(text))
	if err != nil {
		return nil, err
	}
	steps, ok := v.([]any)
	if !ok || len(steps) == 0 {
		return nil, errors.New("the plan is not a list of steps")
	}
	outer, ok := steps[0].(engine.Object)
	if !ok {
		return nil, errors.New("the plan's step is not an object")
	}
	root, ok := outer.Get("Plan").(engine.Object)
	if !ok {
		return nil, errors.New("the plan has no root step")
	}
	return dbselectv1.Plan_builder{Root: step(root), Raw: proto.String(text)}.Build(), nil
}

// skipped are a step's keys the node has a field for.
var skipped = map[string]bool{"Node Type": true, "Node Id": true, "Description": true, "Plans": true}

func step(o engine.Object) *dbselectv1.PlanNode {
	node := dbselectv1.PlanNode_builder{Operation: proto.String(o.String("Node Type"))}.Build()
	if strings.HasPrefix(node.GetOperation(), "ReadFrom") {
		node.SetRelation(o.String("Description"))
	} else {
		node.SetDetail(o.String("Description"))
	}
	var properties []*dbselectv1.PlanProperty
	for _, f := range o {
		if skipped[f.Key] {
			continue
		}
		switch f.Key {
		case "Indexes":
			items, _ := f.Value.([]any)
			for _, item := range items {
				if index, ok := item.(engine.Object); ok {
					properties = append(properties, indexProperty(index))
				}
			}
		case "Sort Description":
			properties = append(properties, engine.Property(f.Key, sortText(f.Value)))
		case "Aggregates":
			properties = append(properties, engine.Property(f.Key, names(f.Value)))
		default:
			properties = append(properties, engine.Property(f.Key, text(f.Value)))
		}
	}
	node.SetProperties(properties)
	if plans, ok := o.Get("Plans").([]any); ok {
		for _, p := range plans {
			if child, ok := p.(engine.Object); ok {
				node.SetChildren(append(node.GetChildren(), step(child)))
			}
		}
	}
	return node
}

// indexProperty is one index a read selects its parts and granules by: the primary key's, a partition's, or a
// skipping index's.
func indexProperty(index engine.Object) *dbselectv1.PlanProperty {
	name := index.String("Name")
	if name == "" {
		name = text(index.Get("Keys"))
	}
	var parts []string
	if name != "" {
		parts = append(parts, name)
	}
	if condition := index.String("Condition"); condition != "" {
		parts = append(parts, condition)
	}
	for _, unit := range []string{"Parts", "Granules"} {
		initial, okInitial := index.Number("Initial " + unit)
		chosen, okChosen := index.Number("Selected " + unit)
		if okInitial && okChosen {
			parts = append(parts, fmt.Sprintf("%s %s of %s", strings.ToLower(unit), number(chosen), number(initial)))
		}
	}
	return engine.Property("Index: "+index.String("Type"), strings.Join(parts, "; "))
}

func number(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// sortText is a sort's columns and directions: "b ASC, c DESC".
func sortText(v any) string {
	items, _ := v.([]any)
	parts := make([]string, 0, len(items))
	for _, item := range items {
		o, ok := item.(engine.Object)
		if !ok {
			continue
		}
		direction := "DESC"
		if ascending, _ := o.Get("Ascending").(bool); ascending {
			direction = "ASC"
		}
		parts = append(parts, o.String("Column")+" "+direction)
	}
	return strings.Join(parts, ", ")
}

// names are the Name of each object in a list: an aggregation's functions.
func names(v any) string {
	items, _ := v.([]any)
	parts := make([]string, 0, len(items))
	for _, item := range items {
		if o, ok := item.(engine.Object); ok {
			parts = append(parts, o.String("Name"))
		}
	}
	return strings.Join(parts, ", ")
}

// text is a step's fact on one line: an object's fields as "key: value", separated by semicolons.
func text(v any) string {
	switch v := v.(type) {
	case engine.Object:
		parts := make([]string, len(v))
		for i, f := range v {
			parts[i] = f.Key + ": " + text(f.Value)
		}
		return strings.Join(parts, "; ")
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = text(item)
		}
		return strings.Join(parts, ", ")
	}
	return engine.PlanText(v)
}
