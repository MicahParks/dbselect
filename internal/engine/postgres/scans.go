package postgres

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.QueryPlanner = (*PostgreSQL)(nil)
	_ engine.IndexTrier   = (*PostgreSQL)(nil)
)

// genericPlan is the version whose EXPLAIN plans a statement with its parameters left open.
const genericPlan = 160000

// planning has a query planned in a transaction of its own, a second's wait for a lock at most, and ten for the
// statement: read only and rolled back, since planning runs the functions it can work out beforehand, and one may notify
// or set something. Names are found by the login's own path, as its queries are. What plans gets the text to plan here
// alone, once it is known to run no other login's code.
func (d *DB) planning(ctx context.Context, q engine.PlannedQuery, plan func(tx pgx.Tx, text plannable) error) error {
	tx, err := d.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT pg_catalog.set_config('lock_timeout', '1s', true), pg_catalog.set_config('statement_timeout', '10s', true), pg_catalog.set_config('plan_cache_mode', 'force_generic_plan', true), pg_catalog.set_config('jit', 'off', true)"); err != nil {
		return err
	}
	if err := othersCode(ctx, tx, q); err != nil {
		return err
	}
	return plan(tx, plannableOf(q))
}

// explain returns the plan of a statement with its parameters left open, and runs nothing.
func explain(ctx context.Context, tx pgx.Tx, query plannable) (string, error) {
	sql := query.sql
	var version int32
	if err := tx.QueryRow(ctx, "SELECT pg_catalog.current_setting('server_version_num')::int4").Scan(&version); err != nil {
		return "", err
	}
	var text string
	if version >= genericPlan {
		const before = "EXPLAIN (GENERIC_PLAN, VERBOSE, FORMAT JSON) "
		sql = before + sql
		conn := tx.Conn().PgConn()
		// The server refuses to prepare two statements. What it prepared it would plan with the values bound, so the
		// statement is then sent as it is.
		if _, err := conn.Prepare(ctx, "", sql, nil); err != nil {
			return "", parseError(err, before)
		}
		results, err := conn.Exec(ctx, sql).ReadAll()
		if err != nil {
			return "", err
		}
		if len(results) != 1 || len(results[0].Rows) != 1 {
			return "", errors.New("the server gave no plan")
		}
		return string(results[0].Rows[0][0]), nil
	}
	name := "dbselect_" + strings.ToLower(rand.Text())
	before := "PREPARE " + name + " AS "
	if _, err := tx.Exec(ctx, before+sql, pgx.QueryExecModeExec); err != nil {
		return "", parseError(err, before)
	}
	// The statement outlives the transaction, and behind a pooler the session.
	err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
		var parameters int32
		if err := tx.QueryRow(ctx, "SELECT pg_catalog.cardinality(parameter_types) FROM pg_catalog.pg_prepared_statements WHERE name = $1", name).Scan(&parameters); err != nil {
			return err
		}
		execute := "EXECUTE " + name
		if parameters > 0 {
			execute += "(" + strings.TrimSuffix(strings.Repeat("NULL, ", int(parameters)), ", ") + ")"
		}
		return tx.Conn().QueryRow(ctx, "EXPLAIN (VERBOSE, FORMAT JSON) "+execute, pgx.QueryExecModeExec).Scan(&text)
	})
	if _, e := tx.Exec(ctx, "DEALLOCATE "+name, pgx.QueryExecModeExec); err == nil {
		err = e
	}
	return text, err
}

