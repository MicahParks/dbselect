package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Kept is a walk that keeps the rows it reaches in Go and filters each next table by their keys as parameters, for
// an engine without a temporary table it can read. A statement holds at most Params parameters and Length bytes of
// text: a filter past either is split across statements, each a batch of its keys. A table whose rows reference
// each other loses them deepest first, ranked in Go, and a cycle of them is refused as ErrCycle: a batch may hold a
// row without the rows that reference it, so no database's check at a statement's end would save it.
type Kept struct {
	Params, Length int
}

// KeptConn is a CascadeConn that reads a row as the driver gives its values, which go back as parameters as they
// came, so a key matches whatever its type, bytes among them. ExecValues counts what the driver reports.
type KeptConn interface {
	Values(ctx context.Context, query string, args []any) ([][]any, error)
	ExecValues(ctx context.Context, query string, args []any) (int64, error)
}

// Arg is a cell as a driver's argument: its text, or nil for NULL.
func Arg(c *dbselectv1.Cell) any {
	if c == nil || c.GetIsNull() {
		return nil
	}
	return c.GetText()
}

// match is one way a kept walk finds a table's rows: its columns equal to one of tuples.
type match struct {
	columns []string
	tuples  [][]any
	// seed is the root's row keys, the client's text, each parameter rendered by Dialect.value.
	seed bool
}

// batch is one statement of a kept walk and its arguments.
type batch struct {
	sql  string
	args []any
}

// keep finds n's rows again where the walk keeps them in Go, and reports whether they grew.
func (w *Cascade) keep(ctx context.Context, n *cascadeNode) (bool, error) {
	rel := w.c.Dialect.Quote(n.schema, n.name)
	if self := n.self(); len(self) > 0 {
		if err := w.closeKept(ctx, n, rel, self); err != nil {
			return false, err
		}
	}
	columns := n.read()
	kept, rows, err := w.found(ctx, rel, columns, w.matches(n))
	if err != nil {
		return false, err
	}
	grew := rows > n.rows
	n.columns, n.kept, n.rows = columns, kept, rows
	return grew, nil
}

// read is the columns a kept walk reads n's rows by: its seed's, its incoming keys', and those the keys that point
// at it reference, each once. Rows alike in them are matched alike by every key.
func (n *cascadeNode) read() []string {
	out := slices.Clone(n.seedKey)
	add := func(columns []string) {
		for _, col := range columns {
			if !slices.Contains(out, col) {
				out = append(out, col)
			}
		}
	}
	for _, e := range n.in {
		add(e.fk.Columns)
	}
	add(n.needed)
	return out
}

// matches are the ways a kept walk finds n's rows: its seed, and every row an incoming key matches in the rows its
// parent kept, a key to n itself in n's closure. A key whose parent has no rows yet matches nothing.
func (w *Cascade) matches(n *cascadeNode) []match {
	var out []match
	if len(n.seedKey) > 0 {
		tuples := make([][]any, len(n.seedRows))
		for i, k := range n.seedRows {
			for _, c := range k.GetCells() {
				tuples[i] = append(tuples[i], Arg(c))
			}
		}
		out = append(out, match{columns: n.seedKey, tuples: tuples, seed: true})
	}
	for _, e := range n.in {
		columns, rows := e.parent.columns, e.parent.kept
		if e.parent == n {
			columns, rows = referenced(n.self()), n.closed
		}
		out = append(out, match{columns: e.fk.Columns, tuples: project(columns, rows, e.fk.Referenced)})
	}
	return out
}

// project is rows, of columns, as their values of want, each once: a row with a NULL among them matches no key.
func project(columns []string, rows [][]any, want []string) [][]any {
	at := positions(columns, want)
	seen := map[string]bool{}
	var out [][]any
	for _, row := range rows {
		tuple, ok := pick(row, at)
		if !ok {
			continue
		}
		if k := keyOf(tuple); !seen[k] {
			seen[k] = true
			out = append(out, tuple)
		}
	}
	return out
}

