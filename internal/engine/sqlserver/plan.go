package sqlserver

import (
	"context"
	"database/sql"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// showplanColumn names the result set that carries a statement's plan.
const showplanColumn = "Microsoft SQL Server 2005 XML Showplan"

func (*DB) Explains() {}

// explain reads SQL Server's showplan XML: SHOWPLAN_XML compiles the statement without running it, and STATISTICS
// XML runs it, in a transaction rolled back after, and adds what each operator did.
func (d *DB) explain(ctx context.Context, conn *sql.Conn, query string, args []any, analyze bool) (*dbselectv1.Plan, error) {
	if !analyze {
		// SHOWPLAN_XML plans a batch, and a statement with parameters is sent as a procedure's call.
		query, args = declared(query, args), nil
	}
	var plans []string
	read := func(on, off string) error {
		if _, err := conn.ExecContext(ctx, on); err != nil {
			return err
		}
		defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), off) }()
		var err error
		plans, err = showplans(ctx, conn, query, args)
		return err
	}
	var err error
	if analyze {
		err = d.RolledBack(ctx, conn, func() error { return read("SET STATISTICS XML ON", "SET STATISTICS XML OFF") })
	} else {
		err = read("SET SHOWPLAN_XML ON", "SET SHOWPLAN_XML OFF")
	}
	if err != nil {
		return nil, err
	}
	return planOf(plans)
}

// declared is query as a batch that declares its parameters, with no value: its plan is one for any.
func declared(query string, args []any) string {
	if len(args) == 0 {
		return query
	}
	var types []string
	for _, arg := range args {
		named, ok := arg.(sql.NamedArg)
		if !ok {
			continue
		}
		as := "nvarchar(4000)"
		switch named.Value.(type) {
		case int64:
			as = "bigint"
		case float64:
			as = "float"
		case bool:
			as = "bit"
		}
		types = append(types, "@"+named.Name+" "+as)
	}
	// On the query's own line, so that a refusal's line is the query's.
	return "DECLARE " + strings.Join(types, ", ") + "; " + query
}

// showplans runs query and keeps the plan of each statement in it, passing over the rows it returns.
func showplans(ctx context.Context, conn *sql.Conn, query string, args []any) ([]string, error) {
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for {
		columns, err := rows.Columns()
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			if len(columns) == 1 && columns[0] == showplanColumn {
				var text string
				if err := rows.Scan(&text); err != nil {
					return nil, err
				}
				out = append(out, text)
			}
		}
		if !rows.NextResultSet() {
			break
		}
	}
	return out, rows.Err()
}

// element is one XML element of a showplan, by its local name.
type element struct {
	name     string
	attrs    map[string]string
	children []*element
}

func parse(text string) (*element, error) {
	dec := xml.NewDecoder(strings.NewReader(text))
	root := &element{}
	stack := []*element{root}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read the plan: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			e := &element{name: t.Name.Local, attrs: make(map[string]string, len(t.Attr))}
			for _, a := range t.Attr {
				e.attrs[a.Name.Local] = a.Value
			}
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, e)
			stack = append(stack, e)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		}
	}
	return root, nil
}

// find is every element named name under e, not looking inside one it found, nor inside one named stop.
func (e *element) find(name, stop string) []*element {
	var out []*element
	for _, c := range e.children {
		switch c.name {
		case name:
			out = append(out, c)
		case stop:
		default:
			out = append(out, c.find(name, stop)...)
		}
	}
	return out
}

func (e *element) number(attr string) (float64, bool) {
	v, ok := e.attrs[attr]
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	return f, err == nil
}

// sum is the attributes' numbers added up, one absent counting as zero.
func (e *element) sum(attrs ...string) float64 {
	var total float64
	for _, attr := range attrs {
		v, _ := e.number(attr)
		total += v
	}
	return total
}

