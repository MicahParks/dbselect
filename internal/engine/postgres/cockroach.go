package postgres

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// CockroachDefaultPort is the port a CockroachDB node listens on for SQL.
const CockroachDefaultPort = 26257

func cockroachTraits() engine.Traits {
	return engine.Traits{
		Engine:         dbselectv1.Engine_ENGINE_COCKROACHDB,
		Name:           "CockroachDB",
		Rank:           69,
		Versions:       []string{"26.4"},
		DefaultPort:    CockroachDefaultPort,
		TLSModes:       TLSModes,
		EditorDialect:  "PostgreSQL",
		FormatDialect:  "postgresql",
		ExplainAnalyze: true,
		Support:        cockroachSupport,
		ClientCommands: sqlsplit.PsqlHelp,
	}
}

var cockroachSupport = []engine.Support{
	engine.Full(dbselectv1.Capability_CAPABILITY_EXPLAIN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ACTIVITY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_LOCK_WAITS, "a statement's wait for a row, for a login with VIEWACTIVITY; a schema change's wait is tied to no session"),
	engine.Full(dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, ""),
	engine.Partial(dbselectv1.Capability_CAPABILITY_ALTER_KEYS, "a primary key is replaced, never dropped"),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CREATE_INDEX, ""),
	engine.None(dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, "a schema change commits the transaction before it, and is refused in one on a table whose schema is locked"),
	engine.Full(dbselectv1.Capability_CAPABILITY_EDIT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_IMPORT, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_CREATE_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ALTER_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_RENAME_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_DROP_TABLE, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_TRANSACTIONS, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "a read-only transaction, with autocommit_before_ddl off so a schema change is refused in it"),
	engine.Partial(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "default_transaction_read_only, which the session itself can turn off"),
	engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, ""),
	engine.Full(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, ""),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_DATA_COMPARE),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_CONVERT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_TEST_DATA),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_SERVER_JOBS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB),
	engine.Full(dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS, ""),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_INDEX_REPORT),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY),
	engine.NoDumpTool(),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_VIEWS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ROUTINES),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_RUN_ROUTINES),
	engine.None(dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, "the server has no debugger"),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES),
	engine.TierTwo(dbselectv1.Capability_CAPABILITY_DEPENDENCIES),
}

// cockroachVersion is the release in version()'s text, "CockroachDB CCL v26.4.1 (x86_64-pc-linux-gnu, …)": its
// server_version is the PostgreSQL it emulates.
var cockroachVersion = regexp.MustCompile(`^CockroachDB \S+ v(\S+)`)

// cockroachRelationsSQL is relationsSQL with CockroachDB's estimate, its table statistics' row count from SHOW
// TABLES: it keeps no cumulative statistics, and reltuples is NULL. SHOW TABLES reads a cache that follows new
// statistics seconds later; a relation's own estimate reads them (cockroachEstimateSQL).
const cockroachRelationsSQL = `
SELECT n.nspname, c.relname, c.relkind::text, COALESCE(pg_catalog.obj_description(c.oid, 'pg_class'), ''),
       COALESCE(st.estimated_row_count, -1)::float8
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN [SHOW TABLES] st ON st.schema_name = n.nspname AND st.table_name = c.relname
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND ` + nsFilter + `
ORDER BY n.nspname, c.relname`

// cockroachRelationSQL is relationSQL on CockroachDB, which keeps no sizes in pg_class: they are a range's, and the
// catalog that reads them is internal.
const cockroachRelationSQL = `
SELECT c.oid, c.relkind::text,
       COALESCE(pg_catalog.obj_description(c.oid, 'pg_class'), ''),
       pg_catalog.pg_get_userbyid(c.relowner),
       '', 0::int8, 0::int8, -1::float8, '', '', ''
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p', 'v', 'm', 'f')`

// cockroachCancelsSQL is a login that ends other sessions' statements and the sessions themselves, which it may
// inside a read-only transaction: CANCELQUERY, granted to it.
const cockroachCancelsSQL = `SELECT EXISTS (SELECT 1 FROM [SHOW SYSTEM GRANTS] WHERE grantee = current_user AND privilege_type = 'CANCELQUERY')`

