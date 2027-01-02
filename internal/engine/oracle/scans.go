package oracle

import (
	"context"
	"database/sql"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.QueryPlanner = (*DB)(nil)

const (
	scanRows = `id, NVL(parent_id, -1), operation, options, object_owner, object_name, object_alias, cardinality, cost,
       access_predicates, filter_predicates, projection, CASE WHEN other_xml LIKE '%<display_map>%' THEN other_xml END`
	// heldScansSQL is the plan the statement has spent the most time in, of those the server still holds. V$SQL_PLAN and
	// V$SQL are of no pack.
	heldScansSQL = `
SELECT ` + scanRows + `
FROM sys.v_$sql_plan WHERE sql_id = :1 AND child_number = (SELECT MAX(s.child_number) KEEP (DENSE_RANK LAST ORDER BY s.elapsed_time) FROM sys.v_$sql s WHERE s.sql_id = :2)
ORDER BY id`
	plannedScansSQL = `
SELECT ` + scanRows + `
FROM sys.plan_table$ WHERE statement_id = :1 ORDER BY id`

	// scannedColumnsSQL is a table's columns with what the optimizer's statistics say of each.
	scannedColumnsSQL = `
SELECT c.column_name, c.data_type, c.data_length, NVL(c.char_length, 0), c.nullable, NVL(c.num_distinct, 0), NVL(c.num_nulls, 0), NVL(t.num_rows, 0)
FROM sys.all_tab_columns c LEFT JOIN sys.all_tables t ON t.owner = c.owner AND t.table_name = c.table_name
WHERE c.owner = :1 AND c.table_name = :2`

	scannedIndexSQL  = `SELECT i.table_owner, i.table_name FROM sys.all_indexes i WHERE i.owner = :1 AND i.index_name = :2`
	scannedOwnersSQL = `SELECT u.username FROM sys.all_users u WHERE u.oracle_maintained = 'Y'`
)

// keyLimit is what an index's key may hold in the usual block of 8 KB.
const keyLimit = 6398

var (
	passedHeld   = &engine.PassedOver{Reason: "The server no longer holds its plan. Run it again, or plan its text."}
	passedUnread = &engine.PassedOver{Reason: "Its plan's conditions could not be read for certain."}
)

// scanRow is an operation of a plan, with those beneath it.
type scanRow struct {
	id, parent                 int64
	operation, options         string
	owner, object, alias       string
	access, filter, projection string
	rows, cost                 float64
	below                      []*scanRow
}

// displayed is which operations of an adaptive plan the server settled on: V$SQL_PLAN lists those it left out too.
type displayed struct {
	Rows []struct {
		ID      int64 `xml:"op,attr"`
		Skipped int   `xml:"skp,attr"`
	} `xml:"display_map>row"`
}

func readScanRows(ctx context.Context, conn *sql.Conn, query string, args ...any) (*scanRow, error) {
	var all []*scanRow
	skipped := map[int64]bool{}
	err := sqldb.Each(ctx, conn, query, args, func(rows *sql.Rows) error {
		var r scanRow
		var text [9]sql.NullString
		var count, cost sql.NullFloat64
		if err := rows.Scan(&r.id, &r.parent, &text[0], &text[1], &text[2], &text[3], &text[4], &count, &cost, &text[5], &text[6], &text[7], &text[8]); err != nil {
			return err
		}
		r.operation, r.options, r.owner, r.object = text[0].String, text[1].String, text[2].String, text[3].String
		r.alias, _, _ = strings.Cut(text[4].String, "@")
		r.alias = strings.Trim(r.alias, `"`)
		r.access, r.filter, r.projection, r.rows, r.cost = text[5].String, text[6].String, text[7].String, count.Float64, cost.Float64
		if text[8].String != "" {
			var d displayed
			if err := xml.Unmarshal([]byte(text[8].String), &d); err != nil {
				return passedUnread
			}
			for _, row := range d.Rows {
				skipped[row.ID] = row.Skipped != 0
			}
		}
		all = append(all, &r)
		return nil
	})
	if err != nil || len(all) == 0 {
		return nil, err
	}
	byID := make(map[int64]*scanRow, len(all))
	for _, r := range all {
		byID[r.id] = r
	}
	var root *scanRow
	for _, r := range all {
		if skipped[r.id] {
			continue
		}
		parent := byID[r.parent]
		for parent != nil && skipped[parent.id] {
			parent = byID[parent.parent]
		}
		if parent == nil {
			if root == nil {
				root = r
			}
			continue
		}
		parent.below = append(parent.below, r)
	}
	if root == nil {
		return nil, passedUnread
	}
	return root, nil
}

// scanPlan is the plan of a query of the server's own list as it ran, and of one the customer typed as EXPLAIN PLAN
// gives it, which runs nothing.
func (d *DB) scanPlan(ctx context.Context, conn *sql.Conn, q engine.PlannedQuery) (*scanRow, error) {
	if !q.Typed {
		root, err := readScanRows(ctx, conn, heldScansSQL, q.GetId(), q.GetId())
		if err == nil && root == nil {
			err = passedHeld
		}
		return root, err
	}
	var root *scanRow
	err := d.RolledBack(ctx, conn, func() error {
		id := "dbselect_" + strconv.FormatUint(explained.Add(1), 10)
		explain := fmt.Sprintf(explainStatement, id)
		if _, err := conn.ExecContext(ctx, explain+strings.TrimRight(strings.TrimSpace(q.GetQuery()), "; \n\t")); err != nil {
			return &prefixed{error: err, by: len(explain)}
		}
		var err error
		if root, err = readScanRows(ctx, conn, plannedScansSQL, id); err == nil && root == nil {
			err = errors.New("the server gave no plan")
		}
		return err
	})
	return root, err
}

// placed is what the operations above a scan say of it.
type placed struct {
	loops float64
	// alone is a scan whose rows are the statement's own, and until how many of them it wants.
	alone bool
	until float64
	// few is a scan whose rows the plan counts only as far as they are wanted.
	few bool
	// beside is what gives the rows it is read beside.
	beside side
	// sort is the key its rows are sorted by for the first limit of them.
	sort  []string
	limit float64
	joins []joinedBy
}

// joinedBy is a join's condition, how many rows its other side gives, and what both are.
type joinedBy struct {
	condition string
	rows      float64
	a, b      side
}

// scanReader gathers a plan's scans, and the table each name in its conditions is of.
type scanReader struct {
	query   engine.PlannedQuery
	tables  map[string]engine.TableName
	columns map[engine.TableName]*scannedTable
	found   []foundScan
	// twice is a plan in which one name is of two tables.
	twice bool
}

func (r *scanReader) name(alias string, table engine.TableName) {
	if known, ok := r.tables[alias]; ok && known != table {
		r.twice = true
	}
	r.tables[alias] = table
}

type foundScan struct {
	placed
	*scanRow
	// whole is a scan of every row, and looked how many an index finds where it is not.
	whole   bool
	looked  float64
	filters []string
}

var (
	// rowsWanted is the filter of an operation that stops at a count of rows.
	rowsWanted = regexp.MustCompile(`^ROWNUM<(=?)(\d+)$`)
	sortKeys   = regexp.MustCompile(`^\(#keys=(\d+)[^)]*\) `)
	outerRow   = regexp.MustCompile(`:B\d+\b`)
)

// wanted is how many rows an operation stops at, by its filter, or by what each call returned where that is a parameter.
func (r *scanReader) wanted(row *scanRow) float64 {
	if m := rowsWanted.FindStringSubmatch(row.filter); m != nil {
		n, _ := strconv.ParseFloat(m[2], 64)
		if m[1] == "" {
			n--
		}
		return max(1, n)
	}
	if strings.HasPrefix(row.filter, "ROWNUM<=:") {
		return math.Ceil(r.query.Returned())
	}
	return 0
}

// backward is how a sort's projection begins a column that it sorts from the last to the first.
const backward = "INTERNAL_FUNCTION("

// sortedBy is the key of a sort, which is how its projection begins. One that goes both ways is none.
func (r *scanReader) sortedBy(row *scanRow) []string {
	m := sortKeys.FindStringSubmatch(row.projection)
	if m == nil || sqlsplit.HasWord(r.query.GetQuery(), sqlsplit.Oracle, "NULLS") {
		return nil
	}
	n, _ := strconv.Atoi(m[1])
	text := row.projection[len(m[0]):]
	runes := []rune(text)
	var out []string
	from := 0
	for _, t := range sqlsplit.Tokens(text, sqlsplit.Oracle) {
		if len(out) == n {
			break
		}
		if t.Depth > 0 || t.Kind != sqlsplit.Mark {
			continue
		}
		switch t.Text {
		case "[":
			if from >= 0 {
				out = append(out, strings.TrimSpace(string(runes[from:t.Offset])))
				from = -1
			}
		case "]":
			// What follows its type and length is the comma before the next.
			from = t.End + 1
		}
	}
	if len(out) != n {
		return nil
	}
	turned := 0
	for i, key := range out {
		if inner, ok := strings.CutPrefix(key, backward); ok {
			out[i] = strings.TrimSuffix(inner, ")")
			turned++
		}
	}
	if turned != 0 && turned != n {
		return nil
	}
	return out
}

// givesAll are the operations that give the rows beneath them as they are.
var givesAll = []string{"SELECT STATEMENT", "UPDATE STATEMENT", "DELETE STATEMENT", "UPDATE", "DELETE", "FILTER", "INLIST ITERATOR", "RESULT CACHE"}

func passes(operation string) bool {
	return slices.Contains(givesAll, operation) || strings.HasPrefix(operation, "PARTITION ") || strings.HasPrefix(operation, "PX ")
}

// lookedUp are which sides of a join may be read for each row of the other: the first, and the second.
func lookedUp(options string) [2]bool {
	switch {
	case options == "", options == "BUFFERED":
		return [2]bool{true, true}
	case strings.Contains(options, "FULL"), strings.Contains(options, "CARTESIAN"):
		return [2]bool{}
	case strings.HasPrefix(options, "RIGHT"):
		return [2]bool{true, false}
	}
	return [2]bool{false, true}
}

// readsOuter reports an operation that reads a column of the rows around its subquery, which the server writes as :B1.
func (r *scanRow) readsOuter() bool {
	return outerRow.MatchString(r.access) || outerRow.MatchString(r.filter) || slices.ContainsFunc(r.below, (*scanRow).readsOuter)
}

func (r *scanReader) walk(row *scanRow, at placed) {
	if r.scan(row, at) {
		// What is beneath a table or its index but the index is a subquery of its conditions.
		for _, c := range row.below {
			if c.operation != "INDEX" {
				r.walk(c, placed{loops: at.loops * r.around(c, row.rows), few: at.few})
			}
		}
		return
	}
	below := placed{loops: at.loops, few: at.few, beside: at.beside}
	switch {
	case passes(row.operation):
		below = at
	case row.operation == "COUNT" && row.options == "STOPKEY":
		below.until, below.few = r.wanted(row), true
	case row.operation == "VIEW":
	case row.operation == "SORT" && row.options == "ORDER BY":
		below.alone, below.joins, below.few = at.alone, at.joins, false
	case row.operation == "SORT" && row.options == "ORDER BY STOPKEY":
		below.sort, below.limit, below.few = r.sortedBy(row), r.wanted(row), false
	case row.operation == "SORT", row.operation == "HASH":
		below.few = false
	case row.operation == "HASH JOIN", row.operation == "NESTED LOOPS", row.operation == "MERGE JOIN":
		r.join(row, at)
		return
	case strings.HasPrefix(row.operation, "UNION"), row.operation == "CONCATENATION", strings.HasPrefix(row.operation, "TEMP TABLE"):
		for _, c := range row.below {
			r.walk(c, below)
		}
		return
	}
	// Beside its own rows an operation may hold subqueries: a statement's stand before them, and a filter's after.
	main := 0
	if strings.HasSuffix(row.operation, "STATEMENT") {
		main = len(row.below) - 1
	}
	for i, c := range row.below {
		if i == main {
			r.walk(c, below)
		} else {
			r.walk(c, placed{loops: at.loops * r.around(c, row.below[main].rows), few: at.few})
		}
	}
}

// around is how often a subquery runs beside rows: once, where it reads none of them. A statement of PL/SQL has
// parameters of the same name, so there it is not known.
func (r *scanReader) around(subquery *scanRow, rows float64) float64 {
	if subquery.readsOuter() && !outerRow.MatchString(r.query.GetQuery()) {
		return max(1, rows)
	}
	return 1
}

func (r *scanReader) join(row *scanRow, at placed) {
	conditions := []string{row.access, row.filter}
	if row.operation == "MERGE JOIN" && len(row.below) == 2 {
		conditions = append(conditions, row.below[1].access)
	}
	sides := lookedUp(row.options)
	gives := make([]side, len(row.below))
	for i, c := range row.below {
		c.gives(&gives[i])
	}
	for i, c := range row.below {
		next := placed{loops: at.loops, few: at.few, beside: at.beside}
		if len(row.below) == 2 {
			other := row.below[1-i].rows
			if i == 1 && row.operation == "NESTED LOOPS" {
				next.loops *= max(1, other)
				next.beside.add(gives[0])
			}
			if sides[i] {
				next.joins = slices.Clone(at.joins)
				for _, text := range conditions {
					if text != "" {
						next.joins = append(next.joins, joinedBy{text, other, gives[0], gives[1]})
					}
				}
			}
		}
		for c.operation == "SORT" && c.options == "JOIN" && len(c.below) == 1 {
			c = c.below[0]
		}
		r.walk(c, next)
	}
}

// scan takes an operation that reads a table or an index, and reports whether it was one.
func (r *scanReader) scan(row *scanRow, at placed) bool {
	index := row
	switch row.operation {
	case "TABLE ACCESS", "MAT_VIEW ACCESS":
		if row.alias != "" {
			r.name(row.alias, engine.TableName{Schema: row.owner, Name: row.object})
		}
		if strings.HasSuffix(row.options, "FULL") {
			if row.options == "FULL" || row.options == "STORAGE FULL" {
				r.found = append(r.found, foundScan{placed: at, scanRow: row, whole: true, filters: []string{row.filter}})
			}
			return true
		}
		i := slices.IndexFunc(row.below, func(c *scanRow) bool { return c.operation == "INDEX" })
		if i < 0 {
			// Found by rows' addresses, as a bitmap gives them.
			return false
		}
		index = row.below[i]
	case "INDEX":
	default:
		return false
	}
	s := foundScan{placed: at, scanRow: row, looked: index.rows, filters: []string{index.access, index.filter}}
	if row != index {
		s.filters = append(s.filters, row.filter)
	}
	switch index.options {
	case "FULL SCAN", "FULL SCAN DESCENDING", "FAST FULL SCAN", "STORAGE FAST FULL SCAN":
		s.whole = true
	case "RANGE SCAN", "RANGE SCAN DESCENDING", "SKIP SCAN", "SKIP SCAN DESCENDING":
	default:
		return true
	}
	r.found = append(r.found, s)
	return true
}

// scannedTable is a table of a plan's, its columns by name.
type scannedTable struct {
	rows    float64
	columns map[string]scannedColumn
}

type scannedColumn struct {
	// kind is what its values are, full its type with its length, and bytes the most one takes.
	kind, full      string
	bytes           int
	null            bool
	distinct, nulls float64
}

const (
	heldText   = "text"
	heldNumber = "number"
	heldTime   = "time"
	heldBytes  = "bytes"
)

// heldBy is the kind of value a type holds, empty for one no index orders.
func heldBy(kind string) string {
	kind, _, _ = strings.Cut(kind, "(")
	switch kind {
	case "VARCHAR2", "CHAR", "NVARCHAR2", "NCHAR", "VARCHAR":
		return heldText
	case "NUMBER", "FLOAT", "BINARY_FLOAT", "BINARY_DOUBLE":
		return heldNumber
	case "DATE", "TIMESTAMP", "INTERVAL YEAR", "INTERVAL DAY":
		return heldTime
	case "RAW":
		return heldBytes
	}
	return ""
}

func (d *DB) scannedTable(ctx context.Context, conn *sql.Conn, name engine.TableName) (*scannedTable, error) {
	t := &scannedTable{columns: map[string]scannedColumn{}}
	err := sqldb.Each(ctx, conn, scannedColumnsSQL, []any{name.Schema, name.Name}, func(rows *sql.Rows) error {
		var column, kind, nullable string
		var length, characters int64
		c := scannedColumn{}
		if err := rows.Scan(&column, &kind, &length, &characters, &nullable, &c.distinct, &c.nulls, &t.rows); err != nil {
			return err
		}
		c.kind, c.full, c.bytes, c.null = heldBy(kind), kind, int(length), nullable == "Y"
		if characters > 0 {
			c.full = fmt.Sprintf("%s(%d)", kind, characters)
		}
		t.columns[column] = c
		return nil
	})
	return t, err
}

func (d *DB) PlanScans(ctx context.Context, q engine.PlannedQuery) ([]engine.TableScan, error) {
	if why := engine.PlansOnly(q.GetQuery(), sqlsplit.Oracle, d.OnlyReads); why != nil {
		return nil, why
	}
	ctx, cancel := context.WithTimeout(ctx, reportWait)
	defer cancel()
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	root, err := d.scanPlan(ctx, conn, q)
	if err != nil {
		return nil, err
	}
	r := &scanReader{query: q, tables: map[string]engine.TableName{}}
	r.walk(root, placed{loops: 1, alone: true})
	if len(r.found) == 0 {
		return nil, nil
	}
	for _, s := range r.found {
		if s.operation != "INDEX" {
			continue
		}
		var t engine.TableName
		if err := sqldb.Each(ctx, conn, scannedIndexSQL, []any{s.owner, s.object}, func(rows *sql.Rows) error { return rows.Scan(&t.Schema, &t.Name) }); err != nil {
			return nil, err
		}
		if t.Name != "" {
			r.name(s.alias, t)
		}
	}
	if r.twice {
		return nil, passedUnread
	}
	r.columns = map[engine.TableName]*scannedTable{}
	for _, name := range r.tables {
		if r.columns[name] == nil {
			if r.columns[name], err = d.scannedTable(ctx, conn, name); err != nil {
				return nil, err
			}
		}
	}
	maintained := map[string]bool{}
	if err := sqldb.Each(ctx, conn, scannedOwnersSQL, nil, func(rows *sql.Rows) error {
		var name string
		err := rows.Scan(&name)
		maintained[name] = true
		return err
	}); err != nil {
		return nil, err
	}
	var out []engine.TableScan
	for _, s := range r.found {
		scan, err := r.judged(s, root.cost)
		if err != nil {
			return nil, err
		}
		if scan != nil {
			scan.System = maintained[scan.Schema]
			out = append(out, *scan)
		}
	}
	return out, nil
}

// judged reads a scan's conditions. Nil is a table that is no longer there, or an index's own find.
func (r *scanReader) judged(s foundScan, cost float64) (*engine.TableScan, error) {
	name, ok := r.tables[s.alias]
	if !ok {
		return nil, passedUnread
	}
	t := r.columns[name]
	if len(t.columns) == 0 {
		return nil, nil
	}
	text := engine.ConditionText{Syntax: sqlsplit.Oracle}
	out := &engine.TableScan{
		TableName: name, Operation: strings.TrimSpace(s.operation + " " + s.options), Rows: t.rows, Kept: s.rows,
		Loops: s.loops, Alone: s.alone, Until: s.until,
	}
	if s.few {
		out.Kept = 0
	}
	if !s.whole {
		out.Read = max(1, math.Ceil(s.looked))
	}
	if cost > 0 {
		out.Share = min(1, s.cost*s.loops/cost)
	}
	around := slices.ContainsFunc(s.below, func(c *scanRow) bool { return c.operation != "INDEX" && c.readsOuter() })
	var read []engine.Condition
	for _, filter := range s.filters {
		if _, left := valued(filter); left && around {
			return nil, passedUnread
		}
		filter, sure := r.ofScan(filter, s.alias, s.beside)
		if !sure {
			return nil, passedUnread
		}
		conditions, err := text.Conditions(filter, s.alias)
		if err != nil {
			return nil, passedUnread
		}
		for _, c := range conditions {
			if !slices.Contains(read, c) {
				read = append(read, c)
			}
		}
	}
	mismatch := func(c engine.Condition, why string) {
		if m := (engine.ColumnMismatch{Column: c.Column, Why: why}); !slices.Contains(out.Mismatches, m) {
			out.Mismatches = append(out.Mismatches, m)
		}
	}
	for _, c := range read {
		why, served := t.served(c)
		switch {
		case why != "":
			mismatch(c, why)
		case !served:
			out.Rest++
		default:
			out.Predicates = append(out.Predicates, engine.ScanPredicate{Column: c.Column, Kind: c.Kind, Values: c.Values, Unseen: c.Unseen})
		}
	}
	for _, j := range s.joins {
		condition, sure := r.ofJoin(j.condition, j.a, j.b)
		if !sure {
			return nil, passedUnread
		}
		conditions, err := text.Conditions(condition, s.alias)
		if err != nil {
			return nil, passedUnread
		}
		byTable := map[string]*engine.ScanJoin{}
		var order []string
		for _, c := range conditions {
			if c.Kind != engine.ConditionEqual || c.Value.Table == "" {
				continue
			}
			why, served := t.served(c)
			if why != "" {
				mismatch(c, why)
			}
			if !served {
				continue
			}
			join, ok := byTable[c.Value.Table]
			if !ok {
				join = &engine.ScanJoin{Rows: j.rows, Other: r.tables[c.Value.Table]}
				byTable[c.Value.Table], order = join, append(order, c.Value.Table)
			}
			join.Columns, join.Key = append(join.Columns, c.Column), append(join.Key, c.Value.Column)
		}
		for _, name := range order {
			out.Joins = append(out.Joins, *byTable[name])
		}
	}
	if s.limit > 0 && s.sort != nil {
		// An index leaves out a row whose columns are all NULL, so it gives no order of a column that may be.
		keys := make([]string, len(s.sort))
		for i, key := range s.sort {
			keys[i], _ = r.ofScan(key, s.alias, s.beside)
		}
		if sort, ok := text.SortColumns(keys, s.alias); ok && !t.columns[sort[0].Column].null {
			out.Sort, out.Limit = sort, s.limit
		}
	}
	return out, nil
}

// converted are the functions by which the server itself converts a column to what it is compared with.
var converted = map[string]struct{ kind, with string }{
	"to_number":         {heldText, "a number. Compare it with a string"},
	"to_binary_double":  {heldText, "a number. Compare it with a string"},
	"sys_op_c2c":        {heldText, "national characters (NVARCHAR2). Send the value as VARCHAR2: a setting of the driver often decides it"},
	"internal_function": {heldTime, "a time of another type. Compare it with a value of its own type"},
}

// served reports a condition that an index on its column serves, and says why where the type or the collation it is
// compared by is what keeps one from it.
func (t *scannedTable) served(c engine.Condition) (string, bool) {
	column, ok := t.columns[c.Column]
	if !ok || column.kind == "" {
		return "", false
	}
	switch c.Kind {
	case engine.ConditionEqual, engine.ConditionIn, engine.ConditionRange:
	default:
		// An index holds no row whose columns are all NULL.
		return "", false
	}
	if by, ok := converted[c.Function]; ok && by.kind == column.kind {
		with, fix, _ := strings.Cut(by.with, ". ")
		return fmt.Sprintf("The query compares %s, which is %s, with %s, so the server converts each row's value and no index on the column serves it. %s.", c.Column, column.full, with, fix), false
	}
	if c.Collated {
		return fmt.Sprintf("The query compares %s by another collation than the column's own, so an index on the column does not serve it. Compare it by the column's own, or make an index by the one the query uses.", c.Column), false
	}
	return "", c.Function == "" && c.As == ""
}

func (d *DB) ColumnFacts(ctx context.Context, columns map[engine.TableName][]string) (map[engine.TableName]map[string]engine.ColumnFact, error) {
	ctx, cancel := context.WithTimeout(ctx, reportWait)
	defer cancel()
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	out := map[engine.TableName]map[string]engine.ColumnFact{}
	for table, names := range columns {
		t, err := d.scannedTable(ctx, conn, table)
		if err != nil {
			return nil, fmt.Errorf("failed to read the columns' statistics: %w", err)
		}
		out[table] = map[string]engine.ColumnFact{}
		for _, name := range names {
			c := t.columns[name]
			f := engine.ColumnFact{
				Distinct: c.distinct, Bytes: c.bytes, Refused: c.kind == "",
				Remedy: "BEGIN SYS.DBMS_STATS.GATHER_TABLE_STATS(" + text(table.Schema) + ", " + text(table.Name) + "); END;\n/",
			}
			if t.rows > 0 {
				f.Nulls = min(1, c.nulls/t.rows)
			}
			out[table][name] = f
		}
	}
	return out, nil
}

// text is a name as a string of SQL.
func text(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
