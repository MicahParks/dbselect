package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// ForeignKey is a key that points at a table: its own table's columns, and the columns they reference.
type ForeignKey struct {
	Name       string
	Schema     string
	Table      string
	Columns    []string
	Referenced []string
	// Operators are the schemas of the operators by which each column equals the one it references, none where all are
	// the engine's own.
	Operators []string
	// Unhashed are the types of the referenced columns that a recursive UNION cannot take for want of a hash, as a cast
	// names them, each empty where it can. Nil is a key of none.
	Unhashed []string
	// OnDelete is the key's action: "no action", "restrict", "cascade", "set null", or "set default".
	OnDelete string
}

// Operator is the schema of the operator by which its column at i equals the one it references.
func (fk ForeignKey) Operator(i int) string {
	if i < len(fk.Operators) {
		return fk.Operators[i]
	}
	return ""
}

// Cascader is what an engine gives the cascade walk.
type Cascader struct {
	Dialect Dialect
	// Temp is the statement that makes t. It runs with no parameters: on SQL Server a statement with them runs in
	// a scope of its own, and its #table with it.
	Temp func(t TempTable) string
	// TempName spells a temporary table's name: #name on SQL Server.
	TempName func(name string) string
	DropTemp func(name string) string
	// Referencing lists the foreign keys that point at a table, in a stable order.
	Referencing func(ctx context.Context, schema, name string) ([]ForeignKey, error)
	// ChecksEachRow is an engine that checks a foreign key at each row, not at the statement's end, as InnoDB
	// does: a reached table whose rows reference each other loses them a depth at a time, deepest first, each
	// depth a DELETE joined to the rows' ranks as MySQL spells one (deleteRanked).
	ChecksEachRow bool
	// Recursive is an INSERT … WITH RECURSIVE as the engine runs it as deep as depth, past its own limit where it
	// has one. Nil runs it as it is.
	Recursive func(insert string, depth uint64) string
	// RecursiveUnion is an engine whose recursive CTE takes UNION, which drops a row it has seen and so ends at a
	// cycle: the rows a table's keys to itself reach are found in one statement (closeSelf). Else in a statement a
	// depth, each finding the rows the last one found reach (Loop): SQL Server and Oracle recurse by UNION ALL alone.
	RecursiveUnion bool
	// Text is the type that keeps a value whose own has no hash (ForeignKey.Unhashed).
	Text string
	// Loop, on an engine without RecursiveUnion, runs that statement a depth on the server, in one round trip
	// whatever the depth: the statement it spells runs next from depth 0, a depth at a time, until a depth inserts
	// no row. next spells the statement with its depth as the expression it is given.
	Loop func(next func(depth string) string) string
	// Shared, where set, keeps the walk's temporary tables as rows of a few, one of each shape: Oracle allows 16
	// private temporary tables a session (ORA-32460). It names t's shape, the types of its columns, and each column
	// as the shape's table keeps it and as a query reads it there. A shape's table is a table's number,
	// dbselect_set, then the shape's columns in order, then a depth (share).
	Shared func(ctx context.Context, t TempTable) (shape string, columns []SharedColumn, err error)
	// Kept, where set, is a walk that keeps the rows it reaches in Go, for an engine without a temporary table it
	// can read: Firebird 5 reads none in the transaction that made it. Temp, TempName, DropTemp, ChecksEachRow,
	// Recursive, RecursiveUnion, Loop, and Shared go unused (cascade_kept.go).
	Kept *Kept
}

// TempTable is a temporary table the walk makes empty: Columns of Schema.Table, and beside them an integer
// column, Depth, where it is named. Select and Rel are the same as a query reads them, for an engine that makes a
// table from one: each column as c.column and Depth as 0, and the table quoted, which the query names c. A shape's
// table (Cascader.Shared) is made from Select and Rel alone, its Columns its own.
type TempTable struct {
	Name          string
	Schema, Table string
	Columns       []string
	Depth         string
	Select, Rel   string
}

// SharedColumn is a column of a temporary table as its shape's table keeps it, Expr an expression of c, and how a query
// reads it there: as it is where Read is nil.
type SharedColumn struct {
	Expr string
	Read func(column string) string
}

// CascadeConn runs a walk's statements on one connection, inside the caller's transaction.
type CascadeConn interface {
	// Exec runs a statement and reports the rows it changed.
	Exec(ctx context.Context, query string, args []*dbselectv1.Cell) (int64, error)
	Count(ctx context.Context, query string, args []*dbselectv1.Cell) (uint64, error)
	// Texts reads at most limit rows, each column as text and NULL as NULL.
	Texts(ctx context.Context, query string, args []*dbselectv1.Cell, limit int) ([][]string, error)
}