// cockroachEstimateSQL is a table's row count from its newest statistics, which it is quoted into.
const cockroachEstimateSQL = `SELECT row_count FROM [SHOW STATISTICS FOR TABLE %s] ORDER BY created DESC LIMIT 1`

// cockroachEstimateOf is a table's estimate, -1 where it has no statistics yet.
func (d *DB) cockroachEstimateOf(ctx context.Context, schema, name string) (float64, error) {
	var rows int64
	err := d.pool.QueryRow(ctx, fmt.Sprintf(cockroachEstimateSQL, ident(schema, name))).Scan(&rows)
	if errors.Is(err, pgx.ErrNoRows) {
		return -1, nil
	}
	return float64(rows), err
}

// hiddenSQL lists the hidden columns, which pg_attribute holds and SELECT * leaves out: a table without a primary
// key keeps its rows by rowid, one of them.
const hiddenSQL = `
SELECT table_schema, table_name, column_name FROM information_schema.columns
WHERE is_hidden = 'YES' AND ($1 = '' OR (table_schema = $1 AND table_name = $2))`

// hidden is the hidden columns of a relation, or of every relation where schema is empty, by "schema.name".
func (d *DB) hidden(ctx context.Context, schema, name string) (map[string][]string, error) {
	out := make(map[string][]string)
	rows, err := d.pool.Query(ctx, hiddenSQL, schema, name)
	if err != nil {
		return nil, fmt.Errorf("failed to list hidden columns: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var s, n, column string
		if err := rows.Scan(&s, &n, &column); err != nil {
			return nil, err
		}
		out[s+"."+n] = append(out[s+"."+n], column)
	}
	return out, rows.Err()
}

// hiddenKey is the part of a relation's row key that SELECT * leaves out, which a browse selects after it.
func (d *DB) hiddenKey(ctx context.Context, schema, name string, key []string) ([]string, error) {
	hidden, err := d.hiddenOf(ctx, schema, name)
	if err != nil || len(hidden) == 0 {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(key), func(c string) bool { return !slices.Contains(hidden, c) }), nil
}

// estimated is the estimate a line of CockroachDB's EXPLAIN gives its node.
var estimated = regexp.MustCompile(`estimated row count: ([\d,]+)`)

// cockroachEstimate is an EXPLAIN's estimate of its result, the top node's: none where the table has no
// statistics yet, whose estimate is a guess, so the rows are counted.
func cockroachEstimate(result *dbselectv1.ResultSet) float64 {
	for _, row := range result.GetRows() {
		line := row.GetCells()[0].GetText()
		if strings.Contains(line, "missing stats") {
			return 0
		}
		if m := estimated.FindStringSubmatch(line); m != nil {
			n, _ := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", ""), 64)
			return n
		}
	}
	return 0
}

// cockroachActivitySQL is SHOW CLUSTER SESSIONS, with the transaction each session has open, which it leaves out.
const cockroachActivitySQL = `
SELECT session_id, user_name, application_name, client_address,
       CASE WHEN status = 'IDLE' AND kv_txn IS NOT NULL THEN 'idle in transaction' ELSE pg_catalog.lower(status) END,
       COALESCE(active_queries, ''), session_start, active_query_start, pg_catalog.now()
FROM crdb_internal.cluster_sessions
WHERE application_name NOT LIKE '$ internal%'
ORDER BY session_start`

// cockroachActivity lists the cluster's sessions, a login without VIEWACTIVITY its own alone. A session is named
// by its id, a 128-bit hex string, which Session.QueryID carries: CockroachDB has no backend pid.
func (d *DB) cockroachActivity(ctx context.Context) (engine.Activity, error) {
	rows, err := d.pool.Query(ctx, cockroachActivitySQL)
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	defer rows.Close()
	var out []*dbselectv1.BackendActivity
	var read time.Time
	for rows.Next() {
		var id, username, appName, client, state, query string
		var sessionStart, queryStart *time.Time
		if err := rows.Scan(&id, &username, &appName, &client, &state, &query, &sessionStart, &queryStart, &read); err != nil {
			return engine.Activity{}, fmt.Errorf("failed to scan activity: %w", err)
		}
		a := dbselectv1.BackendActivity_builder{
			QueryId:         proto.String(id),
			Username:        proto.String(username),
			ApplicationName: proto.String(appName),
			ClientAddress:   proto.String(client),
			State:           proto.String(state),
			Query:           proto.String(query),
			IsSelf:          proto.Bool(appName != "" && appName == d.params.ApplicationName),
			Client:          proto.Bool(true),
		}.Build()
		if sessionStart != nil {
			a.SetBackendStartTime(timestamppb.New(*sessionStart))
		}
		if queryStart != nil {
			a.SetQueryStartTime(timestamppb.New(*queryStart))
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return engine.Activity{}, fmt.Errorf("failed to read activity: %w", err)
	}
	if slices.ContainsFunc(out, func(a *dbselectv1.BackendActivity) bool {
		return a.HasQueryStartTime() && read.Sub(a.GetQueryStartTime().AsTime()) >= cockroachWaitsAfter
	}) {
		waits, err := d.cockroachWaits(ctx)
		if err != nil {
			return engine.Activity{}, fmt.Errorf("failed to read lock waits: %w", err)
		}
		for _, a := range out {
			a.SetBlockedByQueryIds(engine.Holders(a.GetQueryId(), waits[a.GetQueryId()]))
		}
	}
	return engine.Activity{Backends: out, ReadTime: read}, nil
}

// ListsLockWaits: cluster_locks names the transactions that hold a lock and those that wait for it.
func (*Cockroach) ListsLockWaits() {}

const (
	// cockroachWaitsAfter is how long a statement runs before the lock waits are read: every range of the cluster
	// answers for its locks, too much to ask at each refresh for waits that end by themselves.
	cockroachWaitsAfter = time.Second
	// cockroachWaitsLimit ends a read of the lock waits a cluster of many ranges is slow to answer, or one that
	// waits itself: it reads every table's descriptor, which an open transaction's schema change locks.
	cockroachWaitsLimit = 2 * time.Second
)

// cockroachWaitsSQL lists a waiting session's id and the id of a session that holds the lock it waits for, reading
// the cluster's locks once. A login with VIEWACTIVITYREDACTED reads every key as empty, which pairs nothing.
const cockroachWaitsSQL = `
WITH locks AS MATERIALIZED (
    SELECT lock_key, txn_id, granted FROM crdb_internal.cluster_locks WHERE contended AND lock_key <> ''
), txns AS MATERIALIZED (
    SELECT id, session_id FROM crdb_internal.cluster_transactions
)
SELECT w.session_id, h.session_id
FROM locks p
JOIN locks g ON g.lock_key = p.lock_key AND g.granted
JOIN txns w ON w.id = p.txn_id
JOIN txns h ON h.id = g.txn_id
WHERE NOT p.granted`

// cockroachWaits is each waiting session's holders by its id. A read the server refuses, as it does a login without
// VIEWACTIVITY, or one ended at its limit adds none.
func (d *DB) cockroachWaits(ctx context.Context) (map[string][]string, error) {
	limited, cancel := context.WithTimeout(ctx, cockroachWaitsLimit)
	defer cancel()
	waits := make(map[string][]string)
	var waiter, holder string
	rows, _ := d.pool.Query(limited, cockroachWaitsSQL)
	_, err := pgx.ForEachRow(rows, []any{&waiter, &holder}, func() error {
		waits[waiter] = append(waits[waiter], holder)
		return nil
	})
	var refused *pgconn.PgError
	switch {
	case err == nil, ctx.Err() != nil:
		return waits, err
	case limited.Err() != nil, errors.As(err, &refused):
		return nil, nil
	}
	return nil, err
}

var errNoStatement = errors.New("the session is running no statement")

// cockroachCancel cancels what a session is running, or ends the session.
func (d *DB) cockroachCancel(ctx context.Context, s engine.Session, terminate bool) error {
	if s.QueryID == "" {
		return errors.New("a CockroachDB session is named by its id")
	}
	if terminate {
		_, err := d.pool.Exec(ctx, "CANCEL SESSION $1", s.QueryID)
		return err
	}
	tag, err := d.pool.Exec(ctx, "CANCEL QUERIES (SELECT query_id FROM [SHOW CLUSTER STATEMENTS] WHERE session_id = $1)", s.QueryID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNoStatement
	}
	return nil
}

// cockroachApplyDDL runs each statement alone, as CockroachDB would anyway, and counts those applied.
func (d *DB) cockroachApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to acquire connection: %w", err)
	}
	defer conn.Release()
	for i, st := range stmts {
		ctx := ctx
		if st.Uncut {
			ctx = context.WithoutCancel(ctx)
		}
		if _, err := conn.Exec(ctx, st.SQL, pgx.QueryExecModeSimpleProtocol); err != nil {
			switch {
			case len(st.Owed) > 0:
				return i, d.cockroachOwed(ctx, st.Owed, err)
			case i > 0 && stmts[i-1].Back != "":
				return d.cockroachBack(ctx, conn, stmts, i, err)
			case st.Back != "" && strings.Contains(err.Error(), "no unique constraint matching given keys"):
				return i, &engine.RoutineRefused{What: "The old foreign key stays, since the key that the new one references isn't there yet. If that key changes too, drop the foreign key and apply that first, then change the key and add the foreign key again", Err: err}
			}
			return i, engine.Alone(err, answered)
		}
	}
	return len(stmts), nil
}

