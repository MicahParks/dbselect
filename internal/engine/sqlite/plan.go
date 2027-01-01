package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

func (*DB) Explains() {}

// explain is EXPLAIN QUERY PLAN's steps, under a root named for the statement: SQLite keeps no estimates or costs.
// ANALYZE runs the statement too, in a transaction rolled back after, and reports only how long it took.
func (d *DB) explain(ctx context.Context, conn *sql.Conn, query string, args []any, analyze bool) (*dbselectv1.Plan, error) {
	root, raw, err := queryPlan(ctx, conn, query, args)
	if err != nil {
		return nil, err
	}
	plan := dbselectv1.Plan_builder{Root: root, Raw: proto.String(raw)}.Build()
	if !analyze {
		return plan, nil
	}
	var took time.Duration
	err = d.RolledBack(ctx, conn, func() error {
		start := time.Now()
		rows, err := conn.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
		}
		took = time.Since(start)
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	plan.SetExecutionMillis(float64(took.Microseconds()) / 1000)
	return plan, nil
}

// queryPlan reads EXPLAIN QUERY PLAN, whose rows name their parent, into a tree, and writes it as the sqlite3
// shell does.
func queryPlan(ctx context.Context, conn *sql.Conn, query string, args []any) (*dbselectv1.PlanNode, string, error) {
	const explain = "EXPLAIN QUERY PLAN "
	rows, err := conn.QueryContext(ctx, explain+query, args...)
	if err != nil {
		// Its place is the query's own, where its customer wrote it.
		if refused, ok := errors.AsType[*refusal](err); ok && refused.position > uint32(len(explain)) {
			refused.position -= uint32(len(explain))
		}
		return nil, "", err
	}
	defer rows.Close()
	root := dbselectv1.PlanNode_builder{Operation: proto.String(sqldb.Verb(query))}.Build()
	nodes := map[string]*dbselectv1.PlanNode{"0": root}
	depths := map[string]int{"0": 0}
	raw := []string{"QUERY PLAN"}
	for rows.Next() {
		var id, parent, unused, detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			return nil, "", err
		}
		n := step(detail)
		up, ok := nodes[parent]
		if !ok {
			up = root
		}
		up.SetChildren(append(up.GetChildren(), n))
		nodes[id], depths[id] = n, depths[parent]+1
		raw = append(raw, strings.Repeat("   ", depths[parent])+"--"+detail)
	}
	return root, strings.Join(raw, "\n"), rows.Err()
}

// step is one line of the plan: SCAN and SEARCH name their table first.
func step(detail string) *dbselectv1.PlanNode {
	n := dbselectv1.PlanNode_builder{Operation: proto.String(detail)}.Build()
	verb, rest, _ := strings.Cut(detail, " ")
	if verb != "SCAN" && verb != "SEARCH" {
		return n
	}
	// SQLite before 3.36 writes SCAN TABLE pets AS x where a later one writes SCAN x.
	table, more, _ := strings.Cut(rest, " ")
	if named, ok := strings.CutPrefix(rest, "TABLE "); ok {
		table, more, _ = strings.Cut(named, " ")
		if alias, ok := strings.CutPrefix(more, "AS "); ok {
			table, more, _ = strings.Cut(alias, " ")
		}
	}
	n.SetOperation(verb)
	n.SetRelation(table)
	n.SetDetail(more)
	return n
}