// Cascade is a walk from the rows a delete names through every foreign key that reaches them: the tables it
// reaches, each with the rows it would lose. A reached table's rows are those its incoming keys match in the
// tables they point at, filtered from the table itself, so no row is counted twice and none needs an identity.
// A table whose rows other keys reference keeps those rows' referenced columns in a temporary table, filled again
// whenever the tables that reach it grow, until none does: a cycle ends. A table's keys to itself are followed to
// their end each time, into a closure of its own: a chain through them is not a round a level.
type Cascade struct {
	c    Cascader
	conn CascadeConn
	// values is conn where the walk keeps its rows in Go (Cascader.Kept).
	values KeptConn
	nodes  []*cascadeNode
	// temps are the temporary tables made, which Close drops; tables are the walk's own by name, as its statements
	// spell them; shapes are the shapes of the tables made where they are shared.
	temps  []string
	tables map[string]*temp
	shapes []string
}

// temp is one of the walk's temporary tables as its statements spell it: where they are shared (Cascader.Shared),
// a table's rows among the others of its shape's table.
type temp struct {
	// into is what an INSERT … SELECT fills, and head what its SELECT gives before the table's own columns: its
	// number, where shared.
	into, head string
	// from is the table as a query reads it, its columns by their own names and its depth.
	from string
	// clear empties it.
	clear string
}

type cascadeNode struct {
	schema, name string
	depth        uint32
	constraint   string
	viaSchema    string
	viaName      string
	onDelete     string
	// seed is the root's own rows: its row key's columns and each row's values.
	seedKey  []string
	seedRows []*dbselectv1.RowKey
	in       []cascadeEdge
	// out are the keys that point at this table, and needed the columns they reference: what its temp holds.
	out    []ForeignKey
	needed []string
	temp   *temp
	// closure is the temporary table of what its keys to itself match (closeSelf).
	closure *temp
	rows    uint64
	// Where the walk keeps its rows in Go (Cascader.Kept): kept are its rows by columns, those its seed, its
	// incoming keys, and the keys that point at it read, each row alike in them once; closed is its closure, the
	// columns its keys to itself reference of every row they reach (closeKept).
	columns []string
	kept    [][]any
	closed  [][]any
}

type cascadeEdge struct {
	parent *cascadeNode
	fk     ForeignKey
}

// Walk finds what deleting the rows keyed by key in schema.name reaches. Close drops its temporary tables.
func (c Cascader) Walk(ctx context.Context, conn CascadeConn, schema, name string, key []string, keys []*dbselectv1.RowKey) (*Cascade, error) {
	if len(keys) == 0 {
		return nil, errors.New("nothing to delete")
	}
	for _, k := range keys {
		if err := CheckKey(key, k); err != nil {
			return nil, err
		}
		if len(k.GetCells()) != len(key) {
			return nil, fmt.Errorf("the row key has %d values but %d columns", len(k.GetCells()), len(key))
		}
	}
	w := &Cascade{c: c, conn: conn, tables: map[string]*temp{}}
	if c.Kept != nil {
		var ok bool
		if w.values, ok = conn.(KeptConn); !ok {
			return nil, errors.New("the connection reads no driver's values, which a walk that keeps its rows needs")
		}
	}
	root, err := w.node(ctx, schema, name)
	if err != nil {
		return w, err
	}
	root.seedKey = key
	if root.seedRows, err = c.Dialect.sendKeys(key, keys); err != nil {
		return w, err
	}
	if err := w.unmistaken(ctx, root); err != nil {
		return w, err
	}
	if _, err := w.rebuild(ctx, root); err != nil {
		return w, err
	}
	queue := []*cascadeNode{root}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, fk := range parent.out {
			child := w.find(fk.Schema, fk.Table)
			if child == parent {
				continue
			}
			if child == nil {
				if child, err = w.node(ctx, fk.Schema, fk.Table); err != nil {
					return w, err
				}
				child.depth, child.constraint, child.onDelete = parent.depth+1, fk.Name, fk.OnDelete
				child.viaSchema, child.viaName = parent.schema, parent.name
			}
			if !slices.ContainsFunc(child.in, func(e cascadeEdge) bool { return e.parent == parent && e.fk.Name == fk.Name }) {
				child.in = append(child.in, cascadeEdge{parent: parent, fk: fk})
			}
			grew, err := w.rebuild(ctx, child)
			if err != nil {
				return w, err
			}
			if grew && !slices.Contains(queue, child) {
				queue = append(queue, child)
			}
		}
	}
	return w, nil
}

