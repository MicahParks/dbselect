package undo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// usable refuses an undo of a row that has none, or of a table whose columns are not those the commit read.
func (t *table) usable(b Back) error {
	c := b.Commit
	if b.Row < 0 || b.Row >= len(c.Rows) || c.Rows[b.Row].Why != "" {
		return errors.New("the commit has no such row to put back")
	}
	alike := slices.EqualFunc(t.columns, c.columns, func(x, y engine.DataColumn) bool { return x.Name == y.Name && x.Declared == y.Declared })
	if !alike || !slices.Equal(t.key, c.key) || t.why() != "" {
		return ErrStructure
	}
	return nil
}

// back puts one row back: held first, compared whole with what its commit left, written, and read again.
func (a *applier) back(ctx context.Context, b Back) error {
	t := a.t
	if err := t.usable(b); err != nil {
		return err
	}
	r := b.Commit.Rows[b.Row]
	now, err := t.readKeyed(ctx, a.tx, r.found(), true)
	if err != nil {
		return err
	}
	if why := r.moved(now); why != "" {
		return &ChangedError{Row: r.Label, Why: why}
	}
	switch r.Kind {
	case Inserted:
		return a.remove(ctx, r)
	case Updated:
		return a.restore(ctx, r, b.Columns)
	default:
		return a.insert(ctx, r)
	}
}

// found is the row whose key finds r now: as its commit left it, or as a deleted one was.
func (r Row) found() [][]byte {
	if r.Kind == Deleted {
		return r.before
	}
	return r.after
}

// moved says how a row is no longer as its commit left it, now being the row its key finds.
func (r Row) moved(now [][]byte) string {
	switch {
	case r.Kind == Deleted && now != nil:
		return whyExists
	case r.Kind == Deleted:
		return ""
	case now == nil:
		return whyGone
	case !same(now, r.after):
		return whyChanged
	}
	return ""
}

// exec runs a statement that must change one row.
func (a *applier) exec(ctx context.Context, r Row, st engine.DataStatement) error {
	counts, err := a.tx.ExecData(ctx, []engine.DataStatement{st})
	if err != nil {
		return err
	}
	if counts[0] != 1 {
		return &ChangedError{Row: r.Label, Why: "did not take the change"}
	}
	return nil
}

// remove deletes a row the commit inserted.
func (a *applier) remove(ctx context.Context, r Row) error {
	t := a.t
	var st engine.DataStatement
	where, err := t.where(&st, r.after)
	if err != nil {
		return err
	}
	for _, fk := range t.refs {
		if t.d.LockTable != nil && takes(fk) {
			if _, err := a.tx.ExecData(ctx, []engine.DataStatement{{SQL: t.d.LockTable(t.d.Quote(fk.Schema, fk.Table))}}); err != nil {
				return err
			}
		}
	}
	reached, err := t.reached(ctx, a.tx, where, st.Args, takes)
	if err != nil {
		return err
	}
	if len(reached) > 0 {
		return &ChangedError{Row: r.Label, Why: "is referenced by rows of " + tables(reached) + " added after the commit, which its delete would take along or change"}
	}
	st.SQL = "DELETE FROM " + t.rel + " WHERE " + where
	if err := a.exec(ctx, r, st); err != nil {
		return err
	}
	if now, err := t.readKeyed(ctx, a.tx, r.after, true); err != nil {
		return err
	} else if now != nil {
		return &ChangedError{Row: r.Label, Why: "is still in the table after its delete, a trigger's doing"}
	}
	return a.add(Row{Kind: Deleted, Label: r.Label, before: r.after, old: r.now, Why: t.noInsert()})
}

// noInsert is why a row of the table, once deleted, cannot be inserted again, empty where it can.
func (t *table) noInsert() string {
	switch {
	case t.NoInsert != "":
		return "cannot be inserted again: " + t.NoInsert
	case len(t.unread) > 0:
		return "held a value dbSelect cannot read, in " + t.unread[0]
	}
	return ""
}

