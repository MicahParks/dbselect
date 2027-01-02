package mysql

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.QueryPlanner = (*MySQL)(nil)

// examplesSQL are a statement as it ran, where MariaDB still holds it: it keeps none beside its digest.
const examplesSQL = `
SELECT SQL_TEXT FROM performance_schema.events_statements_history_long WHERE DIGEST = ? AND COALESCE(CURRENT_SCHEMA, '') = ? AND SQL_TEXT IS NOT NULL
UNION ALL
SELECT SQL_TEXT FROM performance_schema.events_statements_history WHERE DIGEST = ? AND COALESCE(CURRENT_SCHEMA, '') = ? AND SQL_TEXT IS NOT NULL
LIMIT 1`

var (
	passedExample = &engine.PassedOver{
		Reason: "MariaDB keeps the query without its values, and holds no example of it, so it could not be planned. Plan it with values of your own.",
		Remedy: "UPDATE performance_schema.setup_consumers SET ENABLED = 'YES' WHERE NAME IN ('events_statements_current', 'events_statements_history_long');",
	}
	passedCut    = &engine.PassedOver{Reason: "The server keeps only the start of the query, so it could not be planned. Plan its whole text."}
	passedValues = &engine.PassedOver{Reason: "It has a ? in the place of a value. Put a value there and plan it again."}
	passedTables = &engine.PassedOver{Reason: "It changes several tables at once, which is not planned."}
	passedUnread = &engine.PassedOver{Reason: "Its plan's conditions could not be read for certain."}
)

// example is a query as it can be planned, its values in it.
func (d *MySQL) example(ctx context.Context, conn *sql.Conn, q engine.PlannedQuery) (string, error) {
	text := q.GetSample()
	switch {
	case q.Typed:
		text = q.GetQuery()
	case text == "" && d.mariadb():
		err := conn.QueryRowContext(ctx, examplesSQL, q.GetId(), q.GetDatabase(), q.GetId(), q.GetDatabase()).Scan(&text)
		if errors.Is(err, sql.ErrNoRows) || refusedRead(err) {
			return "", passedExample
		}
		if err != nil {
			return "", err
		}
	}
	text = strings.TrimRight(strings.TrimSpace(text), "; \n\t")
	if !q.Typed && (text == "" || strings.HasSuffix(text, "...")) {
		return "", passedCut
	}
	if slices.ContainsFunc(sqlsplit.Tokens(text, d.syntax), func(t sqlsplit.Token) bool { return t.Kind == sqlsplit.Mark && t.Text == "?" }) {
		return "", passedValues
	}
	return text, nil
}

// refusedRead reports a login that may not read a table, or a database.
func refusedRead(err error) bool {
	var denied *mysql.MySQLError
	return errors.As(err, &denied) && slices.Contains([]uint16{1044, 1142, 1143}, denied.Number)
}

// rowsOf is a plain UPDATE or DELETE as the query of the rows it changes: a read-only transaction, which keeps planning
// from running a function that writes, refuses to plan the statement itself.
func rowsOf(text string, syntax sqlsplit.Syntax) (string, error) {
	tokens := sqlsplit.Tokens(text, syntax)
	word := func(i int) string {
		if i < len(tokens) && tokens[i].Kind == sqlsplit.Word && tokens[i].Depth == 0 {
			return strings.ToUpper(tokens[i].Text)
		}
		return ""
	}
	lead := word(0)
	if lead != "UPDATE" && lead != "DELETE" {
		return text, nil
	}
	runes := []rune(text)
	at, end, set, where := 1, len(runes), -1, -1
	for slices.Contains([]string{"LOW_PRIORITY", "QUICK", "IGNORE"}, word(at)) {
		at++
	}
	for i := at; i < len(tokens); i++ {
		switch word(i) {
		case "SET":
			if set < 0 {
				set = tokens[i].Offset
			}
		case "WHERE":
			if where < 0 {
				where = tokens[i].Offset
			}
		case "USING":
			if lead == "DELETE" {
				return "", passedTables
			}
		case "RETURNING":
			end = min(end, tokens[i].Offset)
		}
	}
	switch {
	case at >= len(tokens):
		return "", passedUnread
	case lead == "DELETE" && word(at) != "FROM":
		return "", passedTables
	case lead == "DELETE":
		return "SELECT * " + string(runes[tokens[at].Offset:end]), nil
	case set < 0 || where < set:
		return "", passedUnread
	}
	return "SELECT * FROM " + string(runes[tokens[at].Offset:set]) + string(runes[where:end]), nil
}

