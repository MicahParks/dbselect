package mysql

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (*DB) Explains() {}

// explain is MySQL's EXPLAIN FORMAT=TREE, or EXPLAIN ANALYZE, which prints the same tree with what each node did
// (8.0.18 and later); MariaDB's EXPLAIN FORMAT=JSON, or ANALYZE FORMAT=JSON. ANALYZE runs the statement, in a
// transaction rolled back after.
func (d *DB) explain(ctx context.Context, conn *sql.Conn, query string, analyze bool) (*dbselectv1.Plan, error) {
	mariadb := d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB
	prefix := "EXPLAIN FORMAT=TREE "
	switch {
	case mariadb && analyze:
		prefix = "ANALYZE FORMAT=JSON "
	case mariadb:
		prefix = "EXPLAIN FORMAT=JSON "
	case analyze:
		prefix = "EXPLAIN ANALYZE "
	}
	var text string
	read := func() error { return conn.QueryRowContext(ctx, prefix+query).Scan(&text) }
	var err error
	if analyze {
		err = d.RolledBack(ctx, conn, read)
	} else {
		err = read()
	}
	if err != nil {
		return nil, err
	}
	if mariadb {
		return mariadbPlan(text)
	}
	return treePlan(text)
}

var (
	// actualRe and costRe end a line of the tree: what the node did, and what the optimizer expected of it.
	actualRe = regexp.MustCompile(`\s*\((?:actual time=[\d.e+-]+\.\.([\d.e+-]+) rows=([\d.e+-]+) loops=([\d.e+-]+)|never executed)\)$`)
	costRe   = regexp.MustCompile(`\s*\(cost=(?:[\d.e+-]+\.\.)?([\d.e+-]+) rows=([\d.e+-]+)\)$`)
	onRe     = regexp.MustCompile(`^(.+?) on (\S+)(?: (.*))?$`)
)

// treePlan reads MySQL's tree: a line a node, "-> " after four spaces a level. A first line without the arrow is the
// root alone: MySQL 8.0's "<not executable by iterator executor>", which 8.4 prints with one.
func treePlan(text string) (*dbselectv1.Plan, error) {
	var stack []*dbselectv1.PlanNode
	var root *dbselectv1.PlanNode
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if !strings.HasPrefix(trimmed, "-> ") {
			switch {
			case strings.TrimSpace(line) == "":
			case len(stack) == 0:
				root = treeNode(strings.TrimSpace(line))
				stack = []*dbselectv1.PlanNode{root}
			default:
				last := stack[len(stack)-1]
				last.SetDetail(strings.TrimSpace(last.GetDetail() + " " + strings.TrimSpace(line)))
			}
			continue
		}
		depth := (len(line) - len(trimmed)) / 4
		n := treeNode(strings.TrimPrefix(trimmed, "-> "))
		if depth == 0 || root == nil {
			if root != nil {
				return nil, errors.New("the plan has two roots")
			}
			root, stack = n, []*dbselectv1.PlanNode{n}
			continue
		}
		stack = stack[:min(depth, len(stack))]
		parent := stack[len(stack)-1]
		parent.SetChildren(append(parent.GetChildren(), n))
		stack = append(stack, n)
	}
	if root == nil {
		return nil, errors.New("the plan is empty")
	}
	plan := dbselectv1.Plan_builder{Root: root, Raw: proto.String(text)}.Build()
	if root.HasActualMillis() {
		plan.SetExecutionMillis(root.GetActualMillis() * root.GetLoops())
	}
	return plan, nil
}

func treeNode(text string) *dbselectv1.PlanNode {
	n := &dbselectv1.PlanNode{}
	if m := actualRe.FindStringSubmatchIndex(text); m != nil {
		if m[2] >= 0 {
			n.SetActualMillis(number(text[m[2]:m[3]]))
			n.SetActualRows(number(text[m[4]:m[5]]))
			n.SetLoops(number(text[m[6]:m[7]]))
		} else {
			n.SetLoops(0)
		}
		text = text[:m[0]]
	}
	if m := costRe.FindStringSubmatch(text); m != nil {
		n.SetCost(number(m[1]))
		n.SetEstimatedRows(number(m[2]))
		text = strings.TrimSuffix(text, m[0])
	}
	if op, rest, found := strings.Cut(text, ": "); found && !strings.ContainsAny(op, "(") && !strings.Contains(op, " on ") {
		n.SetOperation(op)
		n.SetDetail(rest)
		return n
	}
	if m := onRe.FindStringSubmatch(text); m != nil {
		n.SetOperation(m[1])
		n.SetRelation(m[2])
		n.SetDetail(m[3])
		return n
	}
	n.SetOperation(text)
	return n
}

