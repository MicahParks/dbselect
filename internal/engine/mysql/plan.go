package mysql

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func (*DB) Explains() {}

// explain is MySQL's EXPLAIN FORMAT=TREE, or EXPLAIN ANALYZE, which prints the same tree with what each node did
// (8.0.18 and later); MariaDB's EXPLAIN FORMAT=JSON, or ANALYZE FORMAT=JSON. ANALYZE runs the statement, in a
// transaction rolled back after.
func (d *DB) explain(ctx context.Context, conn *sql.Conn, query string, args []any, analyze bool) (*dbselectv1.Plan, error) {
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
	read := func() error { return sqldb.Query(ctx, conn, true, prefix+query, args, sqldb.OneText(&text)) }
	var err error
	if analyze {
		err = d.RolledBack(ctx, conn, read)
	} else {
		err = read()
	}
	if err != nil {
		return nil, err
	}
	switch {
	case mariadb && analyze:
		return mariadbPlan(text, pageSize(ctx, conn))
	case mariadb:
		return mariadbPlan(text, 0)
	}
	return treePlan(text)
}

// pageSize is an InnoDB page in bytes, which MariaDB's ANALYZE counts its reads in. A server without InnoDB has
// none, and no engine stats to scale by one.
func pageSize(ctx context.Context, conn *sql.Conn) float64 {
	var size float64
	_ = conn.QueryRowContext(ctx, "SELECT @@innodb_page_size").Scan(&size)
	return size
}

// planOf reads a statement typed as an EXPLAIN that answers one value the tree is read from: MySQL's EXPLAIN
// ANALYZE and EXPLAIN FORMAT=TREE, and MariaDB's ANALYZE FORMAT=JSON and EXPLAIN FORMAT=JSON. Any other, an
// EXPLAIN in another format and MariaDB's ANALYZE TABLE among them, answers its rows.
func (d *DB) planOf(query string) sqldb.PlanReader {
	lead, rest := sqlsplit.CutLead(query, sqlsplit.MySQL, "EXPLAIN", "ANALYZE")
	format, rest := explainFormat(rest)
	if strings.TrimSpace(rest) == "" {
		return nil
	}
	if d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		switch {
		case format != "JSON":
			return nil
		case slices.Equal(lead, []string{"ANALYZE"}):
			return func(ctx context.Context, conn *sql.Conn, text string) (*dbselectv1.Plan, error) {
				return mariadbPlan(text, pageSize(ctx, conn))
			}
		case slices.Equal(lead, []string{"EXPLAIN"}):
			return func(_ context.Context, _ *sql.Conn, text string) (*dbselectv1.Plan, error) {
				return mariadbPlan(text, 0)
			}
		}
		return nil
	}
	tree := format == "TREE" && slices.Equal(lead, []string{"EXPLAIN"}) ||
		(format == "" || format == "TREE") && slices.Equal(lead, []string{"EXPLAIN", "ANALYZE"})
	if !tree {
		return nil
	}
	return func(_ context.Context, _ *sql.Conn, text string) (*dbselectv1.Plan, error) {
		// A session whose explain_format is JSON prints no tree: its text is shown as it came.
		if strings.HasPrefix(strings.TrimSpace(text), "{") {
			return dbselectv1.Plan_builder{Raw: proto.String(text)}.Build(), nil
		}
		return treePlan(text)
	}
}

// explainFormat cuts a FORMAT = name from the start of sql: the name in upper case, and what follows it.
func explainFormat(sql string) (name, rest string) {
	lead, after := sqlsplit.CutLead(sql, sqlsplit.MySQL, "FORMAT")
	after = strings.TrimLeftFunc(after, unicode.IsSpace)
	if len(lead) != 1 || !strings.HasPrefix(after, "=") {
		return "", sql
	}
	names, after := sqlsplit.CutLead(after[1:], sqlsplit.MySQL, "TREE", "JSON", "TRADITIONAL")
	if len(names) != 1 {
		return "", sql
	}
	return names[0], after
}

var (
	// actualRe and costRe end a line of the tree: what the node did, and what the optimizer expected of it.
	actualRe = regexp.MustCompile(`\s*\((?:actual time=[\d.e+-]+\.\.([\d.e+-]+) rows=([\d.e+-]+) loops=([\d.e+-]+)|never executed)\)$`)
	costRe   = regexp.MustCompile(`\s*\(cost=(?:[\d.e+-]+\.\.)?([\d.e+-]+) rows=([\d.e+-]+)\)$`)
	onRe     = regexp.MustCompile(`^(.+?) on (\S+)(?: (.*))?$`)
)