// limits finds a statement's LIMIT or FETCH and its OFFSET. known is a statement whose every limit is a number, and
// at the token of its own LIMIT's parameter, -1 where that is none, or where it has an OFFSET too.
func limits(tokens []sqlsplit.Token) (known bool, at int) {
	known, at = true, -1
	offset := false
	for i, t := range tokens {
		if t.Kind != sqlsplit.Word {
			continue
		}
		next := sqlsplit.Token{}
		if i+1 < len(tokens) {
			next = tokens[i+1]
		}
		switch word := strings.ToUpper(t.Text); {
		case word == "OFFSET":
			offset = true
		case word == "FETCH":
			known = known && i+2 < len(tokens) && tokens[i+2].Kind == sqlsplit.Literal
		case word == "LIMIT" && next.Kind != sqlsplit.Literal && !strings.EqualFold(next.Text, "ALL"):
			known = false
			if t.Depth == 0 && next.Text == "$" && i+2 < len(tokens) && tokens[i+2].Offset == next.End {
				at = i + 1
			}
		}
	}
	if offset {
		return false, -1
	}
	return known, at
}

// plannable is a query's text as it is planned. known is one whose every limit is a number.
type plannable struct {
	sql   string
	known bool
}

// plannableOf fills in the LIMIT whose value pg_stat_statements leaves out, for which the rows each call returned stand.
func plannableOf(q engine.PlannedQuery) plannable {
	sql := strings.TrimRight(strings.TrimSpace(q.GetQuery()), "; \n\t")
	tokens := sqlsplit.Tokens(sql, sqlsplit.PostgreSQL)
	known, at := limits(tokens)
	returned := math.Ceil(q.Returned())
	if at < 0 || returned < 1 {
		return plannable{sql, known}
	}
	number := func(i int) (int, bool) {
		if tokens[i].Text != "$" || i+1 >= len(tokens) || tokens[i+1].Offset != tokens[i].End {
			return 0, false
		}
		n, err := strconv.Atoi(tokens[i+1].Text)
		return n, err == nil
	}
	gone, ok := number(at)
	if !ok {
		return plannable{sql, known}
	}
	var out strings.Builder
	runes := []rune(sql)
	from := 0
	for i := range tokens {
		n, ok := number(i)
		switch {
		case !ok || n < gone:
			continue
		case i == at:
			out.WriteString(string(runes[from:tokens[i].Offset]) + strconv.FormatFloat(returned, 'f', 0, 64))
		case n == gone:
			// The same parameter elsewhere is not the limit's alone.
			return plannable{sql, known}
		default:
			out.WriteString(string(runes[from:tokens[i].Offset]) + "$" + strconv.Itoa(n-1))
		}
		from = tokens[i+1].End
	}
	out.WriteString(string(runes[from:]))
	known, _ = limits(sqlsplit.Tokens(out.String(), sqlsplit.PostgreSQL))
	return plannable{out.String(), known}
}

// scanned is a scan of the plan's, before its conditions are judged by the types of its table's columns.
type scanned struct {
	schema, table, alias string
	operation            string
	// found is the condition its index finds rows by, and looked how many of them, without end for the whole table.
	// filter is what is left to ask of each.
	found, filter string
	looked        float64
	kept, loops   float64
	// part is how much of it the query reads before it has enough, and cost its own.
	part, cost float64
	alone      bool
	// correlated is how often its subquery runs where it reads a column of the query around it.
	correlated float64
	joins      []joining
	sort       []string
	limit      float64
}

// joining is a join above a scan: its condition, and the rows of the side the scan is not on.
type joining struct {
	condition string
	rows      float64
}

// above is what a scan's place in the plan says of it.
type above struct {
	loops, part, correlated float64
	workers                 float64
	alone                   bool
	limit                   float64
	sort                    []string
	joins                   []joining
}

type scanReader struct {
	known  bool
	scans  []scanned
	tables map[string]engine.TableName
}

// partial reports a node each worker runs a part of.
func partial(o engine.Object) bool {
	if aware, _ := o.Get("Parallel Aware").(bool); aware {
		return true
	}
	for _, c := range plansOf(o) {
		if c.String("Parent Relationship") == "Outer" && partial(c) {
			return true
		}
	}
	return false
}