// readOnlyBegin is what opens runReadOnly's transaction, a statement a round trip: CockroachDB runs the statements
// of one in a transaction begun before any of them. It commits a transaction before a schema change unless
// autocommit_before_ddl is off, which would run one outside the read-only transaction, so it is turned off first
// and back on after (readOnlyEnd).
func (d *DB) readOnlyBegin() []string {
	if d.cockroach {
		return []string{"SET autocommit_before_ddl = off", "BEGIN TRANSACTION READ ONLY"}
	}
	return []string{"BEGIN TRANSACTION READ ONLY"}
}

func (d *DB) readOnlyEnd() []string {
	if d.cockroach {
		return []string{"ROLLBACK", "RESET autocommit_before_ddl"}
	}
	return []string{"ROLLBACK"}
}

// explainPrefix is what puts a statement under EXPLAIN: PostgreSQL's plan as JSON, CockroachDB's as its text tree,
// since it prints no JSON.
func (d *DB) explainPrefix(analyze bool) string {
	switch {
	case d.cockroach && analyze:
		return "EXPLAIN ANALYZE "
	case d.cockroach:
		return "EXPLAIN "
	case analyze:
		return "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "
	}
	return "EXPLAIN (FORMAT JSON) "
}

func (d *DB) planOf(text string) (*dbselectv1.Plan, error) {
	if d.cockroach {
		return cockroachPlanOf(text)
	}
	return planOf(text, d.blockSize)
}

