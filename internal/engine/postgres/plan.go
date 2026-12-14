package postgres

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// defaultBlockSize is PostgreSQL's block where a server does not say its own.
const defaultBlockSize = 8192

// shown are the keys a node's own fields hold, or that say nothing a reader of the plan needs.
var shown = map[string]bool{
	"Node Type": true, "Relation Name": true, "Schema": true, "Alias": true, "CTE Name": true, "Function Name": true,
	"Index Name": true, "Join Type": true, "Scan Direction": true, "Plan Rows": true, "Total Cost": true,
	"Actual Rows": true, "Actual Total Time": true, "Actual Loops": true, "Plans": true, "Startup Cost": true,
	"Plan Width": true, "Actual Startup Time": true, "Parallel Aware": true, "Async Capable": true,
	"Parent Relationship": true, "Workers": true, "Sort Space Type": true, "Storage": true,
	"Strategy": true, "Partial Mode": true, "Operation": true,
}

// counter is a measure PostgreSQL reports with a node's children counted in: the sum of keys, each times scale.
type counter struct {
	name  string
	unit  dbselectv1.PlanUnit
	keys  []string
	scale func(planner) float64
}

func blocks(p planner) float64 { return p.blockSize }

func asIs(planner) float64 { return 1 }

var counters = []counter{
	{engine.MeasureRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, []string{"Shared Hit Blocks", "Shared Read Blocks", "Local Hit Blocks", "Local Read Blocks"}, blocks},
	{engine.MeasureDiskRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, []string{"Shared Read Blocks", "Local Read Blocks"}, blocks},
	{"Dirtied", dbselectv1.PlanUnit_PLAN_UNIT_BYTES, []string{"Shared Dirtied Blocks", "Local Dirtied Blocks"}, blocks},
	{"Written", dbselectv1.PlanUnit_PLAN_UNIT_BYTES, []string{"Shared Written Blocks", "Local Written Blocks"}, blocks},
	{measureTempRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, []string{"Temp Read Blocks"}, blocks},
	{measureTempWritten, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, []string{"Temp Written Blocks"}, blocks},
	{"I/O read time", dbselectv1.PlanUnit_PLAN_UNIT_MILLIS, []string{"I/O Read Time", "Shared I/O Read Time", "Local I/O Read Time"}, asIs},
	{"I/O write time", dbselectv1.PlanUnit_PLAN_UNIT_MILLIS, []string{"I/O Write Time", "Shared I/O Write Time", "Local I/O Write Time"}, asIs},
	{"Temp I/O read time", dbselectv1.PlanUnit_PLAN_UNIT_MILLIS, []string{"Temp I/O Read Time"}, asIs},
	{"Temp I/O write time", dbselectv1.PlanUnit_PLAN_UNIT_MILLIS, []string{"Temp I/O Write Time"}, asIs},
	{"WAL", dbselectv1.PlanUnit_PLAN_UNIT_BYTES, []string{"WAL Bytes"}, asIs},
}

const (
	measureTempRead    = "Temp read"
	measureTempWritten = "Temp written"
)

// space is a kilobyte figure of a node's own working space: on disk where the key beside it says "Disk" or disk
// is set, in memory otherwise.
type space struct {
	key, kind string
	disk      bool
}

var spaces = []space{
	{key: "Sort Space Used", kind: "Sort Space Type"},
	{key: "Maximum Storage", kind: "Storage"},
	{key: "Peak Memory Usage"},
	{key: "Disk Usage", disk: true},
}

// inKilobytes and inMilliseconds are the keys of a worker's facts that PostgreSQL prints without their unit.
var (
	inKilobytes    = map[string]bool{"Sort Space Used": true, "Maximum Storage": true, "Peak Memory Usage": true, "Disk Usage": true}
	inMilliseconds = map[string]bool{"Actual Startup Time": true, "Actual Total Time": true}
)

func init() {
	for _, c := range counters {
		for _, key := range c.keys {
			shown[key] = true
			if c.unit == dbselectv1.PlanUnit_PLAN_UNIT_MILLIS {
				inMilliseconds[key] = true
			}
		}
	}
	for _, s := range spaces {
		shown[s.key] = true
	}
}

// planner converts one plan: blockSize is the server's, which makes a count of blocks bytes.
type planner struct {
	blockSize float64
}

// planOf converts EXPLAIN (FORMAT JSON)'s one value.
func planOf(text string, blockSize float64) (*dbselectv1.Plan, error) {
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
	if blockSize <= 0 {
		blockSize = defaultBlockSize
	}
	n := planner{blockSize: blockSize}.node(top, 0)
	engine.OwnMeasures(n)
	engine.WarnReads(n)
	spills(n)
	if n.HasActualRows() {
		engine.WarnMisestimates(n, flow)
	}
	plan := dbselectv1.Plan_builder{Root: n, Raw: proto.String(text)}.Build()
	if ms, ok := root.Number("Planning Time"); ok {
		plan.SetPlanningMillis(ms)
	}
	if ms, ok := root.Number("Execution Time"); ok {
		plan.SetExecutionMillis(ms)
	}
	return plan, nil
}