func plansOf(o engine.Object) []engine.Object {
	plans, _ := o.Get("Plans").([]any)
	out := make([]engine.Object, 0, len(plans))
	for _, p := range plans {
		if c, ok := p.(engine.Object); ok {
			out = append(out, c)
		}
	}
	return out
}

// rows is what a node gives in all, where workers each give a part.
func (a above) rows(o engine.Object) float64 {
	n, _ := o.Number("Plan Rows")
	if a.workers > 1 && partial(o) {
		n *= a.workers
	}
	return n
}

func sortKeyOf(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

// lookedUp are the joins whose sides may be read for each row of the other, by which of them that is.
var lookedUp = map[string][]string{
	"Inner": {"Outer", "Inner"}, "Left": {"Inner"}, "Right": {"Outer"}, "Semi": {"Inner"}, "Anti": {"Inner"},
}

// walk reads a node and what is beneath it.
func (r *scanReader) walk(o engine.Object, a above) {
	kind := o.String("Node Type")
	total, _ := o.Number("Total Cost")
	if o.String("Relation Name") != "" && o.String("Alias") != "" {
		r.tables[o.String("Alias")] = engine.TableName{Schema: o.String("Schema"), Name: o.String("Relation Name")}
	}
	filter := o.String("Filter")
	found, looked := "", 0.0
	switch kind {
	case "Seq Scan":
		looked = math.Inf(1)
	case "Index Scan", "Index Only Scan":
		// One with no condition walks the whole index for its order.
		if found = o.String("Index Cond"); found == "" {
			looked = math.Inf(1)
		} else if filter == "" {
			looked = a.rows(o)
		}
	case "Bitmap Heap Scan":
		if below := plansOf(o); len(below) == 1 && below[0].String("Node Type") == "Bitmap Index Scan" {
			found = below[0].String("Index Cond")
			looked, _ = below[0].Number("Plan Rows")
		}
	}
	if looked > 0 && o.String("Relation Name") != "" {
		r.scans = append(r.scans, scanned{
			schema: o.String("Schema"), table: o.String("Relation Name"), alias: o.String("Alias"),
			operation: operation(o), found: found, filter: filter, looked: looked, kept: a.rows(o), loops: a.loops, part: a.part, cost: total,
			alone: a.alone, correlated: a.correlated, joins: a.joins, sort: a.sort, limit: a.limit,
		})
	}
	below := a
	join := o.String("Join Type")
	switch kind {
	case "Limit":
		below.alone, below.sort, below.limit = false, nil, 0
		if r.known {
			below.limit = a.rows(o)
		}
	case "Sort":
		below.sort, below.part = sortKeyOf(o.Get("Sort Key")), 1
		if a.limit == 0 || a.sort != nil {
			below.sort, below.limit = nil, 0
		}
	case "Gather", "Gather Merge":
		workers, _ := o.Number("Workers Planned")
		// What PostgreSQL's planner takes its leader to add.
		below.workers = workers + max(0, 1-0.3*workers)
	case "Append", "Merge Append", "ModifyTable":
	case "Hash", "Materialize", "Memoize":
		below.alone, below.sort, below.limit = false, nil, 0
		if kind != "Materialize" || a.loops <= 1 {
			below.part = 1
		}
	case "Hash Join", "Merge Join", "Nested Loop":
		below.alone, below.sort, below.limit = false, nil, 0
	default:
		below.alone, below.sort, below.limit, below.joins = false, nil, 0, nil
		if kind != "Result" && kind != "Subquery Scan" {
			below.part = 1
		}
	}
	plans := plansOf(o)
	for _, c := range plans {
		next := below
		switch side := c.String("Parent Relationship"); side {
		case "SubPlan":
			next = above{loops: a.loops, part: a.part, workers: a.workers, correlated: max(1, a.rows(o))}
		case "InitPlan":
			next = above{loops: 1, part: 1, workers: a.workers}
		case "Outer", "Inner":
			if join == "" {
				break
			}
			other := 0.0
			for _, c := range plans {
				if p := c.String("Parent Relationship"); (p == "Outer" || p == "Inner") && p != side {
					other = a.rows(c)
				}
			}
			if side == "Inner" && kind == "Nested Loop" {
				next.loops = a.loops * max(1, other)
			}
			if !slices.Contains(lookedUp[join], side) {
				next.joins = nil
				break
			}
			next.joins = slices.Clone(next.joins)
			for _, key := range []string{"Hash Cond", "Merge Cond", "Join Filter"} {
				if text := o.String(key); text != "" {
					next.joins = append(next.joins, joining{condition: text, rows: other})
				}
			}
		}
		if kind == "Limit" && c.String("Parent Relationship") == "Outer" {
			if whole, _ := c.Number("Total Cost"); whole > 0 && total > 0 {
				next.part = min(1, a.part*total/whole)
			}
		}
		r.walk(c, next)
	}
}

// scannedColumnsSQL is the columns of tables given by schema and name, and the types an index of each serves: the one
// that the default operators of a B-tree for the column's own compare it as.
const scannedColumnsSQL = `
SELECT t.schema, t.name, COALESCE(rn.nspname, ''), COALESCE(r.relname, ''), c.reltuples::float8, a.attname,
       pg_catalog.format_type(a.atttypid, NULL), pg_catalog.format_type(a.atttypid, a.atttypmod), a.attcollation <> 0,
       ARRAY(SELECT pg_catalog.format_type(o.opcintype, NULL) FROM pg_catalog.pg_opclass o
             JOIN pg_catalog.pg_am am ON am.oid = o.opcmethod AND am.amname = 'btree'
             WHERE o.opcdefault AND (o.opcintype = b.base OR EXISTS (SELECT FROM pg_catalog.pg_cast k
                   WHERE k.castsource = b.base AND k.casttarget = o.opcintype AND k.castmethod = 'b' AND k.castcontext = 'i')))
FROM ROWS FROM (pg_catalog.unnest($1::text[]), pg_catalog.unnest($2::text[])) t (schema, name)
JOIN pg_catalog.pg_namespace n ON n.nspname = t.schema
JOIN pg_catalog.pg_class c ON c.relnamespace = n.oid AND c.relname = t.name
JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
CROSS JOIN LATERAL (WITH RECURSIVE d (oid, base) AS (
    SELECT y.oid, y.typbasetype FROM pg_catalog.pg_type y WHERE y.oid = a.atttypid
    UNION ALL SELECT y.oid, y.typbasetype FROM d JOIN pg_catalog.pg_type y ON y.oid = d.base WHERE d.base <> 0)
  SELECT d.oid AS base FROM d WHERE d.base = 0) b
LEFT JOIN pg_catalog.pg_class r ON c.relispartition AND r.oid = pg_catalog.pg_partition_root(c.oid)
LEFT JOIN pg_catalog.pg_namespace rn ON rn.oid = r.relnamespace`

// scannedTable is a table of a plan's.
type scannedTable struct {
	// root is the partitioned table it is a part of, or itself.
	root    engine.TableName
	rows    float64
	columns map[string]scannedColumn
}

type scannedColumn struct {
	// plain is the column's type, and full the type with its length. serves are the types it may be compared as.
	plain, full string
	collates    bool
	serves      []string
}

func readScanned(ctx context.Context, tx pgx.Tx, tables []engine.TableName) (map[engine.TableName]*scannedTable, error) {
	out := map[engine.TableName]*scannedTable{}
	schemas, names := make([]string, len(tables)), make([]string, len(tables))
	for i, t := range tables {
		schemas[i], names[i] = t.Schema, t.Name
	}
	rows, err := tx.Query(ctx, scannedColumnsSQL, schemas, names)
	if err != nil {
		return nil, err
	}
	var t, root engine.TableName
	var count float64
	var column string
	var c scannedColumn
	_, err = pgx.ForEachRow(rows, []any{&t.Schema, &t.Name, &root.Schema, &root.Name, &count, &column, &c.plain, &c.full, &c.collates, &c.serves}, func() error {
		table, ok := out[t]
		if !ok {
			table = &scannedTable{root: root, rows: max(count, 0), columns: map[string]scannedColumn{}}
			if root.Name == "" {
				table.root = t
			}
			out[t] = table
		}
		table.columns[column] = scannedColumn{plain: c.plain, full: c.full, collates: c.collates, serves: slices.Clone(c.serves)}
		return nil
	})
	return out, err
}

func (d *PostgreSQL) PlanScans(ctx context.Context, q engine.PlannedQuery) ([]engine.TableScan, error) {
	if why := engine.PlansOnly(q.GetQuery(), sqlsplit.PostgreSQL, d.OnlyReads); why != nil {
		return nil, why
	}
	r := &scanReader{tables: map[string]engine.TableName{}}
	var tables map[engine.TableName]*scannedTable
	var cost float64
	collates := false
	err := d.replanned(ctx, q, func(tx pgx.Tx, query plannable) error {
		r.known, collates = query.known, sqlsplit.HasWord(query.sql, sqlsplit.PostgreSQL, "COLLATE")
		text, err := explain(ctx, tx, query)
		if err != nil {
			return err
		}
		top, err := topOf(text)
		if err != nil {
			return err
		}
		cost, _ = top.Number("Total Cost")
		r.walk(top, above{loops: 1, part: 1, alone: true})
		if len(r.scans) == 0 {
			return nil
		}
		var names []engine.TableName
		for _, t := range r.tables {
			if !slices.Contains(names, t) {
				names = append(names, t)
			}
		}
		tables, err = readScanned(ctx, tx, names)
		return err
	})
	if err != nil {
		return nil, err
	}
	var out []engine.TableScan
	for _, s := range r.scans {
		scan, err := r.scan(s, tables, cost, collates)
		if err != nil {
			return nil, err
		}
		if scan == nil {
			continue
		}
		// The partitions of a table are one table's scan.
		i := slices.IndexFunc(out, func(o engine.TableScan) bool {
			return o.TableName == scan.TableName && slices.Equal(o.Predicates, scan.Predicates) && len(o.Joins) == len(scan.Joins)
		})
		if t := tables[engine.TableName{Schema: s.schema, Name: s.table}]; i >= 0 && t.root.Name != s.table {
			out[i].Rows, out[i].Kept, out[i].Read, out[i].Share = out[i].Rows+scan.Rows, out[i].Kept+scan.Kept, out[i].Read+scan.Read, min(1, out[i].Share+scan.Share)
			continue
		}
		out = append(out, *scan)
	}
	return out, nil
}

func topOf(text string) (engine.Object, error) {
	v, err := engine.DecodeOrdered([]byte(text))
	if err != nil {
		return nil, err
	}
	roots, _ := v.([]any)
	if len(roots) == 0 {
		return nil, errors.New("the plan is empty")
	}
	root, _ := roots[0].(engine.Object)
	top, _ := root.Get("Plan").(engine.Object)
	if top == nil {
		return nil, errors.New("the plan has no Plan")
	}
	return top, nil
}

var filters = engine.ConditionText{Syntax: sqlsplit.PostgreSQL}

// scan judges a scan's conditions by the types of its columns. Nil is a table that is no longer there.
func (r *scanReader) scan(s scanned, tables map[engine.TableName]*scannedTable, cost float64, collates bool) (*engine.TableScan, error) {
	t, ok := tables[engine.TableName{Schema: s.schema, Name: s.table}]
	if !ok {
		return nil, nil
	}
	read, err := filters.Conditions(s.filter, s.alias)
	if err != nil {
		return nil, unread
	}
	found, err := filters.Conditions(s.found, s.alias)
	if err != nil {
		return nil, unread
	}
	for _, c := range found {
		if c.Kind == engine.ConditionRange && c.Unseen {
			// How many rows the index finds is the planner's guess.
			return nil, nil
		}
	}
	read = append(found, read...)
	out := &engine.TableScan{
		TableName: t.root, System: t.root.Schema == "pg_catalog" || t.root.Schema == "information_schema" || strings.HasPrefix(t.root.Schema, "pg_toast"),
		Operation: s.operation, Rows: t.rows, Kept: s.kept, Loops: s.loops, Alone: s.alone, Limit: s.limit,
	}
	for _, c := range read {
		if s.correlated > 0 && c.Value.Table != "" {
			out.Loops = s.loops * s.correlated
			break
		}
	}
	if looked := min(s.looked, t.rows); looked > 0 {
		out.Read = math.Ceil(looked * s.part)
	}
	if cost > 0 {
		out.Share = min(1, s.cost*out.Loops*s.part/cost)
	}
	for _, c := range read {
		why, served := t.served(c, collates)
		switch {
		case why != "":
			out.Mismatches = append(out.Mismatches, engine.ColumnMismatch{Column: c.Column, Why: why})
		case !served:
			out.Rest++
		default:
			out.Predicates = append(out.Predicates, engine.ScanPredicate{Column: c.Column, Kind: c.Kind, Values: c.Values, Unseen: c.Unseen})
		}
	}
	for _, j := range s.joins {
		conds, err := filters.Conditions(j.condition, s.alias)
		if err != nil {
			return nil, unread
		}
		// The columns joined to one other table are one lookup.
		byTable := map[string]*engine.ScanJoin{}
		var order []string
		for _, c := range conds {
			if c.Kind != engine.ConditionEqual || c.Value.Table == "" {
				continue
			}
			why, served := t.served(c, collates)
			if why != "" {
				out.Mismatches = append(out.Mismatches, engine.ColumnMismatch{Column: c.Column, Why: why})
			}
			if !served {
				continue
			}
			join, ok := byTable[c.Value.Table]
			if !ok {
				join = &engine.ScanJoin{Rows: j.rows, Other: r.tables[c.Value.Table]}
				if other := tables[join.Other]; other != nil {
					join.Other = other.root
				}
				byTable[c.Value.Table], order = join, append(order, c.Value.Table)
			}
			join.Columns, join.Key = append(join.Columns, c.Column), append(join.Key, c.Value.Column)
		}
		for _, name := range order {
			out.Joins = append(out.Joins, *byTable[name])
		}
	}
	if s.limit > 0 && s.sort != nil {
		if sort, ok := filters.SortColumns(s.sort, s.alias); ok {
			out.Sort = sort
		}
	}
	return out, nil
}

var unread = &engine.PassedOver{Reason: "Its plan's conditions could not be read for certain."}

// served reports a condition that an index on its column serves, and says why where the type or the collation it is
// compared by is what keeps one from it.
func (t *scannedTable) served(c engine.Condition, collates bool) (string, bool) {
	if c.Kind == engine.ConditionOther || c.Function != "" {
		return "", false
	}
	column, ok := t.columns[c.Column]
	if !ok {
		return "", false
	}
	as := c.As
	if i := strings.IndexByte(as, '('); i >= 0 {
		as = strings.TrimSpace(as[:i])
	}
	switch {
	case c.Collated, as != "" && as == column.plain && column.collates:
		// A conversion to its own type is how the server writes another collation.
		return fmt.Sprintf("The query compares %s by another collation than the column's own, so an index on the column does not serve it. Compare it by the column's own, or make an index by the one the query names.", c.Column), false
	case as == "", slices.Contains(column.serves, as):
		// The plan leaves out a collation that the other side of a comparison names.
		return "", !collates || !column.collates
	}
	return fmt.Sprintf("The query compares %s, which is %s, as %s, so no index on the column serves it. Compare it with a value of the column's own type.", c.Column, column.full, c.As), false
}

// columnFactsSQL is what ANALYZE left of each column given, a partitioned table's for the whole of it. A column this
// login may not read has none.
const columnFactsSQL = `
SELECT t.schema, t.name, a.attname,
       CASE WHEN s.n_distinct < 0 THEN -s.n_distinct * GREATEST(h.live, 1) ELSE COALESCE(s.n_distinct, 0) END::float8,
       COALESCE(s.null_frac, 0)::float8, a.attlen::int4, COALESCE(s.avg_width, 0)::int4,
       CASE WHEN y.typname IN ('varchar', 'bpchar') AND a.atttypmod > 4 THEN a.atttypmod - 4 ELSE 0 END::int4,
       NOT (y.typtype = 'e' OR EXISTS (SELECT FROM pg_catalog.pg_opclass o JOIN pg_catalog.pg_am am ON am.oid = o.opcmethod AND am.amname = 'btree'
            WHERE o.opcdefault AND (o.opcintype = b.base OR EXISTS (SELECT FROM pg_catalog.pg_cast k
                  WHERE k.castsource = b.base AND k.casttarget = o.opcintype AND k.castmethod = 'b' AND k.castcontext = 'i'))))
FROM ROWS FROM (pg_catalog.unnest($1::text[]), pg_catalog.unnest($2::text[]), pg_catalog.unnest($3::text[])) t (schema, name, col)
JOIN pg_catalog.pg_namespace n ON n.nspname = t.schema
JOIN pg_catalog.pg_class c ON c.relnamespace = n.oid AND c.relname = t.name
JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attname = t.col AND NOT a.attisdropped
CROSS JOIN LATERAL (WITH RECURSIVE d (oid, base) AS (
    SELECT y.oid, y.typbasetype FROM pg_catalog.pg_type y WHERE y.oid = a.atttypid
    UNION ALL SELECT y.oid, y.typbasetype FROM d JOIN pg_catalog.pg_type y ON y.oid = d.base WHERE d.base <> 0)
  SELECT d.oid AS base FROM d WHERE d.base = 0) b
JOIN pg_catalog.pg_type y ON y.oid = b.base
CROSS JOIN LATERAL (SELECT pg_catalog.sum(GREATEST(p.reltuples, 0)) AS live FROM pg_catalog.pg_class p
    WHERE p.oid = c.oid AND c.relkind <> 'p' OR c.relkind = 'p' AND p.oid IN (SELECT relid FROM pg_catalog.pg_partition_tree(c.oid) WHERE isleaf)) h
LEFT JOIN pg_catalog.pg_stats s ON s.schemaname = t.schema AND s.tablename = t.name AND s.attname = a.attname AND s.inherited = (c.relkind = 'p')`

const (
	// keyLimit is what a B-tree's entry may hold, a third of a page.
	keyLimit = 2704
	// wideText is the average of a column of free text whose values may pass it.
	wideText = 64
)

func (d *PostgreSQL) ColumnFacts(ctx context.Context, columns map[engine.TableName][]string) (map[engine.TableName]map[string]engine.ColumnFact, error) {
	out := map[engine.TableName]map[string]engine.ColumnFact{}
	var schemas, tables, names []string
	for t, list := range columns {
		out[t] = map[string]engine.ColumnFact{}
		for _, c := range list {
			schemas, tables, names = append(schemas, t.Schema), append(tables, t.Name), append(names, c)
		}
	}
	err := d.briefly(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, columnFactsSQL, schemas, tables, names)
		if err != nil {
			return err
		}
		var t engine.TableName
		var name string
		var f engine.ColumnFact
		var length, average, most int32
		_, err = pgx.ForEachRow(rows, []any{&t.Schema, &t.Name, &name, &f.Distinct, &f.Nulls, &length, &average, &most, &f.Refused}, func() error {
			fact := f
			fact.Remedy = "ANALYZE " + ident(t.Schema, t.Name) + ";"
			switch {
			case length > 0:
				fact.Bytes = int(length)
			case int(average) > keyLimit/4:
				fact.Refused = true
			default:
				fact.Bytes = int(average)
				if (most == 0 || int(most)*4 > keyLimit) && average >= wideText {
					fact.Caution = fmt.Sprintf("An index holds no value of %s much longer than %d bytes: the server would refuse a row with one.", name, keyLimit)
				}
			}
			out[t][name] = fact
			return nil
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the columns' statistics: %w", err)
	}
	return out, nil
}

// Untried implements engine.IndexTrier.
func (*PostgreSQL) Untried() string {
	return "No index was tried: this database does not have the HypoPG extension, which lets the planner say whether it would use an index that is not there."
}

const hypoSQL = `SELECT COALESCE((SELECT n.nspname FROM pg_catalog.pg_extension e JOIN pg_catalog.pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'hypopg'), '')`

func (d *PostgreSQL) TryIndex(ctx context.Context, q engine.PlannedQuery, x engine.NewIndex) (*engine.IndexTrial, error) {
	var trial *engine.IndexTrial
	err := d.replanned(ctx, q, func(tx pgx.Tx, query plannable) error {
		var schema string
		if err := tx.QueryRow(ctx, hypoSQL).Scan(&schema); err != nil || schema == "" {
			return err
		}
		before, err := explain(ctx, tx, query)
		if err != nil {
			return err
		}
		top, err := topOf(before)
		if err != nil {
			return err
		}
		found := &engine.IndexTrial{With: "HypoPG"}
		found.Before, _ = top.Number("Total Cost")
		create := "CREATE INDEX ON " + ident(x.Schema, x.Table) + " (" + x.Key(dialect) + ")"
		for range mostForgotten {
			after, name, stood, err := explainWith(ctx, tx, ident(schema), create, query)
			if err != nil {
				return err
			}
			if top, err = topOf(after); err != nil {
				return err
			}
			found.After, _ = top.Number("Total Cost")
			if found.Used = reads(top, name); found.Used || stood {
				trial = found
				return nil
			}
		}
		return errors.New("its table was vacuumed, analyzed, or altered during each try")
	})
	if err != nil {
		return nil, err
	}
	return trial, nil
}

// mostForgotten is how often an index is made again that HypoPG forgot before it was planned with.
const mostForgotten = 5

// explainWith returns a statement's plan with an index that is not there, and the index's name. stood is false where the
// planner may not have been offered it: HypoPG forgets one whose table is vacuumed, analyzed, or altered meanwhile.
func explainWith(ctx context.Context, tx pgx.Tx, schema, create string, query plannable) (plan, name string, stood bool, err error) {
	var id int64
	if err := tx.QueryRow(ctx, "SELECT indexrelid::int8, indexname FROM "+schema+".hypopg_create_index($1::text)", create).Scan(&id, &name); err != nil {
		return "", "", false, err
	}
	err = pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
		if plan, err = explain(ctx, tx, query); err != nil {
			return err
		}
		return tx.QueryRow(ctx, "SELECT COALESCE("+schema+".hypopg_get_indexdef($1::int8::oid) LIKE 'CREATE%', false)", id).Scan(&stood)
	})
	// It is the session's, not the transaction's: the next to use the connection is not to plan with it.
	var dropped bool
	if e := tx.QueryRow(ctx, "SELECT "+schema+".hypopg_drop_index($1::int8::oid)", id).Scan(&dropped); err == nil {
		err = e
	}
	return plan, name, stood, err
}

// reads reports a plan that reads an index.
func reads(o engine.Object, index string) bool {
	return o.String("Index Name") == index || slices.ContainsFunc(plansOf(o), func(c engine.Object) bool { return reads(c, index) })
}
