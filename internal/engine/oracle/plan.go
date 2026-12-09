package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
FROM plan_table WHERE statement_id = :1 ORDER BY id`

	// The last run's counters, which STATISTICS_LEVEL = ALL keeps per operation; elapsed time is microseconds and
	// takes in the operation's children.
	statisticsSQL = `
SELECT id, NVL(parent_id, -1), operation, options, object_owner, object_name, object_alias, cardinality, cost, bytes,
       access_predicates, filter_predicates, partition_start, partition_stop,
       last_starts, last_output_rows, last_elapsed_time, last_cr_buffer_gets, last_disk_reads
FROM v$sql_plan_statistics_all WHERE sql_id = :1 AND child_number = :2 ORDER BY id`

	cursorSQL         = `SELECT prev_sql_id, prev_child_number FROM v$session WHERE sid = SYS_CONTEXT('USERENV', 'SID')`
	statisticsLevel   = `SELECT value FROM v$parameter WHERE name = 'statistics_level'`
	displaySQL        = `SELECT plan_table_output FROM TABLE(DBMS_XPLAN.DISPLAY('PLAN_TABLE', :1, 'TYPICAL'))`
	displayCursorSQL  = `SELECT plan_table_output FROM TABLE(DBMS_XPLAN.DISPLAY_CURSOR(:1, :2, 'ALLSTATS LAST'))`
	explainStatement  = "EXPLAIN PLAN SET STATEMENT_ID = '%s' FOR "
	setStatisticsTo   = "ALTER SESSION SET STATISTICS_LEVEL = "
	allStatisticsKept = setStatisticsTo + "ALL"
)

// explain returns the statement's plan from EXPLAIN PLAN, inside a transaction rolled back after, as its rows in
// PLAN_TABLE are. With analyze the statement runs, after its plan says it is a query or a write, under
// STATISTICS_LEVEL = ALL, and its cursor's counters are the plan; the rollback takes it back.
func (d *DB) explain(ctx context.Context, conn *sql.Conn, query string, analyze bool) (*dbselectv1.Plan, error) {
	if analyze {
		// A console for one call commits each statement: the analyzed one must not be.
		if err := holdTransactions(ctx, conn); err != nil {
			return nil, err
		}
	}
	var plan *dbselectv1.Plan
	err := d.RolledBack(ctx, conn, func() error {
		id := "dbselect_" + strconv.FormatUint(explained.Add(1), 10)
		explain := fmt.Sprintf(explainStatement, id)
		if _, err := conn.ExecContext(ctx, explain+query); err != nil {
			return &prefixed{error: err, by: len(explain)}
		}
		root, err := planNodes(ctx, conn, false, planTableSQL, id)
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
		plan, err = analyzed(ctx, conn, query)
		return err
	})
	return plan, err
}

// analyzed runs the statement and reads its cursor's plan with what each operation did. The statement runs under a
// comment of its own, so its cursor is new: one Oracle reloads after an invalidation, as DDL on its table makes, can
// leave the library cache before its counters are read.
func analyzed(ctx context.Context, conn *sql.Conn, query string) (*dbselectv1.Plan, error) {
	var level string
	if err := conn.QueryRowContext(ctx, statisticsLevel).Scan(&level); err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, allStatisticsKept); err != nil {
		return nil, err
	}
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), setStatisticsTo+level) }()
	comment := fmt.Sprintf("/* dbselect analyze %d.%d */ ", time.Now().UnixNano(), explained.Add(1))
	start := time.Now()
	rows, err := conn.QueryContext(ctx, comment+query)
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
	root, err := planNodes(ctx, conn, true, statisticsSQL, sqlID, child)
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

// planNodes reads a plan's operations, each under its parent, and returns the root.
func planNodes(ctx context.Context, conn *sql.Conn, counted bool, query string, args ...any) (*dbselectv1.PlanNode, error) {
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nodes := map[int64]*dbselectv1.PlanNode{}
	var order []int64
	parents := map[int64]int64{}
	for rows.Next() {
		var id, parent int64
		var operation string
		var options, owner, object, alias, access, filter, partitionStart, partitionStop sql.NullString
		var cardinality, cost, bytes sql.NullFloat64
		var starts, output, elapsed, buffers, reads sql.NullFloat64
		dest := []any{&id, &parent, &operation, &options, &owner, &object, &alias, &cardinality, &cost, &bytes,
			&access, &filter, &partitionStart, &partitionStop}
		if counted {
			dest = append(dest, &starts, &output, &elapsed, &buffers, &reads)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		n := dbselectv1.PlanNode_builder{
			Operation: proto.String(strings.TrimSpace(operation + " " + options.String)),
			Relation:  proto.String(relationOf(object.String, alias.String)),
		}.Build()
		if cardinality.Valid {
			n.SetEstimatedRows(cardinality.Float64)
		}
		if cost.Valid {
			n.SetCost(cost.Float64)
		}
		var properties []*dbselectv1.PlanProperty
		add := func(name, value string) {
			if value != "" {
				properties = append(properties, engine.Property(name, value))
			}
		}
		add("Access", access.String)
		add("Filter", filter.String)
		if bytes.Valid {
			add("Bytes", strconv.FormatFloat(bytes.Float64, 'f', -1, 64))
		}
		if partitionStart.Valid {
			add("Partitions", partitionStart.String+" to "+partitionStop.String)
		}
		if counted && starts.Valid {
			n.SetLoops(starts.Float64)
			n.SetActualRows(engine.PerLoop(output.Float64, starts.Float64))
			n.SetActualMillis(engine.PerLoop(elapsed.Float64/1000, starts.Float64))
			add("Buffers", strconv.FormatFloat(buffers.Float64, 'f', -1, 64))
			add("Reads", strconv.FormatFloat(reads.Float64, 'f', -1, 64))
		}
		n.SetProperties(properties)
		nodes[id], parents[id] = n, parent
		order = append(order, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var root *dbselectv1.PlanNode
	for _, id := range order {
		parent, ok := nodes[parents[id]]
		if !ok {
			if root == nil {
				root = nodes[id]
			}
			continue
		}
		parent.SetChildren(append(parent.GetChildren(), nodes[id]))
	}
	if root == nil {
		return nil, errors.New("oracle returned no plan")
	}
	return root, nil
}

// relationOf is the object an operation reads, with the alias the statement gave it where that differs.
func relationOf(object, alias string) string {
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