// restore sets the columns of a row the commit updated back to their old values.
func (a *applier) restore(ctx context.Context, r Row, columns []string) error {
	t := a.t
	back := make([]bool, len(t.columns))
	var set []string
	var st engine.DataStatement
	var sets []string
	for i, c := range t.columns {
		if !r.back[i] || len(columns) > 0 && !slices.Contains(columns, c.Name) {
			continue
		}
		param, err := t.param(&st, c, r.before[i], c.Write)
		if err != nil {
			return err
		}
		back[i] = true
		set, sets = append(set, c.Name), append(sets, t.d.Quote(c.Name)+" = "+param)
	}
	if len(sets) == 0 {
		return errors.New("an undo needs at least one column")
	}
	where, err := t.where(&st, r.after)
	if err != nil {
		return err
	}
	watches := (&pendingRow{Row: Row{Kind: Updated}, set: set}).watches
	var by engine.DataStatement
	reaches, err := t.where(&by, r.after)
	if err != nil {
		return err
	}
	before, err := t.reached(ctx, a.tx, reaches, by.Args, watches)
	if err != nil {
		return err
	}
	st.SQL = "UPDATE " + t.rel + " SET " + strings.Join(sets, ", ") + " WHERE " + where
	if err := a.exec(ctx, r, st); err != nil {
		return err
	}
	key := slices.Clone(r.after)
	for i := range t.columns {
		if back[i] {
			key[i] = r.before[i]
		}
	}
	now, err := t.readKeyed(ctx, a.tx, key, true)
	if err != nil {
		return err
	}
	if err := t.held(r, r.before, now, back); err != nil {
		return err
	}
	by = engine.DataStatement{}
	if reaches, err = t.where(&by, now); err != nil {
		return err
	}
	after, err := t.reached(ctx, a.tx, reaches, by.Args, watches)
	if err != nil {
		return err
	}
	if fmt.Sprint(before) != fmt.Sprint(after) {
		return &ChangedError{Row: r.Label, Why: "is referenced by rows of " + tables(before) + ", which would lose it"}
	}
	keyed := Row{Kind: Updated, Label: t.label(r.after), before: r.after, after: now, back: back, old: r.now, now: r.now}
	for _, k := range t.key {
		if back[k] {
			keyed.now = r.old
		}
	}
	return a.add(keyed)
}

// insert adds a row the commit deleted, with its old key.
func (a *applier) insert(ctx context.Context, r Row) error {
	t := a.t
	var st engine.DataStatement
	var names, values []string
	check := make([]bool, len(t.columns))
	numbered := false
	for i, c := range t.columns {
		if c.Computed != "" {
			continue
		}
		param, err := t.param(&st, c, r.before[i], c.Write)
		if err != nil {
			return err
		}
		check[i], numbered = true, numbered || c.Identity
		names, values = append(names, c.Name), append(values, param)
	}
	overriding := ""
	if numbered {
		overriding = t.d.Overriding
	}
	st.SQL = "INSERT INTO " + t.rel + " (" + t.d.Columns(names) + ")" + overriding + " VALUES (" + strings.Join(values, ", ") + ")"
	numbers := func(on bool) error {
		if !numbered || t.d.IdentityInsert == nil {
			return nil
		}
		_, err := a.tx.ExecData(ctx, []engine.DataStatement{{SQL: t.d.IdentityInsert(t.rel, on)}})
		return err
	}
	if err := numbers(true); err != nil {
		return err
	}
	if err := a.exec(ctx, r, st); err != nil {
		return err
	}
	if err := numbers(false); err != nil {
		return err
	}
	now, err := t.readKeyed(ctx, a.tx, r.before, true)
	if err != nil {
		return err
	}
	if err := t.held(r, r.before, now, check); err != nil {
		return err
	}
	return a.add(Row{Kind: Inserted, Label: r.Label, after: now, now: r.old})
}

// held refuses a row that does not hold the old values it was given.
func (t *table) held(r Row, want, now [][]byte, columns []bool) error {
	if now == nil {
		return &ChangedError{Row: r.Label, Why: "is not found once it is written"}
	}
	for i, c := range t.columns {
		if columns[i] && !sameValue(want[i], now[i]) {
			why := "would hold another value than its old one in " + c.Name
			if len(t.Triggers) > 0 {
				why = "cannot get its old " + c.Name + " back: a trigger of the table sets another"
			}
			return &ChangedError{Row: r.Label, Why: why}
		}
	}
	return nil
}

// Staged is a row that can be put back, as the client stages it.
type Staged struct {
	Row  int
	Kind Kind
	// Key finds the row as the grid shows it now; for a deleted row it is the key it had.
	Key *dbselectv1.RowKey
	// Values are what the row gets back, as the grid shows them: an updated row's old values, or a deleted row's.
	Values []*dbselectv1.CellChange
}

// Left is a row an undo leaves as it is.
type Left struct{ Label, Why string }