// planOf is a statement's plans as one tree: a node a statement, under one for the batch when there are several.
func planOf(texts []string) (*dbselectv1.Plan, error) {
	plan := dbselectv1.Plan_builder{Raw: proto.String(strings.Join(texts, "\n"))}.Build()
	var statements []*dbselectv1.PlanNode
	var compiled, elapsed float64
	var timed bool
	for _, text := range texts {
		root, err := parse(text)
		if err != nil {
			return nil, err
		}
		for _, stmt := range root.find("StmtSimple", "") {
			queryPlans := stmt.find("QueryPlan", "RelOp")
			if len(queryPlans) == 0 {
				continue
			}
			qp := queryPlans[0]
			n := dbselectv1.PlanNode_builder{Operation: proto.String(stmt.attrs["StatementType"])}.Build()
			if v, ok := stmt.number("StatementEstRows"); ok {
				n.SetEstimatedRows(v)
			}
			if v, ok := stmt.number("StatementSubTreeCost"); ok {
				n.SetCost(v)
			}
			for _, op := range qp.find("RelOp", "") {
				child, _ := relOp(op)
				n.SetChildren(append(n.GetChildren(), child))
			}
			if v, ok := qp.number("CompileTime"); ok {
				compiled += v
			}
			stats := qp.find("QueryTimeStats", "RelOp")
			for _, s := range stats {
				if v, ok := s.number("ElapsedTime"); ok {
					elapsed, timed = elapsed+v, true
				}
			}
			statement(n, qp, len(stats) > 0)
			statements = append(statements, n)
		}
	}
	switch len(statements) {
	case 0:
		return nil, errors.New("SQL Server returned no plan for the statement")
	case 1:
		plan.SetRoot(statements[0])
	default:
		plan.SetRoot(dbselectv1.PlanNode_builder{Operation: proto.String("Batch"), Children: statements}.Build())
	}
	plan.SetPlanningMillis(compiled)
	if timed {
		plan.SetExecutionMillis(elapsed)
	}
	engine.WarnReads(plan.GetRoot())
	return plan, nil
}

// pageSize is SQL Server's page, in which it counts reads and what a spill wrote.
const pageSize = 8192

// statement puts what the query plan says of the whole statement on its node: its warnings, and once it ran, its
// memory grant, and the rows each operator returned against its estimate.
func statement(n *dbselectv1.PlanNode, qp *element, ran bool) {
	var props []*dbselectv1.PlanProperty
	for _, c := range qp.children {
		switch c.name {
		case "Warnings":
			warned, _ := warnings(c)
			props = append(props, warned...)
		case "UnmatchedIndexes":
			var indexes []string
			for _, o := range c.find("Object", "") {
				indexes = append(indexes, unbracket(o.attrs["Table"])+"."+unbracket(o.attrs["Index"]))
			}
			props = append(props, engine.Property("Warning", "Unmatched indexes: "+strings.Join(indexes, ", ")))
		}
	}
	n.SetProperties(props)
	if !ran {
		return
	}
	for _, grant := range qp.find("MemoryGrantInfo", "RelOp") {
		var measures []*dbselectv1.PlanMeasure
		// GrantWaitTime is in seconds, the rest in KB.
		for _, m := range []struct {
			attr, name string
			unit       dbselectv1.PlanUnit
			scale      float64
		}{
			{"GrantedMemory", "Memory grant", dbselectv1.PlanUnit_PLAN_UNIT_BYTES, 1024},
			{"MaxUsedMemory", "Memory grant used", dbselectv1.PlanUnit_PLAN_UNIT_BYTES, 1024},
			{"GrantWaitTime", "Memory grant wait", dbselectv1.PlanUnit_PLAN_UNIT_MILLIS, 1000},
		} {
			if v, _ := grant.number(m.attr); v > 0 {
				measures = append(measures, engine.Measure(m.name, m.unit, v*m.scale))
			}
		}
		n.SetMeasures(measures)
	}
	engine.WarnMisestimates(n, flow)
}

// flow is how an operator hands on its rows. A hash join reads its build input whole but streams its probe input,
// which a TOP above it stops: it streams, so a probe input the TOP cut short is not taken for a misestimate.
func flow(n *dbselectv1.PlanNode) engine.Flow {
	switch op, logical := n.GetOperation(), n.GetDetail(); {
	case op == "Top":
		return engine.Limits
	case op == "Sort", op == "Batch Hash Table Build",
		op == "Hash Match" && (logical == "aggregate" || logical == "partial aggregate"),
		strings.HasPrefix(logical, "eager spool"):
		return engine.Blocks
	}
	return engine.Streams
}

// spill is what an operator's warnings say it wrote to tempdb.
type spill struct {
	spilled bool
	// pages written to tempdb, and the KB of memory the operator used before it spilled.
	written, memory float64
}