func (w *Cascade) find(schema, name string) *cascadeNode {
	for _, n := range w.nodes {
		if n.schema == schema && n.name == name {
			return n
		}
	}
	return nil
}

func (w *Cascade) node(ctx context.Context, schema, name string) (*cascadeNode, error) {
	out, err := w.c.Referencing(ctx, schema, name)
	if err != nil {
		return nil, fmt.Errorf("failed to list foreign keys: %w", err)
	}
	out = slices.DeleteFunc(out, keeps)
	n := &cascadeNode{schema: schema, name: name, out: out, needed: referenced(out)}
	for _, fk := range out {
		if fk.Schema == schema && fk.Table == name {
			n.in = append(n.in, cascadeEdge{parent: n, fk: fk})
		}
	}
	w.nodes = append(w.nodes, n)
	return n, nil
}

// keeps is a key whose rows outlive the rows they reference: the database sets their columns, and they never block
// a delete, so the walk neither deletes them nor follows them on.
func keeps(fk ForeignKey) bool {
	return fk.OnDelete == "set null" || fk.OnDelete == "set default"
}

// predicate is the rows of n, which target names: its seed, and every row an incoming key matches, a key to n
// itself in n's closure. A key whose parent holds no temporary table yet matches nothing.
func (w *Cascade) predicate(n *cascadeNode, target string) (string, []*dbselectv1.Cell) {
	q := w.c.Dialect.Quote
	var parts []string
	var args []*dbselectv1.Cell
	if len(n.seedKey) > 0 {
		var rows []string
		for _, k := range n.seedRows {
			rows = append(rows, "("+w.keyed(n, target, k, &args)+")")
		}
		parts = append(parts, strings.Join(rows, " OR "))
	}
	// A temporary table once, whatever keys match it: MySQL reads one once a statement (error 1137).
	var temps []*temp
	keys := map[*temp][]ForeignKey{}
	for _, e := range n.in {
		t := e.parent.temp
		if e.parent == n {
			t = n.closure
		}
		if t == nil {
			continue
		}
		if _, ok := keys[t]; !ok {
			temps = append(temps, t)
		}
		keys[t] = append(keys[t], e.fk)
	}
	for _, t := range temps {
		// IN where it can, not EXISTS: OR keeps MySQL from a semi-join, so it ran the EXISTS once a row, and IN
		// against the temporary table materialized and indexed: 6.9 s and 53 ms to preview a chain of 10,000
		// (2026-11-23).
		if fks := keys[t]; len(fks) == 1 && len(fks[0].Columns) == 1 {
			parts = append(parts, w.c.Dialect.Within(target+"."+q(fks[0].Columns[0]), fks[0].Operator(0), "SELECT p."+q(fks[0].Referenced[0])+" FROM "+t.from+" p"))
			continue
		}
		parts = append(parts, "EXISTS (SELECT 1 FROM "+t.from+" p WHERE "+w.anyOf(keys[t], "p", target)+")")
	}
	if len(parts) == 0 {
		return "1 " + w.c.Dialect.Op("", "=") + " 0", nil
	}
	return strings.Join(parts, " OR "), args
}

// keyed is the row of n, which target names, that a key of its seed finds.
func (w *Cascade) keyed(n *cascadeNode, target string, key *dbselectv1.RowKey, args *[]*dbselectv1.Cell) string {
	d := w.c.Dialect
	eq := make([]string, len(n.seedKey))
	for i, col := range n.seedKey {
		cell := key.GetCells()[i]
		*args = append(*args, cell)
		eq[i] = d.equal(col, target+"."+d.Quote(col), []string{d.sought(col, d.Param(len(*args)))}, []string{cell.GetText()})
	}
	return strings.Join(eq, " AND ")
}