// node converts one node. parallel is how many processes ran it at once under a Gather, zero outside one.
func (p planner) node(o engine.Object, parallel uint32) *dbselectv1.PlanNode {
	n := dbselectv1.PlanNode_builder{Operation: proto.String(operation(o))}.Build()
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
	if parallel > 1 {
		n.SetParallel(parallel)
	}
	workers, _ := o.Get("Workers").([]any)
	n.SetMeasures(p.measures(o, workers))
	var props []*dbselectv1.PlanProperty
	for _, f := range o {
		if shown[f.Key] || zero(f.Value) {
			continue
		}
		props = append(props, engine.Property(f.Key, engine.PlanText(f.Value)))
	}
	for _, w := range workers {
		if worker, ok := w.(engine.Object); ok {
			if prop := workerProperty(worker); prop != nil {
				props = append(props, prop)
			}
		}
	}
	n.SetProperties(props)
	children, _ := o.Get("Plans").([]any)
	for i, c := range children {
		child, ok := c.(engine.Object)
		if !ok {
			continue
		}
		below := parallel
		if i == 0 && strings.HasPrefix(o.String("Node Type"), "Gather") {
			below = processes(o, child)
		}
		n.SetChildren(append(n.GetChildren(), p.node(child, below)))
	}
	return n
}

// processes is how many processes ran a Gather's plan at once: the workers it launched, and the leader too unless
// it took no part, which the plan's loops say: a leader that runs the plan, as parallel_leader_participation has
// it do, is one loop more than the workers.
func processes(gather, plan engine.Object) uint32 {
	launched, ok := gather.Number("Workers Launched")
	if !ok {
		return 0
	}
	loops, _ := gather.Number("Actual Loops")
	ran, counted := plan.Number("Actual Loops")
	if counted && loops > 0 && ran <= launched*loops {
		return uint32(launched)
	}
	return uint32(launched) + 1
}

// measures are a node's numbers with units: the counters PostgreSQL reports with its children's, and its own
// working space, each process's added up.
func (p planner) measures(o engine.Object, workers []any) []*dbselectv1.PlanMeasure {
	var out []*dbselectv1.PlanMeasure
	for _, c := range counters {
		var total float64
		for _, key := range c.keys {
			v, _ := o.Number(key)
			total += v
		}
		if total > 0 {
			out = append(out, engine.Inclusive(c.name, c.unit, total*c.scale(p)))
		}
	}
	used := map[string]float64{}
	add := func(o engine.Object) {
		for _, s := range spaces {
			if kb, ok := o.Number(s.key); ok {
				where := engine.MeasureMemory
				if s.disk || s.kind != "" && o.String(s.kind) == "Disk" {
					where = engine.MeasureDisk
				}
				used[where] += kb * 1024
			}
		}
		// An incremental sort reports each kind of group's space apart.
		for _, groups := range []string{"Full-sort Groups", "Pre-sorted Groups"} {
			g, _ := o.Get(groups).(engine.Object)
			for key, where := range map[string]string{"Sort Space Memory": engine.MeasureMemory, "Sort Space Disk": engine.MeasureDisk} {
				sorted, _ := g.Get(key).(engine.Object)
				if kb, ok := sorted.Number("Peak Sort Space Used"); ok {
					used[where] = max(used[where], kb*1024)
				}
			}
		}
	}
	add(o)
	for _, w := range workers {
		if worker, ok := w.(engine.Object); ok {
			add(worker)
		}
	}
	for _, where := range []string{engine.MeasureMemory, engine.MeasureDisk} {
		if used[where] > 0 {
			out = append(out, engine.Measure(where, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, used[where]))
		}
	}
	return out
}

// workerProperty is what one worker did, on one line: nil for a worker PostgreSQL lists nothing of.
func workerProperty(worker engine.Object) *dbselectv1.PlanProperty {
	var facts []string
	for _, f := range worker {
		if f.Key == "Worker Number" || zero(f.Value) {
			continue
		}
		text := engine.PlanText(f.Value)
		switch {
		case inKilobytes[f.Key]:
			text += " kB"
		case inMilliseconds[f.Key]:
			text += " ms"
		}
		facts = append(facts, f.Key+": "+text)
	}
	if len(facts) == 0 {
		return nil
	}
	number, _ := worker.Number("Worker Number")
	return engine.Property(fmt.Sprintf("Worker %d", int(number)), strings.Join(facts, "; "))
}