// warnings reads a Warnings element: each warning as a property, and the spill it reports.
func warnings(w *element) ([]*dbselectv1.PlanProperty, spill) {
	var props []*dbselectv1.PlanProperty
	var s spill
	if truth(w.attrs["NoJoinPredicate"]) {
		props = append(props, engine.Property("Warning", "No join predicate"))
	}
	for _, c := range w.children {
		switch c.name {
		case "SpillToTempDb":
			s.spilled = true
			detail := "level " + c.attrs["SpillLevel"]
			if threads := c.attrs["SpilledThreadCount"]; threads != "" && threads != "1" {
				detail += ", " + threads + " threads"
			}
			props = append(props, engine.Property("Spill", detail))
		case "SpillOccurred":
			s.spilled = s.spilled || truth(c.attrs["Detail"])
		case "SortSpillDetails", "HashSpillDetails", "ExchangeSpillDetails":
			s.spilled = true
			written, _ := c.number("WritesToTempDb")
			used, _ := c.number("UsedMemoryKb")
			s.written, s.memory = s.written+written, s.memory+used
		case "ColumnsWithNoStatistics", "ColumnsWithStaleStatistics":
			var columns []string
			for _, ref := range c.find("ColumnReference", "") {
				columns = append(columns, unbracket(ref.attrs["Table"])+"."+ref.attrs["Column"])
			}
			what := "no"
			if c.name == "ColumnsWithStaleStatistics" {
				what = "stale"
			}
			props = append(props, engine.Property("Warning", "Columns with "+what+" statistics: "+strings.Join(columns, ", ")))
		case "PlanAffectingConvert":
			props = append(props, engine.Property("Warning", "Type conversion may affect the "+strings.ToLower(c.attrs["ConvertIssue"])+": "+c.attrs["Expression"]))
		case "MemoryGrantWarning":
			props = append(props, engine.Property("Warning", fmt.Sprintf("%s: %s KB requested, %s KB granted, %s KB used",
				c.attrs["GrantWarningKind"], c.attrs["RequestedMemory"], c.attrs["GrantedMemory"], c.attrs["MaxUsedMemory"])))
		case "Wait":
			props = append(props, engine.Property("Warning", "Waited "+c.attrs["WaitTime"]+" s for "+strings.ToLower(c.attrs["WaitType"])))
		}
	}
	return props, s
}

func truth(v string) bool {
	return v == "1" || v == "true"
}