// unmistaken refuses a key that finds more rows than were named by it. Values of several types that one column holds
// may be shown alike, as a number and its text are, and a delete of one would take the others.
func (w *Cascade) unmistaken(ctx context.Context, n *cascadeNode) error {
	if !slices.ContainsFunc(n.seedKey, func(col string) bool { return w.c.Dialect.loose[col].Equal != nil }) {
		return nil
	}
	named := map[string]uint64{}
	texts := func(k *dbselectv1.RowKey) string {
		out := make([]string, len(k.GetCells()))
		for i, c := range k.GetCells() {
			out[i] = c.GetText()
		}
		return fmt.Sprintf("%q", out)
	}
	for _, k := range n.seedRows {
		named[texts(k)]++
	}
	rel := w.c.Dialect.Quote(n.schema, n.name)
	for _, k := range n.seedRows {
		at := texts(k)
		if _, ok := named[at]; !ok || w.alone(n, k) {
			continue
		}
		var args []*dbselectv1.Cell
		where := w.keyed(n, "c", k, &args)
		rows, err := w.conn.Count(ctx, "SELECT "+w.c.Dialect.Func("COUNT")+"(*) FROM "+rel+" c WHERE "+where, args)
		if err != nil {
			return err
		}
		if rows > named[at] {
			return fmt.Errorf("%d rows of %s have keys that are shown alike, %s, so nothing was changed: a delete of one would take the others", rows, rel, strings.Trim(at, "[]"))
		}
		delete(named, at)
	}
	return nil
}

// alone reports whether no value but its own is shown as any of k's.
func (w *Cascade) alone(n *cascadeNode, k *dbselectv1.RowKey) bool {
	for i, col := range n.seedKey {
		if !w.c.Dialect.alone(col, k.GetCells()[i].GetText()) {
			return false
		}
	}
	return true
}

// referenced is the columns keys reference, each once.
func referenced(keys []ForeignKey) []string {
	var out []string
	for _, fk := range keys {
		for _, col := range fk.Referenced {
			if !slices.Contains(out, col) {
				out = append(out, col)
			}
		}
	}
	return out
}

// list is columns of alias, or bare where alias is empty.
func (w *Cascade) list(alias string, columns []string) string {
	out := make([]string, len(columns))
	for i, col := range columns {
		out[i] = w.c.Dialect.Quote(col)
		if alias != "" {
			out[i] = alias + "." + out[i]
		}
	}
	return strings.Join(out, ", ")
}

// anyOf is a row of child matching a row of parent through any of keys.
func (w *Cascade) anyOf(keys []ForeignKey, parent, child string) string {
	var any []string
	for _, fk := range keys {
		any = append(any, "("+w.equal(parent, child, fk.Referenced, fk.Columns, fk.Operators)+")")
	}
	return strings.Join(any, " OR ")
}

// equal is l's columns of left equal to r's of right, by the operators of schemas.
func (w *Cascade) equal(left, right string, l, r, schemas []string) string {
	eq := make([]string, len(l))
	for i := range l {
		eq[i] = left + "." + w.c.Dialect.Quote(l[i]) + " " + w.c.Dialect.Op(ForeignKey{Operators: schemas}.Operator(i), "=") + " " + right + "." + w.c.Dialect.Quote(r[i])
	}
	return strings.Join(eq, " AND ")
}

// rebuild finds n's rows again, into its temporary table where other keys reference them, and reports whether
// they grew.
func (w *Cascade) rebuild(ctx context.Context, n *cascadeNode) (bool, error) {
	if w.c.Kept != nil {
		return w.keep(ctx, n)
	}
	rel := w.c.Dialect.Quote(n.schema, n.name)
	if self := n.self(); len(self) > 0 {
		if err := w.closeSelf(ctx, n, rel, self); err != nil {
			return false, err
		}
	}
	where, args := w.predicate(n, "c")
	from := "FROM " + rel + " c WHERE " + where
	if len(n.needed) == 0 {
		rows, err := w.conn.Count(ctx, "SELECT "+w.c.Dialect.Func("COUNT")+"(*) "+from, args)
		if err != nil || rows <= n.rows {
			return false, err
		}
		n.rows = rows
		return true, nil
	}
	temp, err := w.empty(ctx, fmt.Sprintf("dbselect_cascade_%d", slices.Index(w.nodes, n)), n, n.needed, false)
	if err != nil {
		return false, err
	}
	rows, err := w.conn.Exec(ctx, "INSERT INTO "+temp.into+" SELECT "+temp.head+w.list("c", n.needed)+" "+from, args)
	if err != nil {
		return false, err
	}
	grew := uint64(rows) > n.rows
	n.temp, n.rows = temp, uint64(rows)
	return grew, nil
}

