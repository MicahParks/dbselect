// Package undo puts back what a commit from a table's grid changed. A commit reads each row it changes whole, before
// and after, in its own transaction; an undo writes the old values in another, and only to rows that still hold what
// the commit left.
//
// The rows are the customer's data: they are held in memory alone, and no error or log line of this package's carries
// more of them than a row's key.
package undo

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// MaxRows is the most rows a commit may change and be undone: each is read twice, a round trip each.
	MaxRows = 1000
	// MaxBytes is the most a connection's commits hold between them.
	MaxBytes = 64 << 20
	// rowBytes is what a row takes beside its values.
	rowBytes = 256
	// labelText is how much of a key's value a row is named by.
	labelText = 60
)

// Kind is what a commit did to a row.
type Kind int

const (
	Deleted Kind = iota
	Updated
	Inserted
)

// Row is one row a commit changed.
type Row struct {
	Kind Kind
	// Label names the row by its key, as id = 42.
	Label string
	// Why says why the row cannot be put back, after its name; empty where it can.
	Why string

	// before and after are the row's values, by Commit.columns: nil where there was no row.
	before, after [][]byte
	// back marks the columns of an updated row that an undo sets.
	back []bool
	// old and now are the row's key before and after as the client has it, nil where it has none.
	old, now []*dbselectv1.Cell
}

// Commit is what one commit changed.
type Commit struct {
	ID           string
	Schema, Name string
	Time         time.Time
	Rows         []Row
	// Why says why nothing of the commit can be put back; empty where some of it can.
	Why string
	// Triggers says that the table has some, whose own writes no undo sees.
	Triggers bool

	columns []engine.DataColumn
	key     []int
	// order counts a connection's commits, so the latest is undone first.
	order int
	size  int
}

// Covered counts the rows that can be put back.
func (c *Commit) Covered() int {
	n := 0
	for _, r := range c.Rows {
		if r.Why == "" {
			n++
		}
	}
	return n
}

// Back is one row of an earlier commit to put back: Columns, for an updated row, are those of its columns to set.
type Back struct {
	Commit  *Commit
	Row     int
	Columns []string
}

// ChangedError is an undo that wrote nothing, since a row is not as its commit left it or would not be as it was.
type ChangedError struct{ Row, Why string }

func (e *ChangedError) Error() string { return e.Row + " " + e.Why + ", so nothing was written" }

// ErrStructure is an undo of a table whose columns are not those the commit read.
var ErrStructure = errors.New("the table's columns or key have changed since the commit, so nothing was written")

const (
	whyChanged = "was changed after the commit"
	whyGone    = "was deleted after the commit"
	whyExists  = "exists again: another row has its key"
)

var (
	// errLarge is a commit whose rows are more than a connection holds.
	errLarge = errors.New("the rows are too large to hold")
	// errSlow is a commit whose rows take so long to read that its writes might not end in time.
	errSlow = errors.New("the rows take too long to read")
)

// table is what a commit and an undo know of the table they write.
type table struct {
	engine.DataTable
	d   engine.DataDialect
	rel string
	// columns are those that can be read, and key the places of the row key's among them.
	columns []engine.DataColumn
	key     []int
	// unread names the columns that hold a value of the customer's and cannot be read.
	unread []string
	refs   []engine.ForeignKey
}

func describe(ctx context.Context, db engine.UndoableEditor, schema, name string) (*table, error) {
	t := &table{d: db.DataDialect()}
	var err error
	if t.DataTable, err = db.DataTable(ctx, schema, name); err != nil {
		return nil, err
	}
	t.rel = t.d.Quote(schema, name)
	for _, c := range t.Columns {
		if c.Exact != nil {
			exact := *c.Exact
			exact.Computed, exact.Identity, exact.Fixed, exact.Always = c.Computed, c.Identity, c.Fixed, c.Always
			c = exact
		}
		switch {
		case c.Type.Kind != engine.KindNone:
			t.columns = append(t.columns, c)
		case c.Computed == "":
			t.unread = append(t.unread, c.Name)
		}
	}
	for _, k := range t.Key {
		i := slices.IndexFunc(t.columns, func(c engine.DataColumn) bool { return c.Name == k })
		if i < 0 {
			t.key = nil
			break
		}
		t.key = append(t.key, i)
	}
	if t.refs, err = db.Referencing(ctx, schema, name); err != nil {
		return nil, err
	}
	return t, nil
}

