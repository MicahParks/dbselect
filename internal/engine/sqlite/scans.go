package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.QueryPlanner = (*DB)(nil)
	_ engine.IndexTrier   = (*DB)(nil)
)

// tryout is the index tried on a copy of the schema.
const tryout = "dbselect_probe"

// mirror is the file's tables, indexes, and views in memory, with no row, and the statistics ANALYZE left. SQLite's
// plan names no condition, so what an index would serve is asked of its planner here, one index at a time, and never of
// the file.
type mirror struct {
	*DB
	// tables are the tables' columns, without the row id, by the table's name in lower case.
	tables map[string]mirrored
	views  map[string]string
}

type mirrored struct {
	name    string
	columns []string
}

// copySQL is what makes the schema: a table that a module keeps, and the module's own, are left out.
const copySQL = `
SELECT type, name, sql FROM main.sqlite_master
WHERE sql IS NOT NULL AND type IN ('table', 'index', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND sql NOT LIKE 'CREATE VIRTUAL%'
ORDER BY CASE type WHEN 'table' THEN 0 WHEN 'index' THEN 1 ELSE 2 END, rowid`

func (d *DB) mirror(ctx context.Context) (*mirror, error) {
	type made struct{ kind, name, text string }
	var all []made
	err := d.each(ctx, copySQL, nil, func(rows *sql.Rows) error {
		var m made
		err := rows.Scan(&m.kind, &m.name, &m.text)
		all = append(all, m)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the schema: %w", err)
	}
	const memory = ":memory:"
	source := connector{file: memory, alone: true}
	// One connection, never let go of: another would be another database.
	opened, err := opened(ctx, engine.Params{OneConnection: true}, memory, source, source)
	if err != nil {
		return nil, err
	}
	opened.db.SetConnMaxIdleTime(0)
	m := &mirror{DB: opened, tables: map[string]mirrored{}, views: map[string]string{}}
	for _, x := range all {
		// What cannot be made here, as one that calls a function of an extension, a plan that needs it names.
		if _, err := m.db.ExecContext(ctx, x.text); err != nil {
			continue
		}
		switch x.kind {
		case "view":
			m.views[strings.ToLower(x.name)] = x.text
		case "table":
			t := mirrored{name: x.name}
			err := m.each(ctx, `SELECT x.name FROM pragma_table_xinfo(?) x WHERE x.hidden <> 1
AND NOT (x.pk = 1 AND x.type = 'INTEGER' COLLATE NOCASE AND NOT EXISTS (SELECT 1 FROM pragma_index_list(?) l WHERE l.origin = 'pk'))`, []any{x.name, x.name}, func(rows *sql.Rows) error {
				var c string
				err := rows.Scan(&c)
				t.columns = append(t.columns, c)
				return err
			})
			if err != nil {
				m.Close()
				return nil, err
			}
			m.tables[strings.ToLower(x.name)] = t
		}
	}
	if err := m.statistics(ctx, d); err != nil {
		m.Close()
		return nil, err
	}
	return m, ctx.Err()
}

// statistics copies what ANALYZE left in the file, if it ever ran.
func (m *mirror) statistics(ctx context.Context, d *DB) error {
	var rows [][]any
	err := d.each(ctx, "SELECT tbl, idx, stat FROM main.sqlite_stat1", nil, func(r *sql.Rows) error {
		var table, index, stat sql.NullString
		err := r.Scan(&table, &index, &stat)
		rows = append(rows, []any{table.String, index, stat.String})
		return err
	})
	if err != nil || len(rows) == 0 {
		return ctx.Err()
	}
	if _, err := m.db.ExecContext(ctx, "ANALYZE"); err != nil {
		return err
	}
	for _, r := range rows {
		index := r[1].(sql.NullString)
		if _, err := m.db.ExecContext(ctx, "INSERT INTO sqlite_stat1 (tbl, idx, stat) VALUES (?, NULLIF(?, ''), ?)", r[0], index.String, r[2]); err != nil {
			return err
		}
	}
	_, err = m.db.ExecContext(ctx, "ANALYZE sqlite_master")
	return err
}

// plan is the steps of a statement's plan, each as SQLite writes it.
func (m *mirror) plan(ctx context.Context, statement string) ([]string, error) {
	var out []string
	err := m.each(ctx, "EXPLAIN QUERY PLAN "+statement, nil, func(rows *sql.Rows) error {
		var id, parent, unused, detail string
		err := rows.Scan(&id, &parent, &unused, &detail)
		out = append(out, detail)
		return err
	})
	return out, err
}

// with is the plan where the table has one more index.
func (m *mirror) with(ctx context.Context, table, key, statement string) ([]string, error) {
	// A key that cannot be made serves nothing.
	if _, err := m.db.ExecContext(ctx, "CREATE INDEX "+quote(Schema, tryout)+" ON "+quote(table)+" ("+key+")"); err != nil {
		return nil, ctx.Err()
	}
	out, err := m.plan(ctx, statement)
	if _, e := m.db.ExecContext(ctx, "DROP INDEX "+quote(Schema, tryout)); err == nil {
		err = e
	}
	return out, err
}

// probed is the name the statement gives the table a step finds rows of by the index tried, and what it finds them by.
func probed(step string) (alias, by string, ok bool) {
	rest, ok := strings.CutPrefix(step, "SEARCH ")
	if !ok {
		return "", "", false
	}
	for _, using := range []string{" USING INDEX " + tryout + " (", " USING COVERING INDEX " + tryout + " ("} {
		if at := strings.Index(rest, using); at >= 0 {
			by, _, _ = strings.Cut(rest[at+len(using):], "?)")
			return strings.TrimSuffix(rest[:at], " EXISTS"), by + "?", true
		}
	}
	return "", "", false
}

// whole is the step that reads a table whole, by the name the statement gives it: a scan, or an index that SQLite makes
// again for each run.
func whole(steps []string, alias string) string {
	for _, s := range steps {
		if s == "SCAN "+alias || strings.HasPrefix(s, "SCAN "+alias+" USING ") || strings.HasPrefix(s, "SCAN "+alias+" EXISTS") ||
			strings.HasPrefix(s, "SEARCH "+alias+" USING AUTOMATIC ") || strings.HasPrefix(s, "SEARCH "+alias+" EXISTS USING AUTOMATIC ") {
			return s
		}
	}
	return ""
}

// sorting reports a plan that sorts for its ORDER BY, and whether an index gives a part of the order.
func sorting(steps []string) (sorts, part bool) {
	for _, s := range steps {
		if strings.HasPrefix(s, "USE TEMP B-TREE FOR ") && strings.HasSuffix(s, "ORDER BY") {
			return true, s != "USE TEMP B-TREE FOR ORDER BY"
		}
	}
	return false, false
}

// asked is what a statement's own text says that its plan does not.
type asked struct {
	// conditions is how many its WHERE joins by AND, zero where that is not plain.
	conditions int
	// kinds are the columns compared with a list, and how many values it has, or looked for where they are NULL.
	kinds map[string]engine.ScanPredicate
}

func asks(statement string) asked {
	out := asked{kinds: map[string]engine.ScanPredicate{}}
	tokens := sqlsplit.Tokens(statement, sqlsplit.SQLite)
	word := func(i int) string {
		if i < 0 || i >= len(tokens) || tokens[i].Kind != sqlsplit.Word {
			return ""
		}
		return strings.ToUpper(tokens[i].Text)
	}
	selects, where, plain := 0, false, true
	for i, t := range tokens {
		switch w := word(i); w {
		case "SELECT", "UPDATE", "DELETE":
			selects++
		case "JOIN", "OR", "UNION", "INTERSECT", "EXCEPT", "HAVING":
			plain = false
		case "WHERE":
			if t.Depth == 0 {
				where, out.conditions = true, 1
			}
		case "GROUP", "ORDER", "LIMIT", "RETURNING":
			if t.Depth == 0 {
				where = false
			}
		case "AND":
			if where {
				out.conditions++
			}
		case "IN":
			if i == 0 || tokens[i-1].Kind != sqlsplit.Word && tokens[i-1].Kind != sqlsplit.Quoted {
				continue
			}
			p := engine.ScanPredicate{Kind: engine.ConditionIn}
			if i+1 < len(tokens) && tokens[i+1].Text == "(" && word(i+2) != "SELECT" && word(i+2) != "WITH" {
				depth := tokens[i+1].Depth
				for _, o := range tokens[i+2:] {
					if o.Text == ")" && o.Depth == depth {
						p.Values++
						break
					}
					if o.Text == "," && o.Depth == depth+1 {
						p.Values++
					}
				}
			}
			out.kinds[strings.ToLower(tokens[i-1].Name(sqlsplit.SQLite).Text)] = p
		case "IS", "ISNULL":
			if i > 0 && (w == "ISNULL" || word(i+1) == "NULL") && (tokens[i-1].Kind == sqlsplit.Word || tokens[i-1].Kind == sqlsplit.Quoted) {
				out.kinds[strings.ToLower(tokens[i-1].Name(sqlsplit.SQLite).Text)] = engine.ScanPredicate{Kind: engine.ConditionNull}
			}
		}
	}
	if selects != 1 || !plain {
		out.conditions = 0
	}
	return out
}

// named are the tables a statement names, itself or through a view, and what makes each such view.
func (m *mirror) named(statement string) (out []mirrored, through []string) {
	seen := map[string]bool{}
	var read func(string)
	read = func(text string) {
		for _, t := range sqlsplit.Tokens(text, sqlsplit.SQLite) {
			name := strings.ToLower(t.Name(sqlsplit.SQLite).Text)
			if t.Kind != sqlsplit.Word && t.Kind != sqlsplit.Quoted || seen[name] {
				continue
			}
			if table, ok := m.tables[name]; ok {
				seen[name] = true
				out = append(out, table)
			}
			if view, ok := m.views[name]; ok {
				seen[name] = true
				through = append(through, view)
				read(view)
			}
		}
	}
	read(statement)
	return out, through
}

func (d *DB) PlanScans(ctx context.Context, q engine.PlannedQuery) ([]engine.TableScan, error) {
	statement := strings.TrimSpace(q.GetQuery())
	if why := engine.PlansOnly(statement, sqlsplit.SQLite, d.OnlyReads); why != nil {
		return nil, why
	}
	ctx, cancel := context.WithTimeoutCause(ctx, planningFor, errPlanning)
	defer cancel()
	m, err := d.mirror(ctx)
	if err != nil {
		return nil, err
	}
	defer m.Close()
	steps, err := m.plan(ctx, statement)
	if err != nil {
		return nil, err
	}
	said := asks(statement)
	tables, views := m.named(statement)
	for _, v := range views {
		// A view's conditions are beside the statement's own.
		said.conditions = 0
		maps.Copy(said.kinds, asks(v).kinds)
	}
	type found struct {
		table mirrored
		scan  engine.TableScan
	}
	var scans []*found
	at := map[string]*found{}
	served := 0
	for _, t := range tables {
		for _, c := range t.columns {
			now, err := m.with(ctx, t.name, quote(c), statement)
			if err != nil {
				return nil, err
			}
			for _, s := range now {
				alias, by, ok := probed(s)
				operation := whole(steps, alias)
				if !ok || operation == "" {
					continue
				}
				f := at[alias]
				if f == nil {
					f = &found{table: t, scan: engine.TableScan{TableName: engine.TableName{Schema: Schema, Name: t.name}, Operation: operation}}
					scans, at[alias] = append(scans, f), f
				}
				p := engine.ScanPredicate{Column: c, Kind: engine.ConditionRange, Unseen: true}
				if served += strings.Count(by, "?"); strings.HasSuffix(by, "=?") {
					p.Kind, p.Unseen = engine.ConditionEqual, false
					if k, ok := said.kinds[strings.ToLower(c)]; ok {
						p.Kind, p.Values = k.Kind, k.Values
					}
				}
				if !slices.ContainsFunc(f.scan.Predicates, func(o engine.ScanPredicate) bool { return o.Column == c }) {
					f.scan.Predicates = append(f.scan.Predicates, p)
				}
			}
		}
	}
	if sorts, _ := sorting(steps); sorts && len(tables) == 1 && len(at) <= 1 {
		if len(scans) == 0 {
			operation := ""
			for _, s := range steps {
				if strings.HasPrefix(s, "SCAN ") && operation == "" {
					operation = s
				}
			}
			if operation != "" {
				scans = append(scans, &found{table: tables[0], scan: engine.TableScan{TableName: engine.TableName{Schema: Schema, Name: tables[0].name}, Operation: operation}})
			}
		}
		if limit := engine.LimitOf(statement, sqlsplit.SQLite); limit > 0 && len(scans) == 1 {
			f := scans[0]
			if f.scan.Sort, err = m.sort(ctx, f.table, f.scan.Predicates, statement); err != nil {
				return nil, err
			}
			f.scan.Limit = limit
		}
	}
	if len(scans) == 0 {
		// What an index on no column alone would serve.
		for _, s := range steps {
			if strings.HasPrefix(s, "SCAN ") && len(tables) > 0 {
				scans = append(scans, &found{table: tables[0], scan: engine.TableScan{TableName: engine.TableName{Schema: Schema, Name: tables[0].name}, Operation: s}})
				break
			}
		}
	}
	out := make([]engine.TableScan, len(scans))
	for i, f := range scans {
		if said.conditions == 0 || served < said.conditions {
			f.scan.Rest = 1
		}
		if said.conditions == 0 && len(f.scan.Predicates) == 0 && len(views) == 0 && !sqlsplit.HasWord(statement, sqlsplit.SQLite, "WHERE") && !sqlsplit.HasWord(statement, sqlsplit.SQLite, "JOIN") {
			f.scan.Rest = 0
		}
		if f.scan.Rows, _, err = d.sample(ctx, f.table.name, nil); err != nil {
			return nil, err
		}
		out[i] = f.scan
	}
	return out, nil
}

// mostSorted is how many columns of an ORDER BY are looked for.
const mostSorted = 3

// sort finds the columns that an index, after those compared with one value, gives the statement's order by: nil where
// none does.
func (m *mirror) sort(ctx context.Context, t mirrored, predicates []engine.ScanPredicate, statement string) ([]engine.IndexPart, error) {
	var equal []string
	for _, p := range predicates {
		if p.Kind == engine.ConditionEqual || p.Kind == engine.ConditionNull {
			equal = append(equal, p.Column)
		}
	}
	var out []engine.IndexPart
	for len(out) < mostSorted {
		next := engine.IndexPart{}
		for _, c := range t.columns {
			if slices.Contains(equal, c) || slices.ContainsFunc(out, func(p engine.IndexPart) bool { return p.Column == c }) {
				continue
			}
			for _, order := range []string{"", "DESC"} {
				if order != "" && len(out) == 0 {
					continue
				}
				key := engine.NewIndex{Columns: slices.Clone(equal), Orders: make([]string, len(equal))}
				for _, p := range append(slices.Clone(out), engine.IndexPart{Column: c, Order: order}) {
					key.Columns, key.Orders = append(key.Columns, p.Column), append(key.Orders, p.Order)
				}
				steps, err := m.with(ctx, t.name, key.Key(dialect), statement)
				if err != nil {
					return nil, err
				}
				if !slices.ContainsFunc(steps, func(s string) bool { return strings.Contains(s, " INDEX "+tryout) }) {
					continue
				}
				switch sorts, part := sorting(steps); {
				case !sorts:
					return append(out, engine.IndexPart{Column: c, Order: order}), nil
				case part && next.Column == "":
					next = engine.IndexPart{Column: c, Order: order}
				}
			}
		}
		if next.Column == "" {
			return nil, nil
		}
		out = append(out, next)
	}
	return nil, nil
}

const (
	// sampled is how many rows a table's sample is at most, read a run of them at a time from places spread over it.
	sampled = 10_000
	inARow  = 100
	// leastFilled is the part of the places read, one in as many, that must hold a row for them to stand for the table.
	leastFilled = 10
	// countedTo is how many rows of a table without a row id are counted, which has no other way to tell its size.
	countedTo = 1_000_000
	// wide is the average of a column too wide for an index to help.
	wide = 1_000
)

// sample counts a table's rows and the values of some columns of it. SQLite keeps no statistics but of what has an index,
// and only once ANALYZE ran: rows spread over the table stand for it, and only counts of them are read.
func (d *DB) sample(ctx context.Context, table string, columns []string) (float64, map[string]engine.ColumnFact, error) {
	var names []string
	err := d.each(ctx, "SELECT name FROM pragma_table_xinfo(?)", []any{table}, func(rows *sql.Rows) error {
		var c string
		err := rows.Scan(&c)
		names = append(names, strings.ToLower(c))
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	id := ""
	for _, c := range []string{"rowid", "_rowid_", "oid"} {
		if id == "" && !slices.Contains(names, c) {
			id = c
		}
	}
	from := quote(Schema, table)
	var low, high sql.NullInt64
	if id == "" || d.db.QueryRowContext(ctx, "SELECT (SELECT min("+id+") FROM "+from+"), (SELECT max("+id+") FROM "+from+")").Scan(&low, &high) != nil {
		// A table without a row id.
		id = ""
	} else if !low.Valid {
		return 0, map[string]engine.ColumnFact{}, nil
	}
	picked := make([]string, 0, len(columns)+1)
	for i, c := range columns {
		picked = append(picked, fmt.Sprintf("t.%s AS c%d", quote(c), i))
	}
	picked = append(picked, "1")
	span := float64(high.Int64) - float64(low.Int64) + 1
	step := max(inARow, math.Ceil(span/(sampled/inARow)))
	with := fmt.Sprintf("WITH s AS (SELECT %s FROM %s t LIMIT %d)", strings.Join(picked, ", "), from, sampled)
	first := with
	if id != "" {
		// Places an equal step apart would fall in with values that repeat by the row: each is moved on within its step.
		with = fmt.Sprintf("WITH RECURSIVE k(i, n) AS (SELECT 1, %d UNION ALL SELECT i + 1, n + %.0f FROM k WHERE n <= %d - %.0f), p(n) AS (SELECT n + (i * 2654435761) %% %.0f FROM k), s AS (SELECT %s FROM p CROSS JOIN %s t WHERE t.%s BETWEEN p.n AND p.n + %d)",
			low.Int64, step, high.Int64, step, max(1, step-inARow+1), strings.Join(picked, ", "), from, id, inARow-1)
	}
	asked := []string{"(SELECT count(*) FROM s)"}
	for i := range columns {
		c := fmt.Sprintf("c%d", i)
		asked = append(asked,
			"(SELECT count("+c+") FROM s)",
			"(SELECT count(*) FROM (SELECT 1 FROM s WHERE "+c+" IS NOT NULL GROUP BY "+c+"))",
			"(SELECT count(*) FROM (SELECT 1 FROM s WHERE "+c+" IS NOT NULL GROUP BY "+c+" HAVING count(*) = 1))",
			"COALESCE((SELECT avg(length("+c+")) FROM s), 0)")
	}
	counts := make([]float64, len(asked))
	into := make([]any, len(asked))
	for i := range counts {
		into[i] = &counts[i]
	}
	if err := d.db.QueryRowContext(ctx, with+" SELECT "+strings.Join(asked, ", ")).Scan(into...); err != nil {
		return 0, nil, err
	}
	places := math.Floor((span-1)/step) + 1
	if id != "" && step > inARow && counts[0] < places*inARow/leastFilled {
		// Row ids far apart, as those made of a time, leave the places empty: the first rows then stand for the table.
		id = ""
		if err := d.db.QueryRowContext(ctx, first+" SELECT "+strings.Join(asked, ", ")).Scan(into...); err != nil {
			return 0, nil, err
		}
	}
	seen := counts[0]
	rows := seen
	switch {
	case id != "" && step > inARow:
		rows = math.Round(span * seen / (places * inARow))
	case id == "" && seen == sampled:
		if err := d.db.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM (SELECT 1 FROM %s LIMIT %d)", from, countedTo)).Scan(&rows); err != nil {
			return 0, nil, err
		}
	}
	facts := map[string]engine.ColumnFact{}
	for i, c := range columns {
		n, distinct, once, length := counts[1+4*i], counts[2+4*i], counts[3+4*i], counts[4+4*i]
		f := engine.ColumnFact{Refused: length > wide}
		if seen > 0 {
			f.Nulls = 1 - n/seen
		}
		all := rows * (1 - f.Nulls)
		switch {
		case n == 0:
			f.Distinct = 1
		case all <= n || once == 0:
			f.Distinct = distinct
		default:
			// What a value seen once in a sample says of those not in it, as PostgreSQL's ANALYZE reckons.
			f.Distinct = min(all, max(distinct, n*distinct/(n-once+once*n/all)))
		}
		facts[c] = f
	}
	return rows, facts, nil
}

func (d *DB) ColumnFacts(ctx context.Context, columns map[engine.TableName][]string) (map[engine.TableName]map[string]engine.ColumnFact, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, planningFor, errPlanning)
	defer cancel()
	out := map[engine.TableName]map[string]engine.ColumnFact{}
	for t, list := range columns {
		_, facts, err := d.sample(ctx, t.Name, list)
		if err != nil {
			return nil, fmt.Errorf("failed to sample the table %s: %w", t.Name, err)
		}
		out[t] = facts
	}
	return out, nil
}

const planningFor = 10 * time.Second

var errPlanning = errors.New("it took longer than ten seconds")

// Untried implements engine.IndexTrier.
func (*DB) Untried() string { return "No index was tried." }

func (d *DB) TryIndex(ctx context.Context, q engine.PlannedQuery, x engine.NewIndex) (*engine.IndexTrial, error) {
	m, err := d.mirror(ctx)
	if err != nil {
		return nil, err
	}
	defer m.Close()
	steps, err := m.with(ctx, x.Table, x.Key(dialect), strings.TrimSpace(q.GetQuery()))
	if err != nil || steps == nil {
		return nil, err
	}
	return &engine.IndexTrial{
		With: "SQLite's own planner, on an empty copy of the tables",
		Used: slices.ContainsFunc(steps, func(s string) bool { return strings.Contains(s, " INDEX "+tryout) }),
	}, nil
}
