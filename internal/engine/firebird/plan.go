package firebird

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"regexp"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

func (*DB) Explains() {}

// planSQL is an attachment's prepared statements, newest first, with the plan Firebird explains for each: MON$
// takes its snapshot when a transaction first reads it, so it is read in a transaction of its own.
const planSQL = `
SELECT COALESCE(MON$SQL_TEXT, ''), COALESCE(MON$EXPLAINED_PLAN, '')
FROM MON$STATEMENTS
WHERE MON$ATTACHMENT_ID = ?
ORDER BY MON$STATEMENT_ID DESC`

var errNoPlan = errors.New("Firebird lists no plan for the statement")

// explain prepares the statement on the console, without running it, and reads the plan Firebird explains for
// it, which has no estimates or costs. ANALYZE runs the statement too, in a transaction rolled back after, and
// reports its time and its rows on the root.
func (d *DB) explain(ctx context.Context, console *sql.Conn, query string, args []any, analyze bool) (*dbselectv1.Plan, error) {
	explained, err := d.prepared(ctx, console, query)
	if err != nil {
		return nil, err
	}
	root := planTree(sqldb.Verb(query), explained)
	plan := dbselectv1.Plan_builder{Root: root, Raw: proto.String(explained)}.Build()
	if !analyze {
		return plan, nil
	}
	var took time.Duration
	var count int
	err = d.runner.RolledBack(ctx, console, func() error {
		start := time.Now()
		rows, err := console.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			count++
		}
		took = time.Since(start)
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	ms := float64(took.Microseconds()) / 1000
	plan.SetExecutionMillis(ms)
	root.SetActualMillis(ms)
	root.SetActualRows(float64(count))
	root.SetLoops(1)
	return plan, nil
}

// prepared prepares query on the console, in its transaction or in a read-only one of its own, and reads its plan.
func (d *DB) prepared(ctx context.Context, console *sql.Conn, query string) (string, error) {
	var attachment int64
	own := false
	err := raw(console, func(w *conn) error {
		attachment = w.id
		if w.tx != nil {
			return nil
		}
		own = true
		return w.begin(ctx, driver.TxOptions{ReadOnly: true})
	})
	if err != nil {
		return "", err
	}
	if own {
		defer func() { _ = raw(console, func(w *conn) error { return w.end(ctx, false) }) }()
	}
	stmt, err := console.PrepareContext(ctx, query)
	if err != nil {
		return "", err
	}
	defer func() { _ = stmt.Close() }()
	return d.explained(ctx, attachment, query)
}

// explained is the plan of the statement the attachment prepared last with query's text.
func (d *DB) explained(ctx context.Context, attachment int64, query string) (string, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, planSQL, attachment)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var text, plan string
		if err := rows.Scan(&text, &plan); err != nil {
			return "", err
		}
		if text == query {
			return strings.TrimSpace(plan), nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return "", errNoPlan
}

// planTree reads Firebird's explained plan, a line a node and four spaces a level, each node under the arrow
// that leads to it, beneath a root named for the statement.
func planTree(verb, explained string) *dbselectv1.PlanNode {
	root := dbselectv1.PlanNode_builder{Operation: proto.String(verb)}.Build()
	parents := []*dbselectv1.PlanNode{root}
	for _, line := range strings.Split(explained, "\n") {
		text := strings.TrimLeft(line, " ")
		if text == "" {
			continue
		}
		depth := min((len(line)-len(text))/4, len(parents)-1)
		text = strings.TrimPrefix(text, "-> ")
		n := planNode(text)
		parent := parents[depth]
		parent.SetChildren(append(parent.GetChildren(), n))
		parents = append(parents[:depth+1], n)
	}
	return root
}

var (
	quoted = regexp.MustCompile(`"((?:[^"]|"")*)"`)
	tail   = regexp.MustCompile(`\s*\(([^()]*)\)$`)
)

// planNode is one line: what it reads named in quotes, with its alias after as, the rest its operation, and a
// last parenthesis its detail. Table "T" as "A" Full Scan is a full scan of T A; Index "I" Range Scan (full
// match) a range scan of I.
func planNode(text string) *dbselectv1.PlanNode {
	n := dbselectv1.PlanNode_builder{}.Build()
	if m := tail.FindStringSubmatchIndex(text); m != nil {
		n.SetDetail(text[m[2]:m[3]])
		text = text[:m[0]]
	}
	names := quoted.FindAllStringSubmatch(text, -1)
	if len(names) > 0 {
		relation := make([]string, len(names))
		for i, m := range names {
			relation[i] = strings.ReplaceAll(m[1], `""`, `"`)
		}
		n.SetRelation(strings.Join(relation, " "))
		text = quoted.ReplaceAllString(text, "")
		text = strings.Join(strings.Fields(strings.ReplaceAll(" "+text+" ", " as ", " ")), " ")
	}
	n.SetOperation(strings.TrimSpace(text))
	return n
}