// cockroachPlanOf reads CockroachDB's EXPLAIN text: the plan's facts, a blank line, then a tree of nodes, each a
// "• " and its operation with its facts below it, a child drawn from its column with "└── " and "├── ".
func cockroachPlanOf(text string) (*dbselectv1.Plan, error) {
	plan := dbselectv1.Plan_builder{Raw: proto.String(text)}.Build()
	var header []*dbselectv1.PlanProperty
	type open struct {
		column int
		node   *dbselectv1.PlanNode
	}
	var stack []open
	for line := range strings.SplitSeq(text, "\n") {
		if i := strings.Index(line, "• "); i >= 0 {
			column := utf8.RuneCountInString(line[:i])
			n := dbselectv1.PlanNode_builder{Operation: proto.String(strings.TrimSpace(line[i+len("• "):]))}.Build()
			for len(stack) > 0 && stack[len(stack)-1].column >= column {
				stack = stack[:len(stack)-1]
			}
			if len(stack) == 0 {
				if plan.HasRoot() {
					return nil, errors.New("the plan has two roots")
				}
				plan.SetRoot(n)
			} else {
				parent := stack[len(stack)-1].node
				parent.SetChildren(append(parent.GetChildren(), n))
			}
			stack = append(stack, open{column: column, node: n})
			continue
		}
		fact := strings.TrimSpace(strings.TrimLeft(line, " │├└─"))
		key, value, found := strings.Cut(fact, ": ")
		if fact == "" || !found && len(stack) == 0 {
			continue
		}
		if !found {
			// A fact of no value, as "missing stats" or "left cols are key".
			key, value = "note", fact
		}
		if len(stack) == 0 {
			switch key {
			case "planning time":
				plan.SetPlanningMillis(milliseconds(value))
			case "execution time":
				plan.SetExecutionMillis(milliseconds(value))
			default:
				header = append(header, engine.Property(key, value))
			}
			continue
		}
		cockroachFact(stack[len(stack)-1].node, key, value)
	}
	if !plan.HasRoot() {
		return nil, errors.New("the plan has no node")
	}
	root := plan.GetRoot()
	root.SetProperties(append(header, root.GetProperties()...))
	if plan.HasExecutionMillis() {
		cockroachTimes(root)
		engine.WarnReads(root)
		engine.WarnMisestimates(root, cockroachFlow)
	}
	return plan, nil
}