// empty makes name an empty temporary table of columns of n, and of a depth beside them, the first time, and
// empties it after: a table is one temporary table, however often its rows are found again, as Oracle allows 16
// a session (2026-11-23).
func (w *Cascade) empty(ctx context.Context, name string, n *cascadeNode, columns []string, depth bool) (*temp, error) {
	if t, ok := w.tables[name]; ok {
		_, err := w.conn.Exec(ctx, t.clear, nil)
		return t, err
	}
	t := TempTable{Name: w.c.TempName(name), Schema: n.schema, Table: n.name, Columns: columns, Select: w.list("c", columns), Rel: w.c.Dialect.Quote(n.schema, n.name)}
	if depth {
		t.Depth = depthColumn
		t.Select += ", 0 AS " + depthColumn
	}
	spelled := &temp{into: t.Name, from: t.Name, clear: "DELETE FROM " + t.Name}
	if w.c.Shared != nil {
		var err error
		if spelled, err = w.share(ctx, t); err != nil {
			return nil, err
		}
	} else if err := w.make(ctx, t); err != nil {
		return nil, err
	}
	w.tables[name] = spelled
	return spelled, nil
}

// make makes t.
func (w *Cascade) make(ctx context.Context, t TempTable) error {
	if _, err := w.conn.Exec(ctx, w.c.Temp(t), nil); err != nil {
		return err
	}
	w.temps = append(w.temps, t.Name)
	return nil
}

// setColumn is a table's number in a shape's table.
const setColumn = "dbselect_set"

// share is t as rows of its shape's table, made the first time the shape is seen from t's own columns: its number,
// dbselect_set, then each column as dbselect_c1 and on, then a depth, which a table of no depth leaves NULL.
func (w *Cascade) share(ctx context.Context, t TempTable) (*temp, error) {
	shape, exprs, err := w.c.Shared(ctx, t)
	if err != nil {
		return nil, fmt.Errorf("failed to make a temporary table: %w", err)
	}
	if len(exprs) != len(t.Columns) {
		return nil, fmt.Errorf("the shape of %s has %d columns but the table %d", t.Rel, len(exprs), len(t.Columns))
	}
	positions := make([]string, len(exprs))
	for i := range exprs {
		positions[i] = fmt.Sprintf("dbselect_c%d", i+1)
	}
	index := slices.Index(w.shapes, shape)
	if index < 0 {
		index = len(w.shapes)
	}
	table := w.c.TempName(fmt.Sprintf("dbselect_cascade_shape_%d", index))
	if index == len(w.shapes) {
		selected := make([]string, len(exprs))
		for i, expr := range exprs {
			selected[i] = expr.Expr + " AS " + positions[i]
		}
		shared := TempTable{
			Name:    table,
			Schema:  t.Schema,
			Table:   t.Table,
			Columns: append([]string{setColumn}, positions...),
			Depth:   depthColumn,
			Select:  "0 AS " + setColumn + ", " + strings.Join(selected, ", ") + ", 0 AS " + depthColumn,
			Rel:     t.Rel,
		}
		if err := w.make(ctx, shared); err != nil {
			return nil, err
		}
		w.shapes = append(w.shapes, shape)
	}
	set := len(w.tables) + 1
	into := append([]string{setColumn}, positions...)
	read := make([]string, len(positions))
	for i, position := range positions {
		read[i] = position
		if exprs[i].Read != nil {
			read[i] = exprs[i].Read(position)
		}
		read[i] += " AS " + w.c.Dialect.Quote(t.Columns[i])
	}
	if t.Depth != "" {
		into = append(into, depthColumn)
		read = append(read, depthColumn)
	}
	where := fmt.Sprintf(" WHERE %s = %d", setColumn, set)
	return &temp{
		into:  table + " (" + strings.Join(into, ", ") + ")",
		head:  strconv.Itoa(set) + ", ",
		from:  "(SELECT " + strings.Join(read, ", ") + " FROM " + table + where + ")",
		clear: "DELETE FROM " + table + where,
	}, nil
}

