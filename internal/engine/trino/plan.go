package trino

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/trinodb/trino-go-client/trino"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Each prefix is a line of its own, so an error's column is the customer's statement's and its line one more.
const (
	explainPrefix = "EXPLAIN (FORMAT JSON)\n"
	analyzePrefix = "EXPLAIN ANALYZE\n"
)

// remoteSource is the operator that reads another fragment's output.
const remoteSource = "RemoteSource"

// explain is EXPLAIN as JSON: the plan's fragments, joined into one tree where one reads another, with the
// planner's estimates. ANALYZE runs the statement in a read-only transaction, since Trino takes back nothing a
// statement wrote, and reads the tree from Trino's text, the one form EXPLAIN ANALYZE has.
func (d *DB) explain(ctx context.Context, conn *sql.Conn, query string, args []any, analyze bool) (*dbselectv1.Plan, error) {
	var text string
	if !analyze {
		if err := conn.QueryRowContext(ctx, explainPrefix+query, args...).Scan(&text); err != nil {
			return nil, &prefixed{err: err, lines: 1}
		}
		return jsonPlan(text)
	}
	restore, err := readOnly(ctx, conn, "")
	if errors.Is(err, trino.ErrTransactionInProgress) {
		// A read-only session's statement is in its read-only transaction already.
		err = nil
	}
	defer func() { _ = restore(context.WithoutCancel(ctx)) }()
	if err != nil {
		return nil, err
	}
	if err := conn.QueryRowContext(ctx, analyzePrefix+query, args...).Scan(&text); err != nil {
		return nil, &prefixed{err: err, lines: 1}
	}
	return textPlan(text), nil
}

// jsonPlan reads EXPLAIN (FORMAT JSON): an object of fragments by id, each a tree of operators.
func jsonPlan(text string) (*dbselectv1.Plan, error) {
	decoded, err := engine.DecodeOrdered([]byte(text))
	if err != nil {
		return nil, err
	}
	fragments, ok := decoded.(engine.Object)
	if !ok || len(fragments) == 0 {
		return nil, errors.New("failed to read the plan: it has no fragments")
	}
	// The fragment no other reads is the statement's output.
	read := map[string]bool{}
	for _, f := range fragments {
		sources(f.Value, read)
	}
	root := fragments[0]
	for _, f := range fragments {
		if !read[f.Key] {
			root = f
			break
		}
	}
	return dbselectv1.Plan_builder{Root: jsonNode(root.Value, fragments, map[string]bool{root.Key: true}), Raw: new(text)}.Build(), nil
}

// sources collects the fragments a tree's remote sources read.
func sources(v any, into map[string]bool) {
	node, ok := v.(engine.Object)
	if !ok {
		return
	}
	if node.String("name") == remoteSource {
		descriptor, _ := node.Get("descriptor").(engine.Object)
		for _, id := range fragmentIDs(descriptor.String("sourceFragmentIds")) {
			into[id] = true
		}
	}
	children, _ := node.Get("children").([]any)
	for _, child := range children {
		sources(child, into)
	}
}

