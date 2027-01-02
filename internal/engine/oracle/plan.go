package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (*DB) Explains() {}

var errAnalyze = errors.New("ANALYZE runs a query or a write; Oracle commits any other statement as it runs")

// analyzable are the plans whose statement ANALYZE may run and take back.
var analyzable = []string{"SELECT STATEMENT", "INSERT STATEMENT", "UPDATE STATEMENT", "DELETE STATEMENT", "MERGE STATEMENT"}

// explained numbers each plan's STATEMENT_ID in PLAN_TABLE.
var explained atomic.Uint64

const (
	planTableSQL = `
SELECT id, NVL(parent_id, -1), operation, options, object_owner, object_name, object_alias, cardinality, cost, bytes,
       access_predicates, filter_predicates, partition_start, partition_stop
FROM sys.plan_table$ WHERE statement_id = :1 ORDER BY id`

	// The last run's counters, which STATISTICS_LEVEL = ALL keeps per operation. Elapsed time is microseconds;
	// it, the buffer gets, and the disk reads and writes take in the operation's children. Memory is a work area's
	// own, in bytes.
	statisticsSQL = `
SELECT id, NVL(parent_id, -1), operation, options, object_owner, object_name, object_alias, cardinality, cost, bytes,
       access_predicates, filter_predicates, partition_start, partition_stop,
       last_starts, last_output_rows, last_elapsed_time, last_cr_buffer_gets, last_cu_buffer_gets, last_disk_reads,
       last_disk_writes, last_memory_used, last_execution
FROM sys.v_$sql_plan_statistics_all WHERE sql_id = :1 AND child_number = :2 ORDER BY id`

	cursorSQL         = `SELECT prev_sql_id, prev_child_number FROM sys.v_$session WHERE sid = SYS_CONTEXT('USERENV', 'SID')`
	parametersSQL     = `SELECT name, value FROM sys.v_$parameter WHERE name IN ('statistics_level', 'db_block_size')`
	displaySQL        = `SELECT plan_table_output FROM TABLE(SYS.DBMS_XPLAN.DISPLAY('SYS.PLAN_TABLE$', :1, 'TYPICAL'))`
	displayCursorSQL  = `SELECT plan_table_output FROM TABLE(SYS.DBMS_XPLAN.DISPLAY_CURSOR(:1, :2, 'ALLSTATS LAST'))`
	explainStatement  = "EXPLAIN PLAN SET STATEMENT_ID = '%s' INTO sys.plan_table$ FOR "
	setStatisticsTo   = "ALTER SESSION SET STATISTICS_LEVEL = "
	allStatisticsKept = setStatisticsTo + "ALL"
)

// explain returns the statement's plan from EXPLAIN PLAN, inside a transaction rolled back after, as its rows in
// PLAN_TABLE are. With analyze the statement runs, after its plan says it is a query or a write, under
// STATISTICS_LEVEL = ALL, and its cursor's counters are the plan; the rollback takes it back.
func (d *DB) explain(ctx context.Context, conn *sql.Conn, query string, args []any, analyze bool) (*dbselectv1.Plan, error) {
	if analyze {
		// A console for one call commits each statement: the analyzed one must not be.
		if err := holdTransactions(ctx, conn); err != nil {
			return nil, err
		}
	}
	var plan *dbselectv1.Plan
	err := d.RolledBack(ctx, conn, func() error {
		id, err := explainPlan(ctx, conn, query)
		if err != nil {
			return err
		}
		root, err := planNodes(ctx, conn, 0, planTableSQL, id)
		if err != nil {
			return err
		}
		if !analyze {
			plan = dbselectv1.Plan_builder{Root: root, Raw: proto.String(lines(ctx, conn, displaySQL, id))}.Build()
			return nil
		}
		if !slices.Contains(analyzable, root.GetOperation()) {
			return errAnalyze
		}
		plan, err = analyzed(ctx, conn, query, args)
		return err
	})
	return plan, err
}

// explainPlan has the server write a statement's plan into PLAN_TABLE, under the id returned.
func explainPlan(ctx context.Context, conn *sql.Conn, query string) (id string, err error) {
	id = "dbselect_" + strconv.FormatUint(explained.Add(1), 10)
	explain := fmt.Sprintf(explainStatement, id)
	if _, err := conn.ExecContext(ctx, explain+query); err != nil {
		return "", &prefixed{error: err, by: len(explain)}
	}
	return id, nil
}