// closeSelf finds n's closure: the columns n's keys to itself reference, of every row they reach from the rows the
// seed and the other keys find, in a temporary table of its own. Rows alike in those columns are one row there,
// NULLs alike: a key matches them alike.
func (w *Cascade) closeSelf(ctx context.Context, n *cascadeNode, rel string, self []ForeignKey) error {
	identity := referenced(self)
	// Without a closure, n's keys to itself match nothing: where is what the seed and the other keys find.
	n.closure = nil
	where, args := w.predicate(n, "c")
	name := fmt.Sprintf("dbselect_cascade_%d_closure", slices.Index(w.nodes, n))
	if w.c.RecursiveUnion {
		closure, err := w.empty(ctx, name, n, identity, false)
		if err != nil {
			return err
		}
		kept, read, from := w.list("c", identity), w.list("", identity), "dbselect_closure"
		if types := unhashed(self); len(types) > 0 {
			kept, read = w.asText(identity, types)
			from = "(SELECT " + read + " FROM dbselect_closure)"
		}
		insert := "INSERT INTO " + closure.into + " WITH RECURSIVE dbselect_closure (" + w.list("", identity) + ") AS (SELECT " +
			kept + " FROM " + rel + " c WHERE " + where + " UNION SELECT " + kept + " FROM " + rel +
			" c JOIN " + from + " r ON " + w.anyOf(self, "r", "c") + ") SELECT " + closure.head + read + " FROM dbselect_closure"
		if w.c.Recursive != nil {
			insert = w.c.Recursive(insert, math.MaxUint32)
		}
		if _, err := w.conn.Exec(ctx, insert, args); err != nil {
			return err
		}
		n.closure = closure
		return nil
	}
	closure, err := w.empty(ctx, name, n, identity, true)
	if err != nil {
		return err
	}
	same := make([]string, len(identity))
	for i, col := range identity {
		same[i] = fmt.Sprintf("(s.%[1]s = c.%[1]s OR s.%[1]s IS NULL AND c.%[1]s IS NULL)", w.c.Dialect.Quote(col))
	}
	found, err := w.conn.Exec(ctx, "INSERT INTO "+closure.into+" SELECT DISTINCT "+closure.head+w.list("c", identity)+", 0 FROM "+rel+" c WHERE "+where, args)
	// One text for every depth, the depth a variable or a bind, which a server compiles once: SQL Server took
	// 7.7 s for a chain of 1,200 with the depth written in, and 1 s so (2026-11-23).
	next := func(depth string) string {
		return fmt.Sprintf("INSERT INTO %s SELECT DISTINCT %s%s, r.%s + 1 FROM %s c JOIN %s r ON %s WHERE r.%s = %s AND NOT EXISTS (SELECT 1 FROM %s s WHERE %s)",
			closure.into, closure.head, w.list("c", identity), depthColumn, rel, closure.from, w.anyOf(self, "r", "c"), depthColumn, depth,
			closure.from, strings.Join(same, " AND "))
	}
	if err == nil && found > 0 {
		_, err = w.conn.Exec(ctx, w.c.Loop(next), nil)
	}
	if err != nil {
		return err
	}
	n.closure = closure
	return nil
}

// unhashed are the columns keys reference whose types have no hash, each with its type.
func unhashed(keys []ForeignKey) map[string]string {
	out := map[string]string{}
	for _, fk := range keys {
		for i, of := range fk.Unhashed {
			if of != "" {
				out[fk.Referenced[i]] = of
			}
		}
	}
	return out
}

// asText is columns of c as a recursive UNION keeps them, those of types as their text, and as they are read back.
func (w *Cascade) asText(columns []string, types map[string]string) (kept, read string) {
	keeps, reads := make([]string, len(columns)), make([]string, len(columns))
	for i, column := range columns {
		name := w.c.Dialect.Quote(column)
		keeps[i], reads[i] = "c."+name, name
		if of := types[column]; of != "" {
			keeps[i], reads[i] = "CAST(c."+name+" AS "+w.c.Text+")", "CAST("+name+" AS "+of+") AS "+name
		}
	}
	return strings.Join(keeps, ", "), strings.Join(reads, ", ")
}

// Close drops the walk's temporary tables, as an engine whose temporary tables outlive a transaction needs.
func (w *Cascade) Close(ctx context.Context) {
	for _, temp := range w.temps {
		_, _ = w.conn.Exec(context.WithoutCancel(ctx), w.c.DropTemp(temp), nil)
	}
	w.temps = nil
}

// Dependents are the tables that would lose rows, the target first.
func (w *Cascade) Dependents() []*dbselectv1.DependentRows {
	var out []*dbselectv1.DependentRows
	for i, n := range w.nodes {
		if i > 0 && n.rows == 0 {
			continue
		}
		out = append(out, dbselectv1.DependentRows_builder{
			Schema:     proto.String(n.schema),
			Name:       proto.String(n.name),
			Constraint: proto.String(n.constraint),
			ViaSchema:  proto.String(n.viaSchema),
			ViaName:    proto.String(n.viaName),
			OnDelete:   proto.String(n.onDelete),
			Depth:      proto.Uint32(n.depth),
			RowCount:   proto.Uint64(n.rows),
		}.Build())
	}
	return out
}