func number(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

// mariadbPlan reads MariaDB's JSON, whose keys name the operations: a query block holds a filesort, which holds a
// temporary table, which holds a nested loop of tables.
func mariadbPlan(text string) (*dbselectv1.Plan, error) {
	v, err := engine.DecodeOrdered([]byte(text))
	if err != nil {
		return nil, err
	}
	top, _ := v.(engine.Object)
	block, _ := top.Get("query_block").(engine.Object)
	if block == nil {
		return nil, errors.New("the plan has no query_block")
	}
	plan := dbselectv1.Plan_builder{Root: mariadbNode("query_block", block), Raw: proto.String(text)}.Build()
	if optimization, ok := top.Get("query_optimization").(engine.Object); ok {
		if ms, ok := optimization.Number("r_total_time_ms"); ok {
			plan.SetPlanningMillis(ms)
		}
	}
	if ms, ok := block.Number("r_total_time_ms"); ok {
		plan.SetExecutionMillis(ms)
	}
	return plan, nil
}

// accesses names a table's access_type as MySQL's tree does.
var accesses = map[string]string{
	"ALL":         "Table scan",
	"index":       "Index scan",
	"range":       "Index range scan",
	"ref":         "Index lookup",
	"ref_or_null": "Index lookup",
	"eq_ref":      "Single-row index lookup",
	"const":       "Constant row",
	"system":      "Constant row",
	"fulltext":    "Full-text index search",
	"index_merge": "Index merge",
	"hash_ALL":    "Hash join scan",
}

// mariadbOwn are the keys a node's own fields hold, or that say nothing a reader of the plan needs. ANALYZE's
// other counters, its r_ keys, stay in the raw plan.
var mariadbOwn = map[string]bool{
	"table_name": true, "access_type": true, "key": true, "rows": true, "cost": true, "select_id": true,
	"loops": true, "key_length": true,
}

func mariadbNode(key string, o engine.Object) *dbselectv1.PlanNode {
	n := dbselectv1.PlanNode_builder{Operation: proto.String(humanize(key))}.Build()
	switch key {
	case "query_block":
		if id, ok := o.Number("select_id"); ok {
			n.SetOperation("Query block #" + strconv.FormatFloat(id, 'f', -1, 64))
		}
	case "table":
		access := o.String("access_type")
		if name, ok := accesses[access]; ok {
			access = name
		}
		n.SetOperation(access)
		n.SetRelation(o.String("table_name"))
		if index := o.String("key"); index != "" {
			n.SetDetail("using " + index)
		}
	}
	if v, ok := o.Number("rows"); ok {
		n.SetEstimatedRows(v)
	}
	if v, ok := o.Number("cost"); ok {
		n.SetCost(v)
	}
	if v, ok := o.Number("r_rows"); ok {
		n.SetActualRows(v)
	}
	loops, looped := o.Number("r_loops")
	if looped {
		n.SetLoops(loops)
	}
	total, timed := o.Number("r_total_time_ms")
	if !timed {
		table, inTable := o.Number("r_table_time_ms")
		other, inOther := o.Number("r_other_time_ms")
		total, timed = table+other, inTable || inOther
	}
	if timed {
		n.SetActualMillis(engine.PerLoop(total, loops))
	}
	var props []*dbselectv1.PlanProperty
	var children []*dbselectv1.PlanNode
	for _, f := range o {
		switch v := f.Value.(type) {
		case engine.Object:
			if !strings.HasPrefix(f.Key, "r_") {
				children = append(children, mariadbNode(f.Key, v))
			}
		case []any:
			if group := mariadbGroup(f.Key, v); group != nil {
				children = append(children, group)
				continue
			}
			props = append(props, engine.Property(f.Key, engine.PlanText(v)))
		default:
			if !mariadbOwn[f.Key] && !strings.HasPrefix(f.Key, "r_") {
				props = append(props, engine.Property(f.Key, engine.PlanText(v)))
			}
		}
	}
	n.SetProperties(props)
	n.SetChildren(children)
	return n
}

// mariadbGroup is an array of operations, as a nested loop's tables or a union's query blocks, as one node; nil
// for an array of values.
func mariadbGroup(key string, items []any) *dbselectv1.PlanNode {
	var children []*dbselectv1.PlanNode
	for _, item := range items {
		o, ok := item.(engine.Object)
		if !ok {
			return nil
		}
		if len(o) == 1 {
			if inner, ok := o[0].Value.(engine.Object); ok {
				children = append(children, mariadbNode(o[0].Key, inner))
				continue
			}
		}
		children = append(children, mariadbNode(key, o))
	}
	if len(children) == 0 {
		return nil
	}
	return dbselectv1.PlanNode_builder{Operation: proto.String(humanize(key)), Children: children}.Build()
}

// humanize writes a JSON key as an operation's name: temporary_table as "Temporary table".
func humanize(key string) string {
	words := strings.NewReplacer("_", " ", "-", " ").Replace(key)
	if words == "" {
		return words
	}
	return strings.ToUpper(words[:1]) + words[1:]
}