// escaped is MariaDB's JSON with every backslash that begins no escape of JSON's doubled: it writes a string of the
// statement's within one of JSON's as SQL has it, \' and all.
func escaped(text string) []byte {
	out := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		out = append(out, text[i])
		if text[i] != '\\' {
			continue
		}
		if i+1 == len(text) || !strings.ContainsRune(`"\/bfnrtu`, rune(text[i+1])) {
			out = append(out, '\\')
			continue
		}
		i++
		out = append(out, text[i])
	}
	return out
}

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
		treeMisestimates(root)
	}
	return plan, nil
}

// treeMisestimates marks an analyzed tree's misestimates. A Limit above a sort prints no estimate: its count stands
// in for one meanwhile, so a limit it reached excuses the nodes under it that stopped short.
func treeMisestimates(root *dbselectv1.PlanNode) {
	var stood []*dbselectv1.PlanNode
	var stand func(n *dbselectv1.PlanNode)
	stand = func(n *dbselectv1.PlanNode) {
		if count, ok := limitCount(n); ok && !n.HasEstimatedRows() {
			n.SetEstimatedRows(count)
			stood = append(stood, n)
		}
		for _, c := range n.GetChildren() {
			stand(c)
		}
	}
	stand(root)
	engine.WarnMisestimates(root, treeFlow)
	for _, n := range stood {
		n.ClearEstimatedRows()
	}
}

// limitCount is the rows a Limit lets through: "3 row(s)", or "2/3 row(s)" after an offset.
func limitCount(n *dbselectv1.PlanNode) (float64, bool) {
	if op := n.GetOperation(); op != "Limit" && op != "Limit/Offset" {
		return 0, false
	}
	count, _, _ := strings.Cut(strings.TrimSuffix(n.GetDetail(), " row(s)"), "/")
	v, err := strconv.ParseFloat(count, 64)
	return v, err == nil
}