// Delete deletes what the walk reached, each table after the tables that reference it (order), and refuses unless
// each loses exactly the rows the walk counted. It returns the rows deleted and a line for each table.
func (w *Cascade) Delete(ctx context.Context) (uint64, []string, error) {
	var total uint64
	var log []string
	for _, n := range w.order() {
		if n.rows == 0 {
			continue
		}
		rel := w.c.Dialect.Quote(n.schema, n.name)
		var deleted int64
		var err error
		depths := 1
		switch self := n.self(); {
		case w.c.Kept != nil:
			deleted, depths, err = w.deleteKept(ctx, n, rel, self)
		case w.c.ChecksEachRow && len(self) > 0:
			deleted, depths, err = w.deleteRanked(ctx, n, rel, self)
		default:
			where, args := w.predicate(n, rel)
			deleted, err = w.conn.Exec(ctx, "DELETE FROM "+rel+" WHERE "+where, args)
		}
		if err != nil {
			return 0, nil, err
		}
		if uint64(deleted) != n.rows {
			return 0, nil, fmt.Errorf("%s changed while deleting (%d rows found, %d deleted), so nothing was changed", rel, n.rows, deleted)
		}
		total += uint64(deleted)
		via := ""
		if n.constraint != "" {
			via = fmt.Sprintf(" referencing %s via %s", w.c.Dialect.Quote(n.viaSchema, n.viaName), n.constraint)
		}
		if depths > 1 {
			via += fmt.Sprintf(", deepest first in %d statements", depths)
		}
		log = append(log, fmt.Sprintf("DELETE FROM %s; -- %d rows%s", rel, deleted, via))
	}
	return total, log, nil
}

// order is the reached tables as Delete takes them: each after every table whose keys reference it, deepest first
// among those free to go, and the deepest of a cycle through other tables first. A table's depth is where the walk
// first found it, not the longest path to it: one reached at once and through a chain of others went before the
// chain's last table, which its rows reference, until 2026-11-24.
func (w *Cascade) order() []*cascadeNode {
	left := slices.Clone(w.nodes)
	slices.SortStableFunc(left, func(a, b *cascadeNode) int { return cmp.Compare(b.depth, a.depth) })
	references := func(child, parent *cascadeNode) bool {
		return child != parent && slices.ContainsFunc(child.in, func(e cascadeEdge) bool { return e.parent == parent })
	}
	out := make([]*cascadeNode, 0, len(left))
	for len(left) > 0 {
		next := max(slices.IndexFunc(left, func(n *cascadeNode) bool {
			return !slices.ContainsFunc(left, func(c *cascadeNode) bool { return references(c, n) })
		}), 0)
		out = append(out, left[next])
		left = slices.Delete(left, next, next+1)
	}
	return out
}

// self are the keys by which n's rows reference n's rows.
func (n *cascadeNode) self() []ForeignKey {
	var out []ForeignKey
	for _, e := range n.in {
		if e.parent == n {
			out = append(out, e.fk)
		}
	}
	return out
}

// depthColumn is a row's depth beside the columns its table's keys to itself reference: in a closure found a
// depth a statement, the statement that found it; in deleteRanked's ranks, its rank.
const depthColumn = "dbselect_depth"