// why says why nothing written to the table can be undone; empty where it can.
func (t *table) why() string {
	switch {
	case t.NoSync != "":
		return "The table cannot be written back: " + t.NoSync + "."
	case t.Only:
		return "Other tables inherit from this one, so a row's own table is not known for certain."
	case len(t.key) == 0:
		return "The table has no primary key, or unique key over columns that cannot be NULL, to find a row by."
	}
	for _, k := range t.key {
		if c := t.columns[k]; c.Type.Kind == engine.KindInstant {
			return "A row is found by " + c.Name + ", a time whose text depends on the session's time zone."
		}
	}
	return ""
}

// where finds a row by its key as it was read.
func (t *table) where(st *engine.DataStatement, values [][]byte) (string, error) {
	conds := make([]string, len(t.key))
	for i, k := range t.key {
		c := t.columns[k]
		render := c.Match
		if render == nil {
			render = c.Write
		}
		param, err := t.param(st, c, values[k], render)
		if err != nil {
			return "", err
		}
		conds[i] = t.d.Quote(c.Name) + " " + t.d.Op(c.By.Schema, "=") + " " + param
	}
	return strings.Join(conds, " AND "), nil
}

// written is a value as the column's Write takes it. A number and text go back as they were read: a compare drops the
// zeros that PostgreSQL's numeric keeps after its last digit, and the spaces of a CHAR, whose all Oracle keeps as NULL.
func written(c engine.DataColumn, value []byte) []byte {
	if c.Type.Kind == engine.KindNumber || c.Type.Kind == engine.KindText {
		return value
	}
	return datacompare.Writer(c.Type)(value)
}

func (t *table) param(st *engine.DataStatement, c engine.DataColumn, value []byte, render func(string) string) (string, error) {
	if value = written(c, value); value == nil {
		return "NULL", nil
	}
	var arg any = string(value)
	switch {
	case c.Arg != nil:
		var err error
		if arg, err = c.Arg(value); err != nil {
			return "", fmt.Errorf("%s: %w", c.Name, err)
		}
	case c.Type.Kind == engine.KindBytes:
		arg = value
	}
	st.Args = append(st.Args, arg)
	param := t.d.Param(len(st.Args))
	if render != nil {
		param = render(param)
	}
	return param, nil
}

// reader is a transaction that reads rows.
type reader interface {
	ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func(values [][]byte) error) error
}

// read reads the one row where finds, nil where there is none, and holds it until the transaction ends with lock.
func (t *table) read(ctx context.Context, tx reader, where string, args []any, lock bool) ([][]byte, error) {
	hint, clause := "", ""
	if lock {
		hint, clause = t.d.LockHint, t.d.LockClause
	}
	st := engine.DataStatement{SQL: "SELECT " + t.d.ReadColumns(t.columns) + " FROM " + t.rel + hint + " WHERE " + where + clause, Args: args}
	var out [][]byte
	n := 0
	err := tx.ReadData(ctx, st, t.columns, func(values [][]byte) error {
		n++
		out = engine.CloneValues(values)
		return nil
	})
	if err == nil && n > 1 {
		err = errors.New("the key finds more than one row")
	}
	return out, err
}

func (t *table) readKeyed(ctx context.Context, tx reader, values [][]byte, lock bool) ([][]byte, error) {
	var st engine.DataStatement
	where, err := t.where(&st, values)
	if err != nil {
		return nil, err
	}
	return t.read(ctx, tx, where, st.Args, lock)
}