// positions is where each of want is in columns.
func positions(columns, want []string) []int {
	out := make([]int, len(want))
	for i, col := range want {
		out[i] = slices.Index(columns, col)
	}
	return out
}

// pick is row's values at, and false if one is NULL.
func pick(row []any, at []int) ([]any, bool) {
	out := make([]any, len(at))
	for i, p := range at {
		if out[i] = row[p]; out[i] == nil {
			return nil, false
		}
	}
	return out, true
}

// found reads the rows of rel that any of matches finds, each alike in columns once, and how many rows of rel they
// stand for. A batch's rows may be another's too, so each batch reads its rows grouped by columns with their count:
// rows alike in columns are found alike by every match, which reads no other column.
func (w *Cascade) found(ctx context.Context, rel string, columns []string, matches []match) ([][]any, uint64, error) {
	list := w.list("c", columns)
	seen := map[string]bool{}
	var out [][]any
	var total uint64
	for _, b := range w.batches(matches, "c", func(where string) string {
		return "SELECT " + list + ", " + w.c.Dialect.Func("COUNT") + "(*) FROM " + rel + " c WHERE " + where + " GROUP BY " + list
	}) {
		rows, err := w.values.Values(ctx, b.sql, b.args)
		if err != nil {
			return nil, 0, err
		}
		for _, row := range rows {
			values := row[:len(columns)]
			if k := keyOf(values); seen[k] {
				continue
			} else {
				seen[k] = true
			}
			n, err := count(row[len(columns)])
			if err != nil {
				return nil, 0, err
			}
			out = append(out, values)
			total += n
		}
	}
	return out, total, nil
}

// batches is stmt of the rows matches find on target, a statement for each batch of their tuples within the walk's
// bounds (Kept), each batch's matches joined by OR. A tuple past the bounds alone is a batch of its own, for the
// database to refuse. No tuple is no statement: nothing is found.
func (w *Cascade) batches(matches []match, target string, stmt func(where string) string) []batch {
	q := w.c.Dialect.Quote
	room := w.c.Kept.Length - len(stmt(""))
	var out []batch
	var parts, open []string
	var args []any
	size := 0
	var head, sep, tail string
	closeMatch := func() {
		if len(open) > 0 {
			parts = append(parts, head+strings.Join(open, sep)+tail)
			open = nil
		}
	}
	flush := func() {
		closeMatch()
		if len(parts) > 0 {
			out = append(out, batch{sql: stmt(strings.Join(parts, " OR ")), args: args})
		}
		parts, args, size = nil, nil, 0
	}
	piece := func(m match, first int) string {
		if len(m.columns) == 1 {
			return w.param(m, 0, first)
		}
		eq := make([]string, len(m.columns))
		for i, col := range m.columns {
			eq[i] = target + "." + q(col) + " = " + w.param(m, i, first+i)
		}
		return "(" + strings.Join(eq, " AND ") + ")"
	}
	for _, m := range matches {
		head, sep, tail = "", " OR ", ""
		if len(m.columns) == 1 {
			head, sep, tail = target+"."+q(m.columns[0])+" IN (", ", ", ")"
		}
		for _, tuple := range m.tuples {
			p := piece(m, len(args)+1)
			cost := len(p) + len(sep)
			if len(open) == 0 {
				cost += len(head) + len(tail) + len(" OR ")
			}
			if len(args) > 0 && (len(args)+len(tuple) > w.c.Kept.Params || size+cost > room) {
				flush()
				p = piece(m, 1)
				cost = len(p) + len(sep) + len(head) + len(tail) + len(" OR ")
			}
			open = append(open, p)
			args = append(args, tuple...)
			size += cost
		}
		closeMatch()
	}
	flush()
	return out
}