// analyzed runs the statement and reads its cursor's plan with what each operation did. The statement runs under a
// comment of its own, so its cursor is new: one Oracle reloads after an invalidation, as DDL on its table makes, can
// leave the library cache before its counters are read.
func analyzed(ctx context.Context, conn *sql.Conn, query string, args []any) (*dbselectv1.Plan, error) {
	level, blockSize, err := parameters(ctx, conn)
	if err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, allStatisticsKept); err != nil {
		return nil, err
	}
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), setStatisticsTo+level) }()
	comment := fmt.Sprintf("/* dbselect analyze %d.%d */ ", time.Now().UnixNano(), explained.Add(1))
	start := time.Now()
	rows, err := conn.QueryContext(ctx, comment+query, args...)
	if err != nil {
		return nil, &prefixed{error: err, by: len(comment)}
	}
	for rows.Next() {
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, &prefixed{error: err, by: len(comment)}
	}
	_ = rows.Close()
	elapsed := time.Since(start)
	var sqlID string
	var child int
	if err := conn.QueryRowContext(ctx, cursorSQL).Scan(&sqlID, &child); err != nil {
		return nil, err
	}
	root, err := planNodes(ctx, conn, blockSize, statisticsSQL, sqlID, child)
	if err != nil {
		return nil, err
	}
	return dbselectv1.Plan_builder{
		Root:            root,
		ExecutionMillis: proto.Float64(float64(elapsed.Microseconds()) / 1000),
		Raw:             proto.String(lines(ctx, conn, displayCursorSQL, sqlID, child)),
	}.Build(), nil
}

// prefixed is an error Oracle found in a statement sent after text of dbselect's own, by bytes long.
type prefixed struct {
	error
	by int
}

func (p *prefixed) Unwrap() error {
	return p.error
}

// parameters are the session's STATISTICS_LEVEL and the database's block size in bytes.
func parameters(ctx context.Context, conn *sql.Conn) (level string, blockSize float64, err error) {
	rows, err := conn.QueryContext(ctx, parametersSQL)
	if err != nil {
		return "", 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return "", 0, err
		}
		if name == "db_block_size" {
			blockSize, _ = strconv.ParseFloat(value, 64)
		} else {
			level = value
		}
	}
	if err := rows.Err(); err != nil {
		return "", 0, err
	}
	if blockSize <= 0 {
		return "", 0, errors.New("oracle reported no db_block_size")
	}
	return level, blockSize, nil
}

// planRow is one operation of a plan as Oracle lists it, with what it did where the statement ran.
type planRow struct {
	id, parent                                                                   int64
	operation                                                                    string
	options, owner, object, alias, access, filter, partitionStart, partitionStop sql.NullString
	cardinality, cost, bytes                                                     sql.NullFloat64
	starts, output, elapsed, crGets, cuGets, diskReads, diskWrites, memory       sql.NullFloat64
	execution                                                                    sql.NullString
}