// spills marks what wrote to temporary files and has no disk figure of its own to say so: a hash in more than one
// batch, and any node whose own temporary writes are above zero.
func spills(n *dbselectv1.PlanNode) {
	if n.GetLoops() > 0 || !n.HasLoops() {
		batches := false
		for _, p := range n.GetProperties() {
			batches = batches || p.GetName() == "Hash Batches" && p.GetValue() != "1"
		}
		if batches || engine.MeasureOf(n, measureTempWritten).GetValue() > 0 {
			engine.Warn(n, dbselectv1.PlanWarning_PLAN_WARNING_SPILL)
		}
	}
	for _, child := range n.GetChildren() {
		spills(child)
	}
}

// operation names a node as PostgreSQL's text plans do, which say in the name what the JSON spreads over keys:
// "Parallel Seq Scan", "Finalize GroupAggregate", "HashSetOp", and a ModifyTable by what it does, "Insert".
func operation(o engine.Object) string {
	name := o.String("Node Type")
	switch name {
	case "Aggregate":
		switch o.String("Strategy") {
		case "Sorted":
			name = "GroupAggregate"
		case "Hashed":
			name = "HashAggregate"
		case "Mixed":
			name = "MixedAggregate"
		}
		if mode := o.String("Partial Mode"); mode != "" && mode != "Simple" {
			name = mode + " " + name
		}
	case "SetOp":
		if o.String("Strategy") == "Hashed" {
			name = "HashSetOp"
		}
	case "ModifyTable":
		if does := o.String("Operation"); does != "" {
			name = does
		}
	}
	if aware, _ := o.Get("Parallel Aware").(bool); aware {
		name = "Parallel " + name
	}
	return name
}

// flow is how a node hands its rows on: a sort, a hash, a hashed or plain aggregate, and a bitmap heap scan's
// bitmaps read all of their input whatever stops the node later.
func flow(n *dbselectv1.PlanNode) engine.Flow {
	name := strings.TrimPrefix(n.GetOperation(), "Parallel ")
	switch {
	case name == "Limit":
		return engine.Limits
	case name == "Sort", name == "Hash", name == "Bitmap Heap Scan", name == "HashSetOp":
		return engine.Blocks
	case strings.HasSuffix(name, "Aggregate") && !strings.HasSuffix(name, "GroupAggregate"):
		return engine.Blocks
	}
	return engine.Streams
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

// explainOptions are what PostgreSQL's EXPLAIN takes in parentheses, which tells a list of them from a query in
// parentheses.
var explainOptions = []string{"ANALYZE", "ANALYSE", "VERBOSE", "COSTS", "SETTINGS", "GENERIC_PLAN", "BUFFERS", "SERIALIZE", "WAL", "TIMING", "SUMMARY", "MEMORY", "FORMAT"}

// typedExplain reads a statement typed as an EXPLAIN whose plan is drawn, as the statement to send: PostgreSQL's
// with FORMAT JSON added to the options it wrote, CockroachDB's EXPLAIN and EXPLAIN ANALYZE as they are. The
// first head characters of typed hold added more than what was written. ok is false for any other statement:
// one that is no EXPLAIN, PostgreSQL's that names a FORMAT, and CockroachDB's with an option but VERBOSE.
func (d *DB) typedExplain(sql string) (typed string, head, added int, ok bool) {
	lead, rest := sqlsplit.CutLead(sql, sqlsplit.PostgreSQL, "EXPLAIN")
	if len(lead) == 0 {
		return "", 0, 0, false
	}
	if d.cockroach {
		_, rest = sqlsplit.CutLead(rest, sqlsplit.PostgreSQL, "ANALYZE", "ANALYSE")
		inside, after, listed := sqlsplit.CutParens(rest, sqlsplit.PostgreSQL)
		if listed && strings.EqualFold(strings.TrimSpace(inside), "VERBOSE") {
			rest, listed = after, false
		}
		if listed || strings.TrimSpace(rest) == "" {
			return "", 0, 0, false
		}
		return sql, 0, 0, true
	}
	var options []string
	if inside, after, listed := sqlsplit.CutParens(rest, sqlsplit.PostgreSQL); listed {
		for option := range strings.SplitSeq(inside, ",") {
			name, _ := sqlsplit.CutLead(option, sqlsplit.PostgreSQL, explainOptions...)
			if len(name) == 0 || name[0] == "FORMAT" {
				options = nil
				break
			}
			options = append(options, strings.TrimSpace(option))
		}
		switch query, _ := sqlsplit.CutLead(inside, sqlsplit.PostgreSQL, "SELECT", "VALUES", "WITH", "TABLE"); {
		case options != nil:
			rest = after
		case len(query) == 0:
			return "", 0, 0, false
		}
	} else {
		options, rest = sqlsplit.CutLead(rest, sqlsplit.PostgreSQL, "ANALYZE", "ANALYSE", "VERBOSE")
	}
	rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
	if rest == "" {
		return "", 0, 0, false
	}
	explain := "EXPLAIN (" + strings.Join(append(options, "FORMAT JSON"), ", ") + ") "
	head = utf8.RuneCountInString(explain)
	return explain + rest, head, head - (utf8.RuneCountInString(sql) - utf8.RuneCountInString(rest)), true
}