// deleteRanked deletes n's reached rows a depth at a time, deepest first, so that each row's foreign key is
// checked after every row that references it is gone, on an engine that checks one at each row. A row's depth
// is the longest chain of reached rows above it through self, n's keys to itself, ranked by a recursive CTE
// into a temporary table: its roots are the rows whose parents are not reached, and the chains go no deeper
// than the rows reached, since a longer one repeats a row. A row in a cycle has no root, or a chain that long,
// and is refused as ErrCycle. It returns the rows deleted and the statements that deleted them.
func (w *Cascade) deleteRanked(ctx context.Context, n *cascadeNode, rel string, self []ForeignKey) (int64, int, error) {
	identity := referenced(self)
	columns := func(alias string) string { return w.list(alias, identity) }
	index := slices.Index(w.nodes, n)
	where, args := w.predicate(n, "c")
	reached, err := w.empty(ctx, fmt.Sprintf("dbselect_cascade_%d_reached", index), n, identity, false)
	if err != nil {
		return 0, 0, err
	}
	if _, err := w.conn.Exec(ctx, "INSERT INTO "+reached.into+" SELECT "+reached.head+columns("c")+" FROM "+rel+" c WHERE "+where, args); err != nil {
		return 0, 0, err
	}
	ranks, err := w.empty(ctx, fmt.Sprintf("dbselect_cascade_%d_ranks", index), n, identity, true)
	if err != nil {
		return 0, 0, err
	}

	steps := []string{"SELECT " + columns("c") + ", 0 FROM " + rel + " c WHERE (" + where + ") AND NOT EXISTS (SELECT 1 FROM " +
		reached.from + " s WHERE " + w.anyOf(self, "s", "c") + ")"}
	for _, fk := range self {
		steps = append(steps, fmt.Sprintf("SELECT %s, r.%s + 1 FROM dbselect_ranked r JOIN %s c ON %s WHERE r.%s < %d",
			columns("c"), depthColumn, rel, w.equal("c", "r", fk.Columns, fk.Referenced, fk.Operators), depthColumn, n.rows))
	}
	list := columns("")
	rank := "INSERT INTO " + ranks.into + " WITH RECURSIVE dbselect_ranked (" + list + ", " + depthColumn + ") AS (" +
		strings.Join(steps, " UNION ALL ") + ") SELECT " + ranks.head + list + ", MAX(" + depthColumn + ") FROM dbselect_ranked GROUP BY " + list
	if w.c.Recursive != nil {
		rank = w.c.Recursive(rank, n.rows)
	}
	if _, err := w.conn.Exec(ctx, rank, args); err != nil {
		return 0, 0, err
	}

	ranked, err := w.conn.Count(ctx, "SELECT COUNT(*) FROM "+ranks.from+fmt.Sprintf(" l WHERE l.%s < %d", depthColumn, n.rows), nil)
	if err != nil {
		return 0, 0, err
	}
	if ranked < n.rows {
		return 0, 0, w.cycle(ctx, n, rel, self, where, args, ranks, identity)
	}
	deepest, err := w.conn.Count(ctx, "SELECT COALESCE(MAX(l."+depthColumn+"), 0) FROM "+ranks.from+" l", nil)
	if err != nil {
		return 0, 0, err
	}
	// A join, not IN or EXISTS, which a depth's DELETE may run once for each row of the table: MariaDB 11.8 a
	// correlated EXISTS, 0.12 s a depth on a chain of 1,200 (2026-11-22), and MariaDB before 11.1, which makes no
	// semi-join of a single-table DELETE, IN too, the chain's test 1.3 s on 10.6 with the ranks indexed and 0.65 s
	// so (2026-11-26).
	var deleted int64
	for depth := int64(deepest); depth >= 0; depth-- {
		gone, err := w.conn.Exec(ctx, fmt.Sprintf("DELETE c FROM %s c JOIN %s l ON %s WHERE l.%s = %d",
			rel, ranks.from, w.equal("c", "l", identity, identity, nil), depthColumn, depth), nil)
		if err != nil {
			return 0, 0, err
		}
		deleted += gone
	}
	return deleted, int(deepest) + 1, nil
}

// cycleRows is how many of a cycle's rows ErrCycle names.
const cycleRows = 5

// cycle is ErrCycle naming n's table, its keys to itself, and the first of the rows that could not be ranked: the
// reached rows with no depth, else the ones whose chain was as long as the rows reached.
func (w *Cascade) cycle(ctx context.Context, n *cascadeNode, rel string, self []ForeignKey, where string, args []*dbselectv1.Cell,
	ranks *temp, identity []string) error {
	rows, err := w.conn.Texts(ctx, "SELECT "+w.list("c", identity)+" FROM "+rel+" c WHERE ("+where+") AND NOT EXISTS (SELECT 1 FROM "+
		ranks.from+" l WHERE "+w.equal("l", "c", identity, identity, nil)+") ORDER BY "+w.list("c", identity), args, cycleRows+1)
	if err == nil && len(rows) == 0 {
		rows, err = w.conn.Texts(ctx, "SELECT "+w.list("l", identity)+" FROM "+ranks.from+fmt.Sprintf(" l WHERE l.%s >= %d ORDER BY ", depthColumn, n.rows)+w.list("l", identity), nil, cycleRows+1)
	}
	if err != nil {
		return err
	}
	return cycleError(rel, self, identity, rows)
}

// cycleError is ErrCycle naming rel's table, its keys to itself, and the first of rows, each its identity's values.
func cycleError(rel string, self []ForeignKey, identity []string, rows [][]string) error {
	names := make([]string, 0, len(self))
	for _, fk := range self {
		names = append(names, fk.Name)
	}
	keys := make([]string, 0, cycleRows)
	for i, row := range rows {
		if i == cycleRows {
			keys = append(keys, "…")
			break
		}
		keys = append(keys, "("+strings.Join(row, ", ")+")")
	}
	return fmt.Errorf("%w: %s's rows %s by (%s) reference each other through %s, and this database checks each row as it is deleted, so none can go first; nothing was changed",
		ErrCycle, rel, strings.Join(keys, ", "), strings.Join(identity, ", "), strings.Join(names, " and "))
}