// cockroachTimes makes each node's time what the plan model keeps, the node's with its children's: CockroachDB
// prints a node's own, and for a node that reads from the key-value store its KV time alone.
func cockroachTimes(n *dbselectv1.PlanNode) (total float64, timed bool) {
	total, timed = n.GetActualMillis(), n.HasActualMillis()
	if kv := engine.MeasureOf(n, cockroachKVTime); !timed && kv != nil {
		total, timed = kv.GetValue(), true
	}
	for _, child := range n.GetChildren() {
		below, ok := cockroachTimes(child)
		total, timed = total+below, timed || ok
	}
	if timed {
		n.SetActualMillis(total)
	}
	return total, timed
}

// cockroachFlow is how a node hands its rows on: a sort, a top-k, a hashed grouping, and a window read all of
// their input whatever stops them later.
func cockroachFlow(n *dbselectv1.PlanNode) engine.Flow {
	switch operation, _, _ := strings.Cut(n.GetOperation(), " ("); {
	case operation == "limit":
		return engine.Limits
	case operation == "sort", operation == "top-k", operation == "window", n.GetOperation() == "group (hash)":
		return engine.Blocks
	}
	return engine.Streams
}

const cockroachKVTime = "KV time"

// cockroachMeasures are the facts of a node that are numbers with a unit, which EXPLAIN ANALYZE (VERBOSE) prints
// most of.
var cockroachMeasures = map[string]struct {
	name string
	unit dbselectv1.PlanUnit
}{
	"KV bytes read":                     {engine.MeasureRead, dbselectv1.PlanUnit_PLAN_UNIT_BYTES},
	"estimated max memory allocated":    {engine.MeasureMemory, dbselectv1.PlanUnit_PLAN_UNIT_BYTES},
	"estimated max sql temp disk usage": {engine.MeasureDisk, dbselectv1.PlanUnit_PLAN_UNIT_BYTES},
	"KV time":                           {cockroachKVTime, dbselectv1.PlanUnit_PLAN_UNIT_MILLIS},
	"KV contention time":                {"KV contention time", dbselectv1.PlanUnit_PLAN_UNIT_MILLIS},
}

// cockroachFact puts one of a node's facts where the plan model keeps it, else among its properties. An estimate's
// note, "(100% of the table; stats collected 2 minutes ago)", is a property of its own.
func cockroachFact(n *dbselectv1.PlanNode, key, value string) {
	number, note, _ := strings.Cut(value, " ")
	rows, _ := strconv.ParseFloat(strings.ReplaceAll(number, ",", ""), 64)
	switch key {
	case "table":
		table, index, _ := strings.Cut(value, "@")
		n.SetRelation(table)
		if index != "" {
			n.SetDetail("using " + index)
		}
	case "estimated row count":
		n.SetEstimatedRows(rows)
		if note = strings.Trim(note, "()"); note != "" {
			n.SetProperties(append(n.GetProperties(), engine.Property("estimate", note)))
		}
	case "actual row count":
		n.SetActualRows(rows)
	case "execution time":
		n.SetActualMillis(milliseconds(value))
	default:
		if m, ok := cockroachMeasures[key]; ok {
			amount, read := milliseconds(value), true
			if m.unit == dbselectv1.PlanUnit_PLAN_UNIT_BYTES {
				amount, read = byteSize(value)
			}
			if read {
				if amount > 0 {
					n.SetMeasures(append(n.GetMeasures(), engine.Measure(m.name, m.unit, amount)))
				}
				return
			}
		}
		n.SetProperties(append(n.GetProperties(), engine.Property(key, value)))
	}
}