// relOp is one operator and the milliseconds it and its children took. Its counters are per thread: rows,
// executions, reads, and memory add up, and elapsed time is the slowest thread's, of the operator and its children
// in row mode and of the operator alone in batch mode, which this adds its children's to.
func relOp(op *element) (*dbselectv1.PlanNode, float64) {
	n := dbselectv1.PlanNode_builder{Operation: proto.String(op.attrs["PhysicalOp"])}.Build()
	var detail []string
	if logical := op.attrs["LogicalOp"]; logical != "" && logical != op.attrs["PhysicalOp"] {
		detail = append(detail, strings.ToLower(logical))
	}
	var props []*dbselectv1.PlanProperty
	var spilled spill
	for _, operator := range op.children {
		if operator.name == "Warnings" {
			var warned []*dbselectv1.PlanProperty
			warned, spilled = warnings(operator)
			props = append(props, warned...)
			continue
		}
		for _, c := range operator.children {
			switch c.name {
			case "Object":
				relation := unbracket(c.attrs["Table"])
				if alias := unbracket(c.attrs["Alias"]); alias != "" && alias != relation {
					relation += " " + alias
				}
				n.SetRelation(relation)
				if index := unbracket(c.attrs["Index"]); index != "" {
					detail = append(detail, "using "+index)
				}
			case "Predicate":
				for _, s := range c.find("ScalarOperator", "ScalarOperator") {
					props = append(props, engine.Property("Predicate", s.attrs["ScalarString"]))
				}
			case "SeekPredicates":
				props = append(props, engine.Property("Seek", seek(c)))
			case "OrderBy", "GroupBy":
				var columns []string
				for _, ref := range c.find("ColumnReference", "") {
					columns = append(columns, columnRef(ref))
				}
				name := "Order by"
				if c.name == "GroupBy" {
					name = "Group by"
				}
				props = append(props, engine.Property(name, strings.Join(columns, ", ")))
			}
		}
	}
	n.SetDetail(strings.Join(detail, " "))
	if v, ok := op.number("EstimateRows"); ok {
		n.SetEstimatedRows(v)
	}
	if v, ok := op.number("EstimatedTotalSubtreeCost"); ok {
		n.SetCost(v)
	}
	var children float64
	for _, child := range op.find("RelOp", "RelOp") {
		c, ms := relOp(child)
		n.SetChildren(append(n.GetChildren(), c))
		children += ms
	}
	threads := op.find("RunTimeCountersPerThread", "RelOp")
	if len(threads) == 0 {
		n.SetProperties(props)
		return n, children
	}
	var rows, executions, elapsed, most, reads, fromDisk, used float64
	var ran int
	batch := true
	for _, thread := range threads {
		r, _ := thread.number("ActualRows")
		e, _ := thread.number("ActualExecutions")
		ms, _ := thread.number("ActualElapsedms")
		rows, executions, elapsed = rows+r, executions+e, max(elapsed, ms)
		if e > 0 {
			ran, most = ran+1, max(most, e)
		}
		reads += thread.sum("ActualLogicalReads", "ActualLobLogicalReads")
		fromDisk += thread.sum("ActualPhysicalReads", "ActualReadAheads", "ActualLobPhysicalReads", "ActualLobReadAheads")
		used += thread.sum("UsedMemoryGrant")
		batch = batch && thread.attrs["ActualExecutionMode"] == "Batch"
	}
	if batch {
		elapsed += children
	}
	// A parallel operator the plan expects to run once runs once on each thread, its estimate the rows of all of
	// them: it ran once.
	loops := executions
	if rebinds, _ := op.number("EstimateRebinds"); ran > 1 && most == 1 && rebinds == 0 {
		if rewinds, _ := op.number("EstimateRewinds"); rewinds == 0 {
			loops = 1
		}
	}
	n.SetLoops(loops)
	n.SetActualRows(engine.PerLoop(rows, loops))
	n.SetActualMillis(engine.PerLoop(elapsed, loops))
	if ran > 1 {
		props = append(props, engine.Property("Threads", strconv.Itoa(ran)))
	}
	n.SetProperties(props)
	var measures []*dbselectv1.PlanMeasure
	// What a spilled operator reads is its spill, which Disk counts.
	if reads > 0 && !spilled.spilled {
		measures = append(measures, engine.Measure(engine.MeasureRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, reads*pageSize))
		// Read-ahead can fetch pages the operator never reads.
		if fromDisk = min(fromDisk, reads); fromDisk > 0 {
			measures = append(measures, engine.Measure(engine.MeasureDiskRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, fromDisk*pageSize))
		}
	}
	if used == 0 {
		used = spilled.memory
	}
	if used > 0 {
		measures = append(measures, engine.Measure(engine.MeasureMemory, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, used*1024))
	}
	if spilled.written > 0 {
		measures = append(measures, engine.Measure(engine.MeasureDisk, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, spilled.written*pageSize))
	}
	n.SetMeasures(measures)
	if spilled.spilled {
		engine.Warn(n, dbselectv1.PlanWarning_PLAN_WARNING_SPILL)
	}
	return n, elapsed
}

// comparisons are a seek range's ScanType as an operator.
var comparisons = map[string]string{"EQ": "=", "GT": ">", "GE": ">=", "LT": "<", "LE": "<="}

// seek writes an index seek's ranges as comparisons: a column, its operator, and the value it is held to.
func seek(predicates *element) string {
	var out []string
	for _, kind := range []string{"Prefix", "StartRange", "EndRange"} {
		for _, r := range predicates.find(kind, "") {
			var columns, values []string
			for _, ranges := range r.find("RangeColumns", "") {
				for _, ref := range ranges.find("ColumnReference", "") {
					columns = append(columns, columnRef(ref))
				}
			}
			for _, exprs := range r.find("RangeExpressions", "") {
				for _, s := range exprs.find("ScalarOperator", "ScalarOperator") {
					values = append(values, s.attrs["ScalarString"])
				}
			}
			op := comparisons[r.attrs["ScanType"]]
			if op == "" {
				op = r.attrs["ScanType"]
			}
			for i, c := range columns {
				if i < len(values) {
					out = append(out, c+" "+op+" "+values[i])
				}
			}
		}
	}
	return strings.Join(out, " AND ")
}

// columnRef names a column reference as table.column.
func columnRef(ref *element) string {
	parts := slices.DeleteFunc([]string{unbracket(ref.attrs["Alias"]), ref.attrs["Column"]}, func(s string) bool { return s == "" })
	if len(parts) == 2 {
		return parts[0] + "." + parts[1]
	}
	return strings.Join(parts, "")
}

// unbracket is the name of a table, an alias, or an index, which a plan writes in brackets. It writes a column's as it is.
func unbracket(s string) string {
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		return s
	}
	return strings.ReplaceAll(s[1:len(s)-1], "]]", "]")
}