// param is the parameter numbered n for m's column i: a seed's as an edit binds its row key.
func (w *Cascade) param(m match, i, n int) string {
	if m.seed {
		return w.c.Dialect.value(m.columns[i], w.c.Dialect.Param(n), "")
	}
	return w.c.Dialect.Param(n)
}

// closeKept finds n's closure where the walk keeps its rows in Go: the columns n's keys to itself reference, of every
// row they reach from the rows the seed and the other keys find, a depth a round, each finding what the rows the last
// one found reach, until a round finds no row held already, so a cycle ends.
func (w *Cascade) closeKept(ctx context.Context, n *cascadeNode, rel string, self []ForeignKey) error {
	identity := referenced(self)
	// Without a closure, n's keys to itself match nothing: the matches are what the seed and the other keys find.
	n.closed = nil
	frontier, _, err := w.found(ctx, rel, identity, w.matches(n))
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, row := range frontier {
		seen[keyOf(row)] = true
	}
	closed := frontier
	for len(frontier) > 0 {
		next := make([]match, len(self))
		for i, fk := range self {
			next[i] = match{columns: fk.Columns, tuples: project(identity, frontier, fk.Referenced)}
		}
		reached, _, err := w.found(ctx, rel, identity, next)
		if err != nil {
			return err
		}
		frontier = nil
		for _, row := range reached {
			if k := keyOf(row); !seen[k] {
				seen[k] = true
				frontier = append(frontier, row)
			}
		}
		closed = append(closed, frontier...)
	}
	n.closed = closed
	return nil
}

// deleteKept deletes n's rows where the walk keeps them in Go, a statement a batch, those that reference each other
// deepest first (deleteKeptRanked). It returns the rows deleted and, for a ranked delete, the statements.
func (w *Cascade) deleteKept(ctx context.Context, n *cascadeNode, rel string, self []ForeignKey) (int64, int, error) {
	if len(self) > 0 {
		return w.deleteKeptRanked(ctx, n, rel, self)
	}
	deleted, _, err := w.deleteBatches(ctx, rel, w.matches(n))
	return deleted, 1, err
}

// deleteBatches deletes the rows of rel that matches find, and returns them and the statements that deleted them.
func (w *Cascade) deleteBatches(ctx context.Context, rel string, matches []match) (int64, int, error) {
	batches := w.batches(matches, rel, func(where string) string { return "DELETE FROM " + rel + " WHERE " + where })
	var deleted int64
	for _, b := range batches {
		gone, err := w.values.ExecValues(ctx, b.sql, b.args)
		if err != nil {
			return 0, 0, err
		}
		deleted += gone
	}
	return deleted, len(batches), nil
}