// planNodes reads a plan's operations and returns its root. Where the statement ran, a block is blockSize bytes.
func planNodes(ctx context.Context, conn *sql.Conn, blockSize float64, query string, args ...any) (*dbselectv1.PlanNode, error) {
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var planRows []planRow
	for rows.Next() {
		var r planRow
		dest := []any{&r.id, &r.parent, &r.operation, &r.options, &r.owner, &r.object, &r.alias, &r.cardinality, &r.cost,
			&r.bytes, &r.access, &r.filter, &r.partitionStart, &r.partitionStop}
		if blockSize > 0 {
			dest = append(dest, &r.starts, &r.output, &r.elapsed, &r.crGets, &r.cuGets, &r.diskReads, &r.diskWrites,
				&r.memory, &r.execution)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		planRows = append(planRows, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return planTree(planRows, blockSize)
}

// planTree builds a plan from its operations, each under its parent, and returns the root. Where the statement
// ran, each operation's counters become what it did and its measures, with a block blockSize bytes.
func planTree(rows []planRow, blockSize float64) (*dbselectv1.PlanNode, error) {
	nodes := make(map[int64]*dbselectv1.PlanNode, len(rows))
	byID := make(map[int64]planRow, len(rows))
	children := map[int64][]int64{}
	for _, r := range rows {
		nodes[r.id], byID[r.id] = r.node(), r
	}
	rootID, found := int64(0), false
	for _, r := range rows {
		parent, ok := nodes[r.parent]
		if !ok {
			if !found {
				rootID, found = r.id, true
			}
			continue
		}
		parent.SetChildren(append(parent.GetChildren(), nodes[r.id]))
		children[r.parent] = append(children[r.parent], r.id)
	}
	if !found {
		return nil, errors.New("oracle returned no plan")
	}
	root := nodes[rootID]
	if !root.HasLoops() {
		return root, nil
	}
	for id, under := range children {
		// A merge join's second input counts a start for each row probed against it, though it sorted once.
		if r := byID[id]; r.operation == "SORT" && r.options.String == "JOIN" && byID[under[0]].starts.Valid {
			r.ran(nodes[id], byID[under[0]].starts.Float64)
		}
	}
	var measure func(id int64) float64
	measure = func(id int64) float64 {
		r, n := byID[id], nodes[id]
		var fromDisk, reads, writes float64
		for _, c := range children[id] {
			fromDisk += measure(c)
			reads += byID[c].diskReads.Float64
			writes += byID[c].diskWrites.Float64
		}
		// A work area's own disk reads are of the temporary segment it wrote: they read no table or index.
		if !r.memory.Valid {
			fromDisk += max(r.diskReads.Float64-reads, 0)
		}
		var measures []*dbselectv1.PlanMeasure
		if read := (r.crGets.Float64 + r.cuGets.Float64) * blockSize; read > 0 {
			measures = append(measures, engine.Inclusive(engine.MeasureRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, read))
		}
		if fromDisk > 0 {
			measures = append(measures, engine.Inclusive(engine.MeasureDiskRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, fromDisk*blockSize))
		}
		if r.memory.Float64 > 0 {
			measures = append(measures, engine.Measure(engine.MeasureMemory, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, r.memory.Float64))
		}
		if written := r.diskWrites.Float64 - writes; r.memory.Valid && written > 0 {
			measures = append(measures, engine.Measure(engine.MeasureDisk, dbselectv1.PlanUnit_PLAN_UNIT_BYTES, written*blockSize))
		}
		n.SetMeasures(measures)
		return fromDisk
	}
	measure(rootID)
	engine.OwnMeasures(root)
	engine.WarnReads(root)
	// A COUNT STOPKEY has no estimate: its ROWNUM limit stands in for one while misestimates are marked, so a
	// limit it reached excuses the operations under it that stopped short.
	var stood []*dbselectv1.PlanNode
	for id, n := range nodes {
		if limit, ok := rownumLimit(byID[id].filter.String); ok && !n.HasEstimatedRows() {
			n.SetEstimatedRows(limit)
			stood = append(stood, n)
		}
	}
	engine.WarnMisestimates(root, flow)
	for _, n := range stood {
		n.ClearEstimatedRows()
	}
	return root, nil
}

// node is the operation as a plan node, with what it did where the statement ran.
func (r planRow) node() *dbselectv1.PlanNode {
	n := dbselectv1.PlanNode_builder{
		Operation: proto.String(strings.TrimSpace(r.operation + " " + r.options.String)),
		Relation:  proto.String(relationOf(r.object.String, r.alias.String)),
	}.Build()
	if r.cardinality.Valid {
		n.SetEstimatedRows(r.cardinality.Float64)
	}
	if r.cost.Valid {
		n.SetCost(r.cost.Float64)
	}
	var properties []*dbselectv1.PlanProperty
	add := func(name, value string) {
		if value != "" {
			properties = append(properties, engine.Property(name, value))
		}
	}
	add("Access", r.access.String)
	add("Filter", r.filter.String)
	if r.bytes.Valid {
		add("Bytes", strconv.FormatFloat(r.bytes.Float64, 'f', -1, 64))
	}
	if r.partitionStart.Valid {
		add("Partitions", r.partitionStart.String+" to "+r.partitionStop.String)
	}
	if r.execution.String != "OPTIMAL" {
		add("Work area", strings.ToLower(r.execution.String))
	}
	n.SetProperties(properties)
	if r.starts.Valid {
		r.ran(n, r.starts.Float64)
	}
	return n
}

// ran sets what the operation did each of its loops.
func (r planRow) ran(n *dbselectv1.PlanNode, loops float64) {
	n.SetLoops(loops)
	n.SetActualRows(engine.PerLoop(r.output.Float64, loops))
	n.SetActualMillis(engine.PerLoop(r.elapsed.Float64/1000, loops))
}

// rownum is a filter that stops at a count of rows, as a COUNT STOPKEY's does.
var rownum = regexp.MustCompile(`^ROWNUM(<=?)(\d+)$`)

// rownumLimit is the count of rows a ROWNUM filter lets through.
func rownumLimit(filter string) (float64, bool) {
	m := rownum.FindStringSubmatch(filter)
	if m == nil {
		return 0, false
	}
	limit, err := strconv.ParseFloat(m[2], 64)
	if m[1] == "<" {
		limit--
	}
	return limit, err == nil
}

// flow is how an operation hands on its rows. A top-N sort reads all of its input; a STOPKEY, a FIRST ROW, and a
// view that keeps FETCH FIRST's rows stop theirs.
func flow(n *dbselectv1.PlanNode) engine.Flow {
	op := n.GetOperation()
	switch {
	case strings.HasPrefix(op, "SORT "), strings.HasPrefix(op, "WINDOW SORT"), strings.HasPrefix(op, "HASH GROUP BY"),
		op == "HASH UNIQUE", op == "BUFFER SORT", op == "WINDOW BUFFER", strings.HasPrefix(op, "LOAD AS SELECT"):
		return engine.Blocks
	case strings.HasSuffix(op, " STOPKEY"), op == "FIRST ROW":
		return engine.Limits
	}
	for _, p := range n.GetProperties() {
		if p.GetName() == "Filter" && strings.Contains(p.GetValue(), "rowlimit_$$_rownumber") {
			return engine.Limits
		}
	}
	return engine.Streams
}

// relationOf is the object an operation reads, with the alias the statement gave it where that differs. An inline
// view reads no object.
func relationOf(object, alias string) string {
	if object == "" {
		return ""
	}
	alias, _, _ = strings.Cut(alias, "@")
	alias = strings.Trim(alias, `"`)
	if alias == "" || alias == object {
		return object
	}
	return object + " " + alias
}

// lines is DBMS_XPLAN's text of a plan, one line a row, or empty where it cannot be read.
func lines(ctx context.Context, conn *sql.Conn, query string, args ...any) string {
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line sql.NullString
		if rows.Scan(&line) != nil {
			return ""
		}
		out = append(out, line.String)
	}
	return strings.Join(out, "\n")
}