// reached counts the rows that reference the row where finds, through each key takes, and names their table. Where
// holding that row keeps no other session from adding one after the count, LockHint holds the place it would go.
func (t *table) reached(ctx context.Context, tx reader, where string, args []any, takes func(engine.ForeignKey) bool) (map[string]string, error) {
	out := map[string]string{}
	for _, fk := range t.refs {
		if !takes(fk) {
			continue
		}
		on := make([]string, len(fk.Columns))
		for i := range fk.Columns {
			on[i] = "dbselect_t." + t.d.Quote(fk.Referenced[i]) + " " + t.d.Op(fk.Operator(i), "=") + " dbselect_c." + t.d.Quote(fk.Columns[i])
		}
		st := engine.DataStatement{
			SQL: "SELECT " + t.d.Func("COUNT") + "(*) FROM " + t.d.Quote(fk.Schema, fk.Table) + " dbselect_c" + t.d.LockHint + " WHERE EXISTS (SELECT 1 FROM " + t.rel +
				" dbselect_t WHERE " + strings.Join(on, " AND ") + " AND " + where + ")",
			Args: args,
		}
		err := tx.ReadData(ctx, st, []engine.DataColumn{{Type: engine.DataType{Kind: engine.KindNumber}}}, func(values [][]byte) error {
			if n := string(values[0]); n != "0" {
				out[fk.Schema+"."+fk.Table+" "+fk.Name] = n
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// takes is a key whose rows the database deletes or changes with the row they reference.
func takes(fk engine.ForeignKey) bool {
	return fk.OnDelete == "cascade" || fk.OnDelete == "set null" || fk.OnDelete == "set default"
}

func tables(reached map[string]string) string {
	var names []string
	for k := range reached {
		name, _, _ := strings.Cut(k, " ")
		names = append(names, name)
	}
	slices.Sort(names)
	return strings.Join(slices.Compact(names), ", ")
}

// offset ends a time that says its offset from UTC.
var offset = regexp.MustCompile(`(Z|[+-]\d\d(:?\d\d)*)$`)

// shown is a value as the grid shows it, but for a time that names a moment, which is read in UTC and says so.
func shown(c engine.DataColumn, value []byte) string {
	switch {
	case c.Show != nil:
		return c.Show(value)
	case c.Type.Kind == engine.KindInstant && len(value) > len("2026-01-31 ") && !offset.Match(value[len("2026-01-31 "):]):
		return string(value) + "+00:00"
	case c.Type.Kind == engine.KindFloat && c.Type.Bits == 32:
		// Every digit of a float kept in 32 bits says more than was written.
		if f, err := strconv.ParseFloat(string(value), 32); err == nil {
			return strconv.FormatFloat(f, 'g', -1, 32)
		}
	case c.Type.Kind == engine.KindBytes || !utf8.Valid(value):
		return fmt.Sprintf(`\x%x`, value)
	}
	return string(value)
}

func (t *table) label(values [][]byte) string {
	parts := make([]string, len(t.key))
	for i, k := range t.key {
		text := shown(t.columns[k], values[k])
		if r := []rune(text); len(r) > labelText {
			text = string(r[:labelText]) + "…"
		}
		parts[i] = t.columns[k].Name + " = " + text
	}
	return strings.Join(parts, ", ")
}

// labelCells names a row by a key as the client sent it.
func labelCells(columns []string, cells []*dbselectv1.Cell) string {
	parts := make([]string, 0, len(columns))
	for i, c := range columns {
		if i < len(cells) {
			parts = append(parts, c+" = "+cells[i].GetText())
		}
	}
	return strings.Join(parts, ", ")
}

func same(a, b [][]byte) bool {
	return slices.EqualFunc(a, b, sameValue)
}

func sameValue(a, b []byte) bool {
	return (a == nil) == (b == nil) && bytes.Equal(a, b)
}

func size(values [][]byte) int {
	n := 0
	for _, v := range values {
		n += len(v)
	}
	return n
}

// Apply runs a table's pending changes in one transaction: first the rows of earlier commits that backs puts back,
// each only if it is still as its commit left it, then stmts, which are c as the engine planned it. It returns what
// the commit changed, for an undo of its own.
//
// What an undo needs is read beside the writes and never stands in their way: where it cannot be read, the changes
// are applied as Editor.Apply does, and the commit says why it cannot be undone.
func Apply(ctx context.Context, db engine.UndoableEditor, schema, name string, c engine.Changes, stmts []engine.Statement, backs []Back) (*Commit, error) {
	plain := func(why string) (*Commit, error) {
		if err := db.Apply(ctx, stmts); err != nil {
			return nil, err
		}
		return &Commit{Schema: schema, Name: name, Time: time.Now(), Why: why}, nil
	}
	t, err := describe(ctx, db, schema, name)
	if len(backs) == 0 {
		switch {
		case len(stmts) > MaxRows:
			return plain(fmt.Sprintf("This commit is too large to undo: old values are kept for up to %d rows a commit.", MaxRows))
		case err != nil && ctx.Err() != nil:
			return nil, err
		case err != nil:
			return plain("The table's columns could not be read, so its old values were not kept.")
		case t.why() != "":
			return plain(t.why())
		}
	}
	if err != nil {
		return nil, err
	}
	a := &applier{t: t, out: &Commit{Schema: schema, Name: name, Triggers: len(t.Triggers) > 0, columns: t.columns, key: t.key}}
	err = a.run(ctx, db, c, stmts, backs)
	var refused *refusedError
	switch {
	case err == nil:
		a.out.Time = time.Now()
		return a.out, nil
	case errors.As(err, &refused):
		return nil, refused.err
	case len(backs) > 0 || a.committing || ctx.Err() != nil:
		return nil, err
	case errors.Is(err, errLarge):
		return plain(fmt.Sprintf("This commit is too large to undo: old values are kept up to %d MB.", MaxBytes>>20))
	case errors.Is(err, errSlow):
		return plain("The rows took too long to read, so their old values were not kept.")
	}
	return plain("The rows could not be read back, so their old values were not kept.")
}

// refusedError is the refusal of a statement run as Editor.Apply runs it, which running it again would meet too.
type refusedError struct{ err error }

func (e *refusedError) Error() string { return e.err.Error() }
func (e *refusedError) Unwrap() error { return e.err }

// applier is one commit in progress.
type applier struct {
	t   *table
	tx  engine.EditTx
	out *Commit
	// committing is set as the transaction ends: an error past it may be of a commit that was kept.
	committing bool
}

func (a *applier) run(ctx context.Context, db engine.UndoableEditor, c engine.Changes, stmts []engine.Statement, backs []Back) error {
	var err error
	if a.tx, err = db.EditTx(ctx); err != nil {
		return err
	}
	defer a.tx.Rollback()
	// The last change is undone first, so a unique value moves back the way it came.
	backs = slices.Clone(backs)
	slices.SortStableFunc(backs, func(x, y Back) int {
		return cmp.Or(cmp.Compare(y.Commit.order, x.Commit.order), cmp.Compare(y.Row, x.Row))
	})
	for _, b := range backs {
		if err := a.back(ctx, b); err != nil {
			return err
		}
	}
	if len(stmts) > 0 {
		if err := a.edit(ctx, db, c, stmts); err != nil {
			return err
		}
	}
	a.committing = true
	return a.tx.Commit(ctx)
}

func (a *applier) add(r Row) error {
	a.out.size += rowBytes + size(r.before) + size(r.after)
	if a.out.size > MaxBytes {
		return errLarge
	}
	a.out.Rows = append(a.out.Rows, r)
	return nil
}