// byteSize reads a size as CockroachDB prints it: 0 B, 100 KiB, 6.3 MiB.
func byteSize(value string) (float64, bool) {
	number, unit, _ := strings.Cut(value, " ")
	n, err := strconv.ParseFloat(strings.ReplaceAll(number, ",", ""), 64)
	scale, known := map[string]float64{"B": 1, "KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40}[unit]
	return n * scale, err == nil && known
}

// milliseconds reads a duration as CockroachDB prints it: 365µs, 1ms, 2.5s.
func milliseconds(value string) float64 {
	d, err := time.ParseDuration(strings.ReplaceAll(strings.Fields(value)[0], "µs", "us"))
	if err != nil {
		return 0
	}
	return float64(d) / float64(time.Millisecond)
}

// cockroachServerVersion is a CockroachDB release from version(), or false on PostgreSQL.
func cockroachServerVersion(version string) (string, bool) {
	m := cockroachVersion.FindStringSubmatch(version)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// explainLines joins an EXPLAIN's rows: PostgreSQL's JSON is one, CockroachDB's text a row a line.
func explainLines(rr *pgconn.ResultReader, lines []string) []string {
	for rr.NextRow() {
		if values := rr.Values(); len(values) > 0 {
			lines = append(lines, string(values[0]))
		}
	}
	return lines
}

// cockroachURL is a cockroachdb:// URL's rest as the postgresql:// URL pgx reads, each of its hosts on CockroachDB's
// port where it names none: pgx gives a host without one PostgreSQL's.
func cockroachURL(rest string) string {
	authority, path := rest, ""
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority, path = rest[:i], rest[i:]
	}
	user, list := "", authority
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		user, list = authority[:i+1], authority[i+1:]
	}
	hosts := strings.Split(list, ",")
	for i, host := range hosts {
		if _, _, err := net.SplitHostPort(host); host != "" && err != nil {
			hosts[i] = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(CockroachDefaultPort))
		}
	}
	return "postgresql://" + user + strings.Join(hosts, ",") + path
}

func (d *DB) relationsSQL() string {
	if d.cockroach {
		return cockroachRelationsSQL
	}
	return relationsSQL
}

func (d *DB) relationSQL() string {
	if d.cockroach {
		return cockroachRelationSQL
	}
	return relationSQL
}

// hiddenColumns is every relation's hidden columns, none on PostgreSQL.
func (d *DB) hiddenColumns(ctx context.Context) (map[string][]string, error) {
	if !d.cockroach {
		return nil, nil
	}
	return d.hidden(ctx, "", "")
}

// without is columns less those named in drop.
func without(columns, drop []string) []string {
	return slices.DeleteFunc(columns, func(c string) bool { return slices.Contains(drop, c) })
}

// hiddenOf is a relation's hidden columns, none on PostgreSQL.
func (d *DB) hiddenOf(ctx context.Context, schema, name string) ([]string, error) {
	if !d.cockroach {
		return nil, nil
	}
	hidden, err := d.hidden(ctx, schema, name)
	return hidden[schema+"."+name], err
}

// begin opens a transaction of the app's own on a pooled connection. On CockroachDB the cascade walk's temporary
// tables, experimental there, are turned on, and a table made inside the transaction does not commit it first.
func (d *DB) begin(ctx context.Context, conn *pgxpool.Conn) (pgx.Tx, error) {
	if d.cockroach {
		for _, set := range []string{"SET experimental_enable_temp_tables = on", "SET autocommit_before_ddl = off"} {
			if _, err := conn.Exec(ctx, set, pgx.QueryExecModeSimpleProtocol); err != nil {
				return nil, err
			}
		}
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return askingTx{tx, d}, nil
}