// fragmentIDs reads a remote source's fragments: "[1, 2]".
func fragmentIDs(list string) []string {
	var ids []string
	for id := range strings.SplitSeq(strings.Trim(strings.TrimSpace(list), "[]"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func jsonNode(v any, fragments engine.Object, seen map[string]bool) *dbselectv1.PlanNode {
	n, _ := v.(engine.Object)
	node := dbselectv1.PlanNode_builder{Operation: new(n.String("name"))}.Build()
	descriptor, _ := n.Get("descriptor").(engine.Object)
	var facts []string
	for _, f := range descriptor {
		value := engine.PlanText(f.Value)
		if f.Key == "table" {
			node.SetRelation(value)
			continue
		}
		if value != "" {
			facts = append(facts, f.Key+" = "+value)
		}
	}
	node.SetDetail(strings.Join(facts, ", "))

	// An operator that filters and projects as it scans has an estimate for each step: the last is its output's.
	if estimates, _ := n.Get("estimates").([]any); len(estimates) > 0 {
		if last, ok := estimates[len(estimates)-1].(engine.Object); ok {
			if rows, ok := last.Number("outputRowCount"); ok {
				node.SetEstimatedRows(rows)
			}
			if cost, ok := last.Number("cpuCost"); ok {
				node.SetCost(cost)
			}
			for _, key := range []string{"outputSizeInBytes", "memoryCost", "networkCost"} {
				if value, ok := last.Number(key); ok {
					node.SetProperties(append(node.GetProperties(), engine.Property(key, strconv.FormatFloat(value, 'f', -1, 64))))
				}
			}
		}
	}
	if outputs, _ := n.Get("outputs").([]any); len(outputs) > 0 {
		layout := make([]string, 0, len(outputs))
		for _, output := range outputs {
			if o, ok := output.(engine.Object); ok {
				layout = append(layout, o.String("name")+":"+o.String("type"))
			}
		}
		node.SetProperties(append(node.GetProperties(), engine.Property("Layout", strings.Join(layout, ", "))))
	}
	if details, _ := n.Get("details").([]any); len(details) > 0 {
		for _, detail := range details {
			name, value := fact(engine.PlanText(detail))
			node.SetProperties(append(node.GetProperties(), engine.Property(name, value)))
		}
	}

	children, _ := n.Get("children").([]any)
	for _, child := range children {
		node.SetChildren(append(node.GetChildren(), jsonNode(child, fragments, seen)))
	}
	if n.String("name") == remoteSource {
		for _, id := range fragmentIDs(descriptor.String("sourceFragmentIds")) {
			if fragment := fragments.Get(id); fragment != nil && !seen[id] {
				seen[id] = true
				node.SetChildren(append(node.GetChildren(), jsonNode(fragment, fragments, seen)))
			}
		}
	}
	return node
}

// fact divides one of an operator's lines into its name and its value: "count := count(*)", "Distribution: REPLICATED".
func fact(line string) (string, string) {
	for _, separator := range []string{" := ", ": ", " = "} {
		if name, value, found := strings.Cut(line, separator); found {
			return name, value
		}
	}
	return line, ""
}

var (
	fragmentHeader = regexp.MustCompile(`^Fragment (\d+) \[`)
	// timings is the line of EXPLAIN ANALYZE that follows the version's.
	timings = regexp.MustCompile(`Analysis: ([^,]+), Planning: ([^,]+), Execution: ([^,]+)`)
	// measured is an operator's line of what it did, and estimated a planner's estimate of what it would.
	measured  = regexp.MustCompile(`^CPU: \S+ \([^)]*\), Scheduled: (\S+) \([^)]*\).*Output: (\d+) rows?`)
	estimated = regexp.MustCompile(`\{rows: (\S+) \([^)]*\), cpu: ([^,]+),[^}]*\}$`)
)

// branch are the characters Trino draws a plan's tree with, before an operator's name; branchWidth is how many
// of them lead from a parent's column to its child's name.
const (
	branch      = " │├└─"
	branchWidth = 3
)

// textNode is an operator of Trino's text plan and the column its name starts at, which its children's branches
// are drawn from.
type textNode struct {
	node   *dbselectv1.PlanNode
	column int
	reads  []string
}

// textPlan reads EXPLAIN ANALYZE's text: the fragments, each an indented tree of operators with what each did.
// Text Trino draws another way is shown as it is, under one node.
func textPlan(text string) *dbselectv1.Plan {
	plan := dbselectv1.Plan_builder{Raw: new(text)}.Build()
	if m := timings.FindStringSubmatch(text); m != nil {
		plan.SetPlanningMillis(milliseconds(m[1]) + milliseconds(m[2]))
		plan.SetExecutionMillis(milliseconds(m[3]))
	}
	roots := map[string]*dbselectv1.PlanNode{}
	var order []string
	var nodes []*textNode
	read := map[string]bool{}

	var stack []*textNode
	fragment, inHeader := "", false
	for line := range strings.SplitSeq(text, "\n") {
		if m := fragmentHeader.FindStringSubmatch(line); m != nil {
			fragment, inHeader, stack = m[1], true, nil
			order = append(order, fragment)
			continue
		}
		if fragment == "" || strings.TrimSpace(line) == "" {
			continue
		}
		body := strings.TrimLeft(line, branch)
		column := utf8.RuneCountInString(line) - utf8.RuneCountInString(body)
		drawn := strings.Contains(line[:len(line)-len(body)], "─")
		switch {
		case inHeader:
			// A fragment's own lines end with its output's partitioning; its first operator follows.
			if strings.HasPrefix(body, "Output partitioning:") {
				inHeader = false
			}
		case len(stack) == 0 || drawn:
			n := &textNode{node: operator(body), column: column}
			if n.node.GetOperation() == remoteSource {
				n.reads = fragmentIDs(strings.TrimPrefix(n.node.GetDetail(), "sourceFragmentIds = "))
				for _, id := range n.reads {
					read[id] = true
				}
			}
			nodes = append(nodes, n)
			if len(stack) == 0 {
				roots[fragment] = n.node
				stack = []*textNode{n}
				continue
			}
			// A child's branch is drawn from under its parent's name.
			for len(stack) > 1 && stack[len(stack)-1].column > column-branchWidth {
				stack = stack[:len(stack)-1]
			}
			parent := stack[len(stack)-1].node
			parent.SetChildren(append(parent.GetChildren(), n.node))
			stack = append(stack, n)
		default:
			describeOperator(stack[len(stack)-1].node, body)
		}
	}

	for _, n := range nodes {
		for _, id := range n.reads {
			if root, ok := roots[id]; ok {
				n.node.SetChildren(append(n.node.GetChildren(), root))
			}
		}
	}
	for _, id := range order {
		if root, ok := roots[id]; ok && !read[id] {
			engine.WarnMisestimates(root, flow)
			plan.SetRoot(root)
			return plan
		}
	}
	plan.SetRoot(dbselectv1.PlanNode_builder{Operation: new("Query")}.Build())
	return plan
}

// flow is how an operator hands its rows on: a limit stops its input, and a sort, a top-N, an aggregate, and a
// window read all of theirs first.
func flow(n *dbselectv1.PlanNode) engine.Flow {
	name := n.GetOperation()
	switch {
	case strings.HasPrefix(name, "Limit"), name == "DistinctLimit":
		return engine.Limits
	case strings.HasPrefix(name, "TopN"), strings.HasSuffix(name, "Sort"), strings.HasPrefix(name, "Aggregate"), strings.HasPrefix(name, "Window"):
		return engine.Blocks
	}
	return engine.Streams
}

// operator reads an operator's own line: its name and what it holds in brackets, a scan's table apart.
func operator(line string) *dbselectv1.PlanNode {
	name, inside, found := strings.Cut(line, "[")
	node := dbselectv1.PlanNode_builder{Operation: new(strings.TrimSpace(name))}.Build()
	if !found {
		return node
	}
	inside = strings.TrimSuffix(strings.TrimSpace(inside), "]")
	if table, ok := strings.CutPrefix(inside, "table = "); ok {
		table, rest, _ := strings.Cut(table, ", ")
		node.SetRelation(table)
		inside = rest
	}
	node.SetDetail(inside)
	return node
}

// describeOperator adds one of the lines under an operator to it.
func describeOperator(node *dbselectv1.PlanNode, line string) {
	if m := measured.FindStringSubmatch(line); m != nil {
		rows, _ := strconv.ParseFloat(m[2], 64)
		node.SetActualMillis(milliseconds(m[1]))
		node.SetActualRows(rows)
		node.SetLoops(1)
	}
	if estimates, ok := strings.CutPrefix(line, "Estimates: "); ok {
		if m := estimated.FindStringSubmatch(estimates); m != nil {
			if rows, ok := quantity(m[1]); ok {
				node.SetEstimatedRows(rows)
			}
			if cost, ok := quantity(m[2]); ok {
				node.SetCost(cost)
			}
		}
	}
	name, value := fact(line)
	node.SetProperties(append(node.GetProperties(), engine.Property(name, value)))
}

// durations are Trino's units of time, in milliseconds.
var durations = []struct {
	unit string
	ms   float64
}{{"ns", 1e-6}, {"us", 1e-3}, {"μs", 1e-3}, {"ms", 1}, {"s", 1e3}, {"m", 6e4}, {"h", 3.6e6}, {"d", 8.64e7}}

// milliseconds reads a duration as Trino writes one: 1.76ms, 100.64us, 2.50m.
func milliseconds(s string) float64 {
	s = strings.TrimSpace(s)
	for _, d := range durations {
		if number, ok := strings.CutSuffix(s, d.unit); ok {
			if n, err := strconv.ParseFloat(number, 64); err == nil {
				return n * d.ms
			}
		}
	}
	return 0
}

// magnitudes are the letters Trino shortens a count with.
var magnitudes = map[byte]float64{'k': 1e3, 'K': 1e3, 'M': 1e6, 'B': 1e9, 'T': 1e12, 'Q': 1e15}

// quantity reads a count as Trino's text plan writes one: 1500, 6.18k, or ? where the planner has none.
func quantity(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "?" {
		return 0, false
	}
	scale := 1.0
	if m, ok := magnitudes[s[len(s)-1]]; ok {
		scale, s = m, s[:len(s)-1]
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return n * scale, true
}