// treeFlow is how a node of the tree hands on its rows: a sort, an aggregate without groups, a temporary table, a
// hash join's build side, and a materialized table read all of their input first.
func treeFlow(n *dbselectv1.PlanNode) engine.Flow {
	op := n.GetOperation()
	switch {
	case op == "Limit", op == "Limit/Offset":
		return engine.Limits
	case strings.HasPrefix(op, "Sort"), op == "Aggregate", op == "Aggregate using temporary table", op == "Hash",
		strings.HasPrefix(op, "Materialize"), strings.HasPrefix(op, "Temporary table"), strings.Contains(op, "with buffering"):
		return engine.Blocks
	}
	return engine.Streams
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
// temporary table, which holds a nested loop of tables. Where ANALYZE ran it, an InnoDB page is pageSize bytes.
func mariadbPlan(text string, pageSize float64) (*dbselectv1.Plan, error) {
	v, err := engine.DecodeOrdered(escaped(text))
	if err != nil {
		return nil, err
	}
	top, _ := v.(engine.Object)
	block, _ := top.Get("query_block").(engine.Object)
	if block == nil {
		return nil, errors.New("the plan has no query_block")
	}
	root := mariadbNode("query_block", block, pageSize)
	plan := dbselectv1.Plan_builder{Root: root, Raw: proto.String(text)}.Build()
	if optimization, ok := top.Get("query_optimization").(engine.Object); ok {
		if ms, ok := optimization.Number("r_total_time_ms"); ok {
			plan.SetPlanningMillis(ms)
		}
	}
	if ms, ok := block.Number("r_total_time_ms"); ok {
		plan.SetExecutionMillis(ms)
		engine.WarnReads(root)
		mariadbMisestimates(root)
	}
	return plan, nil
}

// mariadbMisestimates marks the tables that returned ten times or more the rows estimated. The JSON shows no
// LIMIT, which stops a table short, so fewer rows than estimated are no sign of one.
func mariadbMisestimates(root *dbselectv1.PlanNode) {
	engine.WarnMisestimates(root, func(*dbselectv1.PlanNode) engine.Flow { return engine.Streams })
	var unmark func(n *dbselectv1.PlanNode)
	unmark = func(n *dbselectv1.PlanNode) {
		if n.GetActualRows() < n.GetEstimatedRows() {
			n.SetWarnings(slices.DeleteFunc(n.GetWarnings(), func(w dbselectv1.PlanWarning) bool {
				return w == dbselectv1.PlanWarning_PLAN_WARNING_MISESTIMATE
			}))
		}
		for _, c := range n.GetChildren() {
			unmark(c)
		}
	}
	unmark(root)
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
// counters, its r_ keys, are a node's fields and measures, or stay in the raw plan.
var mariadbOwn = map[string]bool{
	"table_name": true, "access_type": true, "key": true, "rows": true, "cost": true, "select_id": true,
	"loops": true, "key_length": true,
}

func mariadbNode(key string, o engine.Object, pageSize float64) *dbselectv1.PlanNode {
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
	n.SetMeasures(mariadbMeasures(o, pageSize))
	if passes, _ := o.Number("r_sort_passes"); passes > 0 {
		engine.Warn(n, dbselectv1.PlanWarning_PLAN_WARNING_SPILL)
	}
	var props []*dbselectv1.PlanProperty
	var children []*dbselectv1.PlanNode
	for _, f := range o {
		switch v := f.Value.(type) {
		case engine.Object:
			if !strings.HasPrefix(f.Key, "r_") {
				children = append(children, mariadbNode(f.Key, v, pageSize))
			}
		case []any:
			if group := mariadbGroup(f.Key, v, pageSize); group != nil {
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

// mariadbMeasures are a node's own numbers: what a table's InnoDB pages were (r_engine_stats, 10.6 and later), and
// a filesort's buffer and the passes it merged from a temporary file.
func mariadbMeasures(o engine.Object, pageSize float64) []*dbselectv1.PlanMeasure {
	var measures []*dbselectv1.PlanMeasure
	add := func(name string, unit dbselectv1.PlanUnit, value float64) {
		if value > 0 {
			measures = append(measures, engine.Measure(name, unit, value))
		}
	}
	stats, _ := o.Get("r_engine_stats").(engine.Object)
	accessed, _ := stats.Number("pages_accessed")
	read, _ := stats.Number("pages_read_count")
	prefetched, _ := stats.Number("pages_prefetch_read_count")
	updated, _ := stats.Number("pages_updated")
	readMillis, _ := stats.Number("pages_read_time_ms")
	add(engine.MeasureRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, accessed*pageSize)
	// A page read ahead may go unused, so the reads can outnumber the pages the table touched.
	add(engine.MeasureDiskRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, min(read+prefetched, accessed)*pageSize)
	add("Disk read time", dbselectv1.PlanUnit_PLAN_UNIT_MILLIS, readMillis)
	add("Changed", dbselectv1.PlanUnit_PLAN_UNIT_BYTES, updated*pageSize)
	add(engine.MeasureMemory, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, mariadbSize(o.Get("r_buffer_size")))
	passes, _ := o.Number("r_sort_passes")
	add("Sort passes", dbselectv1.PlanUnit_PLAN_UNIT_COUNT, passes)
	return measures
}

// sizeRe is a size as MariaDB prints one: bytes, else whole KB under 16 MB, else whole MB, "Kb" and "Mb" before
// 11.x's "KiB" and "MiB".
var sizeRe = regexp.MustCompile(`^(\d+)(?:(K|M|G)(?:b|iB))?$`)

// mariadbSize is a size MariaDB printed in bytes, zero where it printed none.
func mariadbSize(v any) float64 {
	text, ok := v.(string)
	if !ok {
		return 0
	}
	m := sizeRe.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	return number(m[1]) * map[string]float64{"": 1, "K": 1 << 10, "M": 1 << 20, "G": 1 << 30}[m[2]]
}

// mariadbGroup is an array of operations, as a nested loop's tables or a union's query blocks, as one node; nil
// for an array of values.
func mariadbGroup(key string, items []any, pageSize float64) *dbselectv1.PlanNode {
	var children []*dbselectv1.PlanNode
	for _, item := range items {
		o, ok := item.(engine.Object)
		if !ok {
			return nil
		}
		if len(o) == 1 {
			if inner, ok := o[0].Value.(engine.Object); ok {
				children = append(children, mariadbNode(o[0].Key, inner, pageSize))
				continue
			}
		}
		children = append(children, mariadbNode(key, o, pageSize))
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