// deleteKeptRanked deletes n's reached rows a depth at a time, deepest first, as deleteRanked does, ranked in Go from
// the rows the walk kept: a row's depth is the longest chain of reached rows above it through self, n's keys to
// itself, its rows with no reached parent at 0. A row's key to itself is no parent: it goes with the row. A row in a
// cycle, or below one, has no depth, and the delete is ErrCycle, naming the first of them. Each depth's rows are
// deleted by identity, the columns self reference.
func (w *Cascade) deleteKeptRanked(ctx context.Context, n *cascadeNode, rel string, self []ForeignKey) (int64, int, error) {
	identity := referenced(self)
	rows := n.kept
	parentOf := make([]map[string]int, len(self))
	for k, fk := range self {
		parentOf[k] = map[string]int{}
		at := positions(n.columns, fk.Referenced)
		for i, row := range rows {
			if tuple, ok := pick(row, at); ok {
				parentOf[k][keyOf(tuple)] = i
			}
		}
	}
	children := make([][]int, len(rows))
	waiting := make([]int, len(rows))
	for i, row := range rows {
		var parents []int
		for k, fk := range self {
			tuple, ok := pick(row, positions(n.columns, fk.Columns))
			if !ok {
				continue
			}
			if p, ok := parentOf[k][keyOf(tuple)]; ok && p != i && !slices.Contains(parents, p) {
				parents = append(parents, p)
			}
		}
		for _, p := range parents {
			children[p] = append(children[p], i)
		}
		waiting[i] = len(parents)
	}
	depth := make([]int, len(rows))
	var queue []int
	for i := range rows {
		if waiting[i] == 0 {
			queue = append(queue, i)
		}
	}
	deepest := 0
	for next := 0; next < len(queue); next++ {
		p := queue[next]
		deepest = max(deepest, depth[p])
		for _, c := range children[p] {
			depth[c] = max(depth[c], depth[p]+1)
			if waiting[c]--; waiting[c] == 0 {
				queue = append(queue, c)
			}
		}
	}
	at := positions(n.columns, identity)
	values := func(i int) []any {
		out := make([]any, len(at))
		for j, p := range at {
			out[j] = rows[i][p]
		}
		return out
	}
	if len(queue) < len(rows) {
		var stuck [][]any
		for i := range rows {
			if waiting[i] > 0 {
				stuck = append(stuck, values(i))
			}
		}
		slices.SortFunc(stuck, func(a, b []any) int { return slices.CompareFunc(a, b, compareValues) })
		texts := make([][]string, 0, cycleRows+1)
		for _, tuple := range stuck[:min(len(stuck), cycleRows+1)] {
			row := make([]string, len(tuple))
			for i, v := range tuple {
				row[i] = valueText(v)
			}
			texts = append(texts, row)
		}
		return 0, 0, cycleError(rel, self, identity, texts)
	}
	levels := make([][][]any, deepest+1)
	for i := range rows {
		levels[depth[i]] = append(levels[depth[i]], values(i))
	}
	var deleted int64
	statements := 0
	for d := deepest; d >= 0; d-- {
		gone, ran, err := w.deleteBatches(ctx, rel, []match{{columns: identity, tuples: levels[d]}})
		if err != nil {
			return 0, 0, err
		}
		deleted += gone
		statements += ran
	}
	return deleted, statements, nil
}

// keyOf is values as one string, equal for values alike in type and value.
func keyOf(values []any) string {
	var b strings.Builder
	for _, v := range values {
		switch v := v.(type) {
		case nil:
			b.WriteString("n")
		case []byte:
			b.WriteByte('b')
			b.WriteString(hex.EncodeToString(v))
		case time.Time:
			b.WriteByte('t')
			b.WriteString(v.Format(time.RFC3339Nano))
		default:
			fmt.Fprintf(&b, "%T%q", v, fmt.Sprint(v))
		}
		b.WriteByte(0)
	}
	return b.String()
}

// count is a COUNT(*) as the driver gives it.
func count(v any) (uint64, error) {
	switch v := v.(type) {
	case int64:
		return uint64(v), nil
	case int32:
		return uint64(v), nil
	case int:
		return uint64(v), nil
	case uint64:
		return v, nil
	case []byte:
		return strconv.ParseUint(string(v), 10, 64)
	case string:
		return strconv.ParseUint(v, 10, 64)
	}
	return 0, fmt.Errorf("a count of %T", v)
}

// valueText is a driver's value as ErrCycle names it.
func valueText(v any) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		return `\x` + hex.EncodeToString(v)
	case time.Time:
		return v.Format("2006-01-02 15:04:05.999999999")
	}
	return fmt.Sprint(v)
}

// compareValues orders two of a driver's values: numbers as numbers, else as ErrCycle names them.
func compareValues(a, b any) int {
	switch x := a.(type) {
	case int64:
		if y, ok := b.(int64); ok {
			return cmp.Compare(x, y)
		}
	case float64:
		if y, ok := b.(float64); ok {
			return cmp.Compare(x, y)
		}
	case []byte:
		if y, ok := b.([]byte); ok {
			return bytes.Compare(x, y)
		}
	case time.Time:
		if y, ok := b.(time.Time); ok {
			return x.Compare(y)
		}
	}
	return strings.Compare(valueText(a), valueText(b))
}