// Stage reads each row of a commit as it is now, and splits those that can be put back from those that cannot. It
// writes nothing: Apply checks each row again as it writes.
func Stage(ctx context.Context, db engine.UndoableEditor, c *Commit) ([]Staged, []Left, error) {
	t, err := describe(ctx, db, c.Schema, c.Name)
	if err != nil {
		return nil, nil, err
	}
	tx, err := db.EditTx(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	var staged []Staged
	var left []Left
	for i, r := range c.Rows {
		if r.Why != "" {
			left = append(left, Left{Label: r.Label, Why: r.Why})
			continue
		}
		if err := t.usable(Back{Commit: c, Row: i}); err != nil {
			return nil, nil, err
		}
		now, err := t.readKeyed(ctx, tx, r.found(), false)
		if err != nil {
			return nil, nil, err
		}
		if why := r.moved(now); why != "" {
			left = append(left, Left{Label: r.Label, Why: why})
			continue
		}
		staged = append(staged, Staged{Row: i, Kind: r.Kind, Key: t.rowKey(r), Values: t.values(r)})
	}
	return staged, left, nil
}

// rowKey is the row's key as the client has it, else as it was read.
func (t *table) rowKey(r Row) *dbselectv1.RowKey {
	known := r.now
	if r.Kind == Deleted {
		known = r.old
	}
	if known != nil {
		return dbselectv1.RowKey_builder{Cells: known, Columns: t.Key}.Build()
	}
	cells := make([]*dbselectv1.Cell, len(t.key))
	for i, k := range t.key {
		cells[i] = cell(t.columns[k], r.found()[k])
	}
	return dbselectv1.RowKey_builder{Cells: cells, Columns: t.Key}.Build()
}

func (t *table) values(r Row) []*dbselectv1.CellChange {
	if r.Kind == Inserted {
		return nil
	}
	var out []*dbselectv1.CellChange
	for i, c := range t.columns {
		if r.Kind == Deleted && c.Computed != "" || r.Kind == Updated && !r.back[i] {
			continue
		}
		out = append(out, dbselectv1.CellChange_builder{Column: proto.String(c.Name), Value: cell(c, r.before[i])}.Build())
	}
	return out
}

func cell(c engine.DataColumn, value []byte) *dbselectv1.Cell {
	if value == nil {
		return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	}
	return dbselectv1.Cell_builder{Text: proto.String(shown(c, value))}.Build()
}

// Displays are the statements that put rows back as the customer reads them, their values inlined.
func Displays(ctx context.Context, db engine.UndoableEditor, schema, name string, backs []Back) ([]string, error) {
	if len(backs) == 0 {
		return nil, nil
	}
	t, err := describe(ctx, db, schema, name)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(backs))
	for _, b := range backs {
		if err := t.usable(b); err != nil {
			return nil, err
		}
		out = append(out, t.display(b)+";")
	}
	return out, nil
}

func (t *table) display(b Back) string {
	r := b.Commit.Rows[b.Row]
	where := func(values [][]byte) string {
		conds := make([]string, len(t.key))
		for i, k := range t.key {
			conds[i] = t.d.Quote(t.columns[k].Name) + " = " + t.literal(t.columns[k], values[k])
		}
		return " WHERE " + strings.Join(conds, " AND ")
	}
	switch r.Kind {
	case Inserted:
		return "DELETE FROM " + t.rel + where(r.after)
	case Updated:
		var sets []string
		for i, c := range t.columns {
			if r.back[i] && (len(b.Columns) == 0 || slices.Contains(b.Columns, c.Name)) {
				sets = append(sets, t.d.Quote(c.Name)+" = "+t.literal(c, r.before[i]))
			}
		}
		return "UPDATE " + t.rel + " SET " + strings.Join(sets, ", ") + where(r.after)
	}
	var names, values []string
	overriding := ""
	for i, c := range t.columns {
		if c.Computed != "" {
			continue
		}
		if c.Identity {
			overriding = t.d.Overriding
		}
		names, values = append(names, c.Name), append(values, t.literal(c, r.before[i]))
	}
	return "INSERT INTO " + t.rel + " (" + t.d.Columns(names) + ")" + overriding + " VALUES (" + strings.Join(values, ", ") + ")"
}

// literal writes a value for reading: one that no literal of the engine's holds is said to be there.
func (t *table) literal(c engine.DataColumn, value []byte) string {
	if value == nil {
		return "NULL"
	}
	text, err := t.d.Literal(c, written(c, value))
	if err != nil {
		return fmt.Sprintf("/* its %d bytes */", len(value))
	}
	return text
}