// planned is a plan as the server gave it, and the statement as it understood it, each name in full.
type planned struct {
	block    engine.Object
	expanded string
	// collation is what the query's own strings are compared by: a column of another one has a histogram MySQL does not
	// read for them. Empty is MariaDB, which reads its own.
	collation string
}

// planOnly plans a query of q's, and runs nothing: planning may run the functions it can work out beforehand, which a
// read-only transaction keeps from writing. One that could run another login's is refused here, where every plan begins.
func (d *MySQL) planOnly(ctx context.Context, conn *sql.Conn, q engine.PlannedQuery, query string) (*planned, error) {
	if err := d.othersCode(ctx, conn, q, query); err != nil {
		return nil, err
	}
	if d.mariadb() {
		// A list of a thousand values is planned as a table joined, which hides what the column is compared with.
		_, _ = conn.ExecContext(ctx, "SET SESSION in_predicate_conversion_threshold = 0")
	} else {
		// Only a server of two formats knows the setting, and the second writes no conditions.
		_, _ = conn.ExecContext(ctx, "SET SESSION explain_json_format_version = 1")
		// A string in the query is as the database's columns are, which is how MySQL finds it in their histograms.
		_, _ = conn.ExecContext(ctx, "SET SESSION collation_connection = IF(@@character_set_database = 'utf8mb4', @@collation_database, @@collation_connection)")
	}
	// The note that holds the statement is kept only where the server keeps notes, as it does unless told otherwise. MySQL
	// lets an administrator alone say so for a session.
	_, _ = conn.ExecContext(ctx, "SET SESSION max_error_count = 64")
	// The statement means what it does to the server's other sessions.
	for _, s := range []string{"SET SESSION sql_mode = @@GLOBAL.sql_mode", "START TRANSACTION READ ONLY"} {
		if _, err := conn.ExecContext(ctx, s); err != nil {
			return nil, err
		}
	}
	var text string
	if err := conn.QueryRowContext(ctx, "EXPLAIN FORMAT=JSON "+query).Scan(&text); err != nil {
		return nil, err
	}
	data := []byte(text)
	if d.mariadb() {
		data = escaped(text)
		if err := sqldb.Each(ctx, conn, "EXPLAIN EXTENDED "+query, nil, func(*sql.Rows) error { return nil }); err != nil {
			return nil, err
		}
	}
	p := &planned{}
	if err := sqldb.Each(ctx, conn, "SHOW WARNINGS", nil, func(rows *sql.Rows) error {
		var level, message string
		var code int
		if err := rows.Scan(&level, &code, &message); err != nil {
			return err
		}
		// 1003 is the note that holds the statement.
		if code == 1003 {
			p.expanded = message
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if !d.mariadb() {
		if err := conn.QueryRowContext(ctx, "SELECT @@collation_connection").Scan(&p.collation); err != nil {
			return nil, err
		}
	}
	v, err := engine.DecodeOrdered(data)
	if err != nil {
		return nil, err
	}
	top, _ := v.(engine.Object)
	if p.block, _ = top.Get("query_block").(engine.Object); p.block == nil || p.expanded == "" {
		return nil, passedUnread
	}
	return p, nil
}

// expandedQuery is what the server's own text of a query says of it.
type expandedQuery struct {
	tables map[string]engine.TableName
	// plain is a query whose rows are its tables' own: it calls nothing, which may be an aggregate.
	plain bool
	sort  []string
	limit float64
}

// readExpanded reads the text the server expands a query to: every table with its schema, every column with its table.
func readExpanded(text string, syntax sqlsplit.Syntax) (*expandedQuery, error) {
	tokens := sqlsplit.Tokens(text, syntax)
	out := &expandedQuery{tables: map[string]engine.TableName{}, plain: true, limit: engine.LimitOf(text, syntax)}
	at := func(i int) sqlsplit.Token {
		if i < len(tokens) {
			return tokens[i]
		}
		return sqlsplit.Token{Kind: -1}
	}
	word := func(i int) string {
		if t := at(i); t.Kind == sqlsplit.Word {
			return strings.ToUpper(t.Text)
		}
		return ""
	}
	mark := func(i int, text string) bool { t := at(i); return t.Kind == sqlsplit.Mark && t.Text == text }
	order, listed := -1, true
	for i, t := range tokens {
		switch w := word(i); w {
		case "FROM", "JOIN", "STRAIGHT_JOIN":
			if w == "FROM" && t.Depth == 0 {
				listed = false
			}
			n := i + 1
			for mark(n, "(") {
				n++
			}
			if at(n).Kind != sqlsplit.Quoted || !mark(n+1, ".") || at(n+2).Kind != sqlsplit.Quoted {
				continue
			}
			table := engine.TableName{Schema: at(n).Name(syntax).Text, Name: at(n + 2).Name(syntax).Text}
			alias := table.Name
			if n += 3; word(n) == "PARTITION" && mark(n+1, "(") {
				for n < len(tokens) && !mark(n, ")") {
					n++
				}
				n++
			}
			if at(n).Kind == sqlsplit.Quoted {
				alias = at(n).Name(syntax).Text
			}
			if other, ok := out.tables[alias]; ok && other != table {
				// One name for two tables: what a condition names is not certain.
				return nil, passedUnread
			}
			out.tables[alias] = table
		case "UNION", "INTERSECT", "EXCEPT", "HAVING", "DISTINCT", "GROUP":
			out.plain = out.plain && t.Depth > 0
		case "ORDER":
			if t.Depth == 0 && word(i+1) == "BY" {
				order = i + 2
			}
		}
		if listed && t.Depth == 0 && mark(i+1, "(") && at(i+1).Offset == t.End && (t.Kind == sqlsplit.Word || t.Kind == sqlsplit.Quoted) {
			out.plain = false
		}
	}
	if order < 0 {
		return out, nil
	}
	runes := []rune(text)
	from := order
	for i := order; i <= len(tokens); i++ {
		if i < len(tokens) && (at(i).Depth > 0 || !mark(i, ",") && word(i) != "LIMIT") {
			continue
		}
		if i > from {
			out.sort = append(out.sort, string(runes[at(from).Offset:at(i-1).End]))
		}
		if from = i + 1; !mark(i, ",") {
			break
		}
	}
	return out, nil
}

// planStep is a table of a query block, in the order the server reads them.
type planStep struct {
	table engine.Object
	alias string
	// buffered is a table read once for many rows of those before it, and joined the condition MariaDB then joins it by.
	buffered bool
	joined   string
	// sorted is a sort of what this table gives.
	sorted bool
}

// planBlock is a query block, and those its conditions or its tables hold.
type planBlock struct {
	steps  []planStep
	within []engine.Object
	// gathered is a block that gives something else than its tables' rows.
	gathered bool
}

func (b *planBlock) read(o engine.Object, sorted bool) {
	for _, f := range o {
		if strings.HasPrefix(f.Key, "cost") {
			continue
		}
		switch v := f.Value.(type) {
		case []any:
			for _, x := range v {
				inner, ok := x.(engine.Object)
				switch {
				case !ok:
				case f.Key == "nested_loop", f.Key == "duplicates_removal":
					b.read(inner, sorted)
				default:
					b.inner(inner)
				}
			}
		case engine.Object:
			switch f.Key {
			case "table":
				b.step(planStep{table: v, buffered: v.String("using_join_buffer") != "", sorted: sorted})
			case "block-nl-join":
				table, _ := v.Get("table").(engine.Object)
				b.step(planStep{table: table, buffered: true, joined: v.String("attached_condition")})
			case "read_sorted_file", "range-checked-for-each-record":
				b.read(v, sorted)
			case "filesort":
				b.read(v, true)
			case "ordering_operation":
				sorts, _ := v.Get("using_filesort").(bool)
				b.read(v, sorts)
			case "query_block":
				b.within = append(b.within, v)
			default:
				b.gathered = true
				b.read(v, false)
			}
		}
	}
}

func (b *planBlock) step(s planStep) {
	s.alias = s.table.String("table_name")
	b.steps = append(b.steps, s)
	for _, f := range s.table {
		if f.Key == "attached_subqueries" || strings.HasPrefix(f.Key, "materialized") {
			b.inner(engine.Object{f})
		}
	}
}

// inner finds the query blocks something holds.
func (b *planBlock) inner(v any) {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			b.inner(x)
		}
	case engine.Object:
		for _, f := range v {
			if block, ok := f.Value.(engine.Object); ok && f.Key == "query_block" {
				b.within = append(b.within, block)
				continue
			}
			b.inner(f.Value)
		}
	}
}

// scannedColumn is a column as its comparisons are judged by: what kind of value it holds, and its collation.
type scannedColumn struct {
	name, full, kind, collation string
}

const (
	heldText    = "text"
	heldBytes   = "bytes"
	heldListed  = "listed"
	heldTime    = "time"
	heldNumber  = "number"
	heldNothing = ""
)

// heldBy is the kind of value each type holds. One that is not here holds what no index orders.
var heldBy = map[string]string{
	"char": heldText, "varchar": heldText, "tinytext": heldText, "text": heldText, "mediumtext": heldText, "longtext": heldText,
	"binary": heldBytes, "varbinary": heldBytes, "tinyblob": heldBytes, "blob": heldBytes, "mediumblob": heldBytes, "longblob": heldBytes,
	"enum": heldListed, "set": heldListed, "uuid": heldTime, "inet4": heldTime, "inet6": heldTime,
	"date": heldTime, "datetime": heldTime, "timestamp": heldTime, "time": heldTime,
	"tinyint": heldNumber, "smallint": heldNumber, "mediumint": heldNumber, "int": heldNumber, "bigint": heldNumber,
	"decimal": heldNumber, "float": heldNumber, "double": heldNumber, "bit": heldNumber, "year": heldNumber,
}

const scannedColumnsSQL = `
SELECT COLUMN_NAME, DATA_TYPE, COLUMN_TYPE, COALESCE(COLLATION_NAME, '') FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`

// scanReader reads the scans of a plan.
type scanReader struct {
	*expandedQuery
	text    engine.ConditionText
	columns map[engine.TableName]map[string]scannedColumn
	// collates is a statement that names a collation, which MariaDB's plan leaves out.
	collates bool
	// collation is planned's.
	collation string
	// expanded is the statement as the server understood it, which holds the subqueries its plan only numbers.
	expanded string
	scans    []engine.TableScan
	// read is the rows each scan reads in all, and whole those the plan does.
	read  []float64
	whole float64
}

// subqueries puts a subquery's text in the place of its number, which is how MariaDB's plan writes one.
func (r *scanReader) subqueries(condition string) (string, error) {
	const open = "(subquery#"
	for {
		at := strings.Index(condition, open)
		if at < 0 {
			return condition, nil
		}
		number, _, ok := strings.Cut(condition[at+len(open):], ")")
		if _, err := strconv.Atoi(number); err != nil || !ok {
			return "", passedUnread
		}
		from := strings.Index(r.expanded, "/* select#"+number+" */")
		if from < 0 {
			return "", passedUnread
		}
		text := r.expanded[from:]
		end, depth := -1, 0
		for _, t := range sqlsplit.Tokens(text, r.text.Syntax) {
			if t.Kind != sqlsplit.Mark || t.Text != "(" && t.Text != ")" {
				continue
			}
			if t.Text == "(" {
				depth++
			} else if depth--; depth < 0 {
				end = t.Offset
				break
			}
		}
		if end < 0 {
			return "", passedUnread
		}
		condition = condition[:at] + "(" + string([]rune(text)[:end]) + ")" + condition[at+len(open)+len(number)+1:]
	}
}

// conditions reads the conditions of a step's table, those beyond its index's, and those MariaDB joins it by.
func (r *scanReader) conditions(s planStep, alias string) ([]engine.Condition, error) {
	var out []engine.Condition
	for _, text := range []string{s.table.String("index_condition"), s.table.String("attached_condition"), s.joined} {
		text, err := r.subqueries(text)
		if err != nil {
			return nil, err
		}
		read, err := r.text.Conditions(text, alias)
		if err != nil {
			return nil, passedUnread
		}
		for _, c := range read {
			if !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// lookup is a part of an index's key, and the column of another table it is looked up by.
type lookup struct{ column, table, key string }

// lookups reads what a table's index is looked up by. Each part is compared with one value.
func lookups(table engine.Object) []lookup {
	parts, _ := table.Get("used_key_parts").([]any)
	refs, _ := table.Get("ref").([]any)
	var out []lookup
	for i, ref := range refs {
		if i >= len(parts) {
			break
		}
		l := lookup{}
		l.column, _ = parts[i].(string)
		text, _ := ref.(string)
		if names := strings.Split(text, "."); len(names) == 3 {
			l.table, l.key = names[1], names[2]
		}
		out = append(out, l)
	}
	return out
}

// pointed are the accesses that find at most a row, or that no plain index replaces.
var pointed = []string{"const", "system", "eq_ref", "unique_subquery", "index_subquery", "fulltext", ""}

// block reads a query block's scans. loops is how often what holds it runs, and around how many rows that gives, for
// each of which a block that reads them runs again.
func (r *scanReader) block(o engine.Object, loops, around float64, top bool) error {
	b := &planBlock{}
	b.read(o, false)
	within := func(alias string) bool {
		return slices.ContainsFunc(b.steps, func(s planStep) bool { return strings.EqualFold(s.alias, alias) })
	}
	read := make([][]engine.Condition, len(b.steps))
	correlated := false
	for i, s := range b.steps {
		if _, ok := r.tables[s.alias]; !ok {
			continue
		}
		var err error
		if read[i], err = r.conditions(s, s.alias); err != nil {
			return err
		}
		for _, c := range read[i] {
			correlated = correlated || c.Value.Table != "" && !within(c.Value.Table)
		}
		for _, l := range lookups(s.table) {
			correlated = correlated || l.table != "" && !within(l.table)
		}
	}
	if correlated {
		loops *= max(1, around)
	}
	single := len(b.steps) == 1 && !b.gathered
	before, count := 1.0, 1.0
	for i, s := range b.steps {
		rows, _ := s.table.Number("rows")
		part, _ := s.table.Number("filtered")
		given := before * rows * part / 100
		if n, ok := s.table.Number("rows_examined_per_scan"); ok {
			rows = n
			if given, ok = s.table.Number("rows_produced_per_join"); !ok {
				given = before * rows
			}
		}
		times := loops
		if !s.buffered && i > 0 {
			times *= max(1, before)
		}
		r.whole += max(1, rows) * times
		if err := r.step(b, i, read, rows, before, max(1, given/max(1, before)), times, single && top); err != nil {
			return err
		}
		before = given
		count = before
	}
	if top && r.limit > 0 {
		count = min(count, r.limit)
	}
	for _, o := range b.within {
		if err := r.block(o, loops, count, false); err != nil {
			return err
		}
	}
	return nil
}

// step reads one table's scan.
func (r *scanReader) step(b *planBlock, i int, read [][]engine.Condition, rows, before, kept, loops float64, alone bool) error {
	s := b.steps[i]
	table, ok := r.tables[s.alias]
	access := s.table.String("access_type")
	if slices.Contains(pointed, access) {
		return nil
	}
	if !ok {
		if strings.HasPrefix(s.alias, "<") || s.table.Get("materialized_from_subquery") != nil || s.table.Get("materialized") != nil {
			return nil
		}
		return passedUnread
	}
	out := engine.TableScan{
		TableName: table, System: slices.Contains([]string{"mysql", "sys", "information_schema", "performance_schema"}, strings.ToLower(table.Schema)),
		Operation: cmp.Or(accesses[access], access), Read: math.Ceil(rows), Kept: kept, Loops: loops, Alone: alone && r.plain && r.limit == 0,
	}
	known := func(c scannedColumn, p engine.ScanPredicate) {
		p.Column = c.name
		if !slices.Contains(out.Predicates, p) {
			out.Predicates = append(out.Predicates, p)
		}
	}
	for _, l := range lookups(s.table) {
		if c, ok := r.column(table, l.column); ok {
			known(c, engine.ScanPredicate{Kind: engine.ConditionEqual})
		}
	}
	joins := map[string]*engine.ScanJoin{}
	var order []string
	join := func(alias, column, key string) *engine.ScanJoin {
		j, ok := joins[alias]
		if !ok {
			j = &engine.ScanJoin{Other: r.tables[alias]}
			joins[alias], order = j, append(order, alias)
		}
		if !slices.Contains(j.Columns, column) {
			j.Columns, j.Key = append(j.Columns, column), append(j.Key, key)
		}
		return j
	}
	earlier := func(alias string) int {
		return slices.IndexFunc(b.steps[:i], func(o planStep) bool { return strings.EqualFold(o.alias, alias) })
	}
	for _, c := range read[i] {
		why, served := r.served(table, c)
		n := -1
		if c.Value.Table != "" {
			n = earlier(c.Value.Table)
		}
		guessed := r.guessed(table, c)
		if c.Unseen || c.Value.Table != "" || guessed {
			// How many rows it keeps is the server's guess.
			out.Kept = 0
		}
		switch column, _ := r.column(table, c.Column); {
		case why != "":
			out.Mismatches = append(out.Mismatches, engine.ColumnMismatch{Column: c.Column, Why: why})
		case !served:
			out.Rest++
		case n >= 0 && c.Kind == engine.ConditionEqual:
			j := join(b.steps[n].alias, column.name, c.Value.Column)
			j.Rows, j.Filters = max(1, before), r.filters(b.steps[n].alias, read[n])
		case n >= 0:
			out.Rest++
		default:
			known(column, engine.ScanPredicate{Kind: c.Kind, Values: c.Values, Unseen: c.Unseen || guessed && c.Kind == engine.ConditionRange})
		}
	}
	// A table read later that finds its rows by this one's could be read first instead.
	for n := i + 1; n < len(b.steps); n++ {
		later := b.steps[n]
		theirs, ok := r.tables[later.alias]
		if !ok {
			continue
		}
		for _, l := range lookups(later.table) {
			if !strings.EqualFold(l.table, s.alias) {
				continue
			}
			why, served := r.served(table, engine.Condition{Kind: engine.ConditionEqual, Column: l.key, Value: engine.ConditionValue{Table: later.alias, Column: l.column}})
			if why != "" {
				out.Mismatches = append(out.Mismatches, engine.ColumnMismatch{Column: l.key, Why: why})
			}
			if !served {
				continue
			}
			column, _ := r.column(table, l.key)
			j := join(later.alias, column.name, l.column)
			j.Other, j.Part, j.Filters = theirs, 1, r.filters(later.alias, read[n])
			if part, ok := later.table.Number("filtered"); ok {
				j.Part = part / 100
			} else if part, err := strconv.ParseFloat(later.table.String("filtered"), 64); err == nil {
				j.Part = part / 100
			}
		}
	}
	for _, alias := range order {
		out.Joins = append(out.Joins, *joins[alias])
	}
	if alone && r.plain && r.limit > 0 {
		out.Until = r.limit
		if s.sorted {
			out.Until = 0
			if sort, ok := r.text.SortColumns(r.sort, s.alias); ok {
				out.Sort, out.Limit = sort, r.limit
			}
		}
	}
	r.scans, r.read = append(r.scans, out), append(r.read, max(1, rows)*loops)
	return nil
}

// filters are the columns a table's own conditions compare.
func (r *scanReader) filters(alias string, conditions []engine.Condition) []string {
	var out []string
	for _, c := range conditions {
		if column, ok := r.column(r.tables[alias], c.Column); ok && c.Value.Table == "" && !slices.Contains(out, column.name) {
			out = append(out, column.name)
		}
	}
	return out
}

func (r *scanReader) column(table engine.TableName, name string) (scannedColumn, bool) {
	c, ok := r.columns[table][strings.ToLower(name)]
	return c, ok
}

// guessed reports a string that MySQL does not look for in the column's histogram: bytes, or a text of another collation.
func (r *scanReader) guessed(table engine.TableName, c engine.Condition) bool {
	column, ok := r.column(table, c.Column)
	if !ok || r.collation == "" || !c.Value.Text {
		return false
	}
	return column.kind == heldBytes || column.kind == heldText && column.collation != r.collation
}

// served reports a condition that an index on its column serves, and says why where the type or the collation it is
// compared by is what keeps one from it.
func (r *scanReader) served(table engine.TableName, c engine.Condition) (string, bool) {
	column, ok := r.column(table, c.Column)
	if !ok || column.kind == heldNothing || c.Kind == engine.ConditionOther || c.Function != "" {
		return "", false
	}
	if c.Kind == engine.ConditionNull {
		return "", true
	}
	other := scannedColumn{}
	if c.Value.Table != "" {
		other, _ = r.column(r.tables[c.Value.Table], c.Value.Column)
	}
	number := c.Value.Number || other.kind == heldNumber
	if c.As != "" && (!number || column.kind != heldText) {
		return "", false
	}
	switch column.kind {
	case heldText, heldBytes:
		switch {
		case number:
			with := "a number"
			if other.name != "" {
				with = c.Value.Table + "." + other.name + ", a number"
			}
			return fmt.Sprintf("The query compares %s, which is %s, with %s, so the server converts each row's value and no index on the column serves it. Compare it with a string.", column.name, column.full, with), false
		case c.Collated:
			return fmt.Sprintf("The query compares %s by another collation than the column's own, so an index on the column does not serve it. Compare it by the column's own.", column.name), false
		case c.Value.Table != "":
			return "", other.kind == column.kind && other.collation == column.collation && !r.collates
		}
		return "", c.Value.Text && (!r.collates || column.kind == heldBytes)
	case heldListed:
		return "", c.Value.Text && c.Kind != engine.ConditionRange && !r.collates
	}
	return "", c.Value.Table == "" || other.kind == column.kind
}

func (d *MySQL) PlanScans(ctx context.Context, q engine.PlannedQuery) ([]engine.TableScan, error) {
	var out []engine.TableScan
	err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		text, err := d.example(ctx, conn, q)
		if err != nil {
			return err
		}
		if why := engine.PlansOnly(text, d.syntax, d.OnlyReads); why != nil {
			return why
		}
		query, err := rowsOf(text, d.syntax)
		if err != nil {
			return err
		}
		if database := q.GetDatabase(); database != "" {
			if _, err := conn.ExecContext(ctx, "USE "+quote(database)); err != nil {
				return err
			}
		}
		p, err := d.planOnly(ctx, conn, q, query)
		if err != nil {
			return err
		}
		said, err := readExpanded(p.expanded, d.syntax)
		if err != nil {
			return err
		}
		r := &scanReader{
			collation: p.collation, expandedQuery: said, text: engine.ConditionText{Syntax: d.syntax, Fold: true}, expanded: p.expanded,
			columns: map[engine.TableName]map[string]scannedColumn{}, collates: sqlsplit.HasWord(text, d.syntax, "COLLATE"),
		}
		if strings.EqualFold(sqlsplit.Words(text, d.syntax, 1)[0], "UPDATE") {
			// The server counts the rows an UPDATE changed, and not those it found as they should be.
			r.plain = false
		}
		for _, t := range said.tables {
			if r.columns[t] != nil {
				continue
			}
			r.columns[t] = map[string]scannedColumn{}
			if err := sqldb.Each(ctx, conn, scannedColumnsSQL, []any{t.Schema, t.Name}, func(rows *sql.Rows) error {
				var c scannedColumn
				var kind string
				if err := rows.Scan(&c.name, &kind, &c.full, &c.collation); err != nil {
					return err
				}
				c.kind = heldBy[strings.ToLower(kind)]
				r.columns[t][strings.ToLower(c.name)] = c
				return nil
			}); err != nil {
				return err
			}
		}
		if err := r.block(p.block, 1, 1, true); err != nil {
			return err
		}
		for i := range r.scans {
			r.scans[i].Share = min(1, r.read[i]/max(1, r.whole))
		}
		out = r.scans
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// What each server keeps of a column's values: MySQL a histogram of those ANALYZE TABLE was asked for, MariaDB a row.
// Both count the values an index begins with.
const (
	histogramsSQL = `
SELECT COLUMN_NAME, JSON_LENGTH(HISTOGRAM, '$.buckets'), COALESCE(JSON_EXTRACT(HISTOGRAM, '$.buckets[*][3]'), '[]'), COALESCE(JSON_EXTRACT(HISTOGRAM, '$."null-values"'), 0)
FROM information_schema.COLUMN_STATISTICS WHERE SCHEMA_NAME = ? AND TABLE_NAME = ?`
	columnStatsSQL = `
SELECT c.column_name, COALESCE(t.cardinality * (1 - c.nulls_ratio) / NULLIF(c.avg_frequency, 0), 0), COALESCE(c.nulls_ratio, 0)
FROM mysql.column_stats c JOIN mysql.table_stats t ON t.db_name = c.db_name AND t.table_name = c.table_name
WHERE c.db_name = ? AND c.table_name = ?`
	leadingSQL = `
SELECT COLUMN_NAME, MAX(CARDINALITY) FROM information_schema.STATISTICS
WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND SEQ_IN_INDEX = 1 AND COLUMN_NAME IS NOT NULL AND SUB_PART IS NULL AND CARDINALITY IS NOT NULL
GROUP BY COLUMN_NAME`
	columnWidthsSQL = `
SELECT c.COLUMN_NAME, c.DATA_TYPE, COALESCE(c.CHARACTER_OCTET_LENGTH, 0), COALESCE(t.ENGINE, ''), COALESCE(t.ROW_FORMAT, '')
FROM information_schema.COLUMNS c JOIN information_schema.TABLES t ON t.TABLE_SCHEMA = c.TABLE_SCHEMA AND t.TABLE_NAME = c.TABLE_NAME
WHERE c.TABLE_SCHEMA = ? AND c.TABLE_NAME = ?`
)

const (
	// keyLimit is what an InnoDB key may hold, shortKey a column of one in the older row formats, and otherKey a key of
	// another storage engine.
	keyLimit = 3072
	shortKey = 767
	otherKey = 1000
	// fixedWidth is at most what a column of no characters takes of a key, but for a long DECIMAL.
	fixedWidth = 16
)

func (d *MySQL) ColumnFacts(ctx context.Context, columns map[engine.TableName][]string) (map[engine.TableName]map[string]engine.ColumnFact, error) {
	out := map[engine.TableName]map[string]engine.ColumnFact{}
	err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		for table, names := range columns {
			facts, err := d.columnsOf(ctx, conn, table)
			if err != nil {
				return err
			}
			out[table] = map[string]engine.ColumnFact{}
			for _, name := range names {
				out[table][name] = facts[strings.ToLower(name)]
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the columns' statistics: %w", err)
	}
	return out, nil
}

func (d *MySQL) columnsOf(ctx context.Context, conn *sql.Conn, table engine.TableName) (map[string]engine.ColumnFact, error) {
	facts := map[string]engine.ColumnFact{}
	args := []any{table.Schema, table.Name}
	rel := quote(table.Schema, table.Name)
	err := sqldb.Each(ctx, conn, columnWidthsSQL, args, func(rows *sql.Rows) error {
		var name, kind, storage, format string
		var octets int64
		if err := rows.Scan(&name, &kind, &octets, &storage, &format); err != nil {
			return err
		}
		f := engine.ColumnFact{Bytes: int(max(octets, fixedWidth)), Remedy: "ANALYZE TABLE " + rel + " UPDATE HISTOGRAM ON " + quote(name) + ";"}
		if d.mariadb() {
			f.Remedy = "ANALYZE TABLE " + rel + " PERSISTENT FOR COLUMNS (" + quote(name) + ") INDEXES ();"
		}
		kind = strings.ToLower(kind)
		limit := keyLimit
		switch {
		case !strings.EqualFold(storage, "InnoDB"):
			limit, f.KeyLimit = otherKey, otherKey
		case strings.EqualFold(format, "Compact"), strings.EqualFold(format, "Redundant"):
			limit = shortKey
		}
		held := heldBy[kind]
		f.Refused = held == heldNothing || strings.HasSuffix(kind, "text") || strings.HasSuffix(kind, "blob") || (held == heldText || held == heldBytes) && f.Bytes > limit
		facts[strings.ToLower(name)] = f
		return nil
	})
	if err != nil {
		return nil, err
	}
	count := func(name string, distinct, nulls float64) {
		if f, ok := facts[strings.ToLower(name)]; ok && distinct > 0 {
			f.Distinct, f.Nulls = distinct, nulls
			facts[strings.ToLower(name)] = f
		}
	}
	err = sqldb.Each(ctx, conn, leadingSQL, args, func(rows *sql.Rows) error {
		var name string
		var distinct float64
		if err := rows.Scan(&name, &distinct); err != nil {
			return err
		}
		count(name, distinct, 0)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if d.mariadb() {
		err = sqldb.Each(ctx, conn, columnStatsSQL, args, func(rows *sql.Rows) error {
			var name string
			var distinct, nulls float64
			if err := rows.Scan(&name, &distinct, &nulls); err != nil {
				return err
			}
			count(name, distinct, nulls)
			return nil
		})
		if refusedRead(err) {
			return d.grants(ctx, conn, facts)
		}
		return facts, err
	}
	return facts, sqldb.Each(ctx, conn, histogramsSQL, args, func(rows *sql.Rows) error {
		var name, held string
		var buckets, nulls float64
		if err := rows.Scan(&name, &buckets, &held, &nulls); err != nil {
			return err
		}
		// A bucket of several values says how many it has; one of a single value does not.
		var each []float64
		if err := json.Unmarshal([]byte(held), &each); err != nil {
			return err
		}
		if len(each) > 0 {
			buckets = 0
			for _, n := range each {
				buckets += n
			}
		}
		count(name, buckets, nulls)
		return nil
	})
}

// grants says what a login needs that may not read MariaDB's statistics of columns.
func (d *MySQL) grants(ctx context.Context, conn *sql.Conn, facts map[string]engine.ColumnFact) (map[string]engine.ColumnFact, error) {
	var account string
	if err := conn.QueryRowContext(ctx, "SELECT CURRENT_USER()").Scan(&account); err != nil {
		return nil, err
	}
	at := strings.LastIndex(account, "@")
	to := " TO " + literal(account[:at]) + "@" + literal(account[at+1:]) + ";"
	for name, f := range facts {
		f.Remedy = "GRANT SELECT ON mysql.column_stats" + to + "\nGRANT SELECT ON mysql.table_stats" + to
		facts[name] = f
	}
	return facts, nil
}
