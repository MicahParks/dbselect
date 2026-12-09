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
func (d *DB) explain(ctx context.Context, conn *sql.Conn, query string, analyze bool) (*dbselectv1.Plan, error) {
	var plans []string
	read := func(on, off string) error {
		if _, err := conn.ExecContext(ctx, on); err != nil {
			return err
		}
		defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), off) }()
		var err error
		plans, err = showplans(ctx, conn, query)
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

// showplans runs query and keeps the plan of each statement in it, passing over the rows it returns.
func showplans(ctx context.Context, conn *sql.Conn, query string) ([]string, error) {
	rows, err := conn.QueryContext(ctx, query)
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
				n.SetChildren(append(n.GetChildren(), relOp(op)))
			}
			statements = append(statements, n)
			if v, ok := qp.number("CompileTime"); ok {
				compiled += v
			}
			for _, stats := range qp.find("QueryTimeStats", "RelOp") {
				if v, ok := stats.number("ElapsedTime"); ok {
					elapsed, timed = elapsed+v, true
				}
			}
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
	return plan, nil
}

// relOp is one operator. Its counters are per thread: rows and executions add up, and elapsed time is the
// slowest thread's.
func relOp(op *element) *dbselectv1.PlanNode {
	n := dbselectv1.PlanNode_builder{Operation: proto.String(op.attrs["PhysicalOp"])}.Build()
	var detail []string
	if logical := op.attrs["LogicalOp"]; logical != "" && logical != op.attrs["PhysicalOp"] {
		detail = append(detail, strings.ToLower(logical))
	}
	var props []*dbselectv1.PlanProperty
	for _, operator := range op.children {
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
	n.SetProperties(props)
	if v, ok := op.number("EstimateRows"); ok {
		n.SetEstimatedRows(v)
	}
	if v, ok := op.number("EstimatedTotalSubtreeCost"); ok {
		n.SetCost(v)
	}
	var rows, executions, elapsed float64
	var counted bool
	for _, thread := range op.find("RunTimeCountersPerThread", "RelOp") {
		counted = true
		r, _ := thread.number("ActualRows")
		e, _ := thread.number("ActualExecutions")
		ms, _ := thread.number("ActualElapsedms")
		rows, executions, elapsed = rows+r, executions+e, max(elapsed, ms)
	}
	if counted {
		n.SetLoops(executions)
		n.SetActualRows(engine.PerLoop(rows, executions))
		n.SetActualMillis(engine.PerLoop(elapsed, executions))
	}
	for _, child := range op.find("RelOp", "RelOp") {
		n.SetChildren(append(n.GetChildren(), relOp(child)))
	}
	return n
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
	parts := slices.DeleteFunc([]string{unbracket(ref.attrs["Alias"]), unbracket(ref.attrs["Column"])}, func(s string) bool { return s == "" })
	if len(parts) == 2 {
		return parts[0] + "." + parts[1]
	}
	return strings.Join(parts, "")
}

func unbracket(s string) string {
	return strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
}
