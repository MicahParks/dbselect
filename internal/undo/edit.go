package undo

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// pendingRow is a row of the customer's own changes, as it is read around them.
type pendingRow struct {
	Row
	// find is the condition and the arguments that find the row by its key as the client sent it, once the
	// statement has run: an update may set the key.
	find    string
	args    []any
	cells   []*dbselectv1.Cell
	reached map[string]string
	set     []string
}

// edit runs the customer's own changes as Editor.Apply does, and reads each row they change before and after.
func (a *applier) edit(ctx context.Context, db engine.UndoableEditor, c engine.Changes, stmts []engine.Statement) error {
	if len(stmts) != len(c.Deletes)+len(c.Updates)+len(c.Inserts) {
		return fmt.Errorf("%d statements for %d changes", len(stmts), len(c.Deletes)+len(c.Updates)+len(c.Inserts))
	}
	rows := make([]pendingRow, 0, len(stmts))
	var old, now []*dbselectv1.RowKey
	for _, key := range c.Deletes {
		rows = append(rows, pendingRow{Row: Row{Kind: Deleted, old: key.GetCells()}, cells: key.GetCells()})
		old, now = append(old, key), append(now, key)
	}
	for _, u := range c.Updates {
		key := slices.Clone(u.GetKey().GetCells())
		var set []string
		for _, change := range u.GetChanges() {
			set = append(set, change.GetColumn())
			if i := slices.Index(a.t.Key, change.GetColumn()); i >= 0 {
				key[i] = change.GetValue()
			}
		}
		rows = append(rows, pendingRow{Row: Row{Kind: Updated, old: u.GetKey().GetCells(), now: key}, cells: u.GetKey().GetCells(), set: set})
		old, now = append(old, u.GetKey()), append(now, dbselectv1.RowKey_builder{Cells: key}.Build())
	}
	for _, r := range c.Inserts {
		key := make([]*dbselectv1.Cell, 0, len(a.t.Key))
		for _, name := range a.t.Key {
			i := slices.IndexFunc(r.GetValues(), func(v *dbselectv1.CellChange) bool { return v.GetColumn() == name })
			if i < 0 || r.GetValues()[i].GetValue().GetIsNull() {
				break
			}
			key = append(key, r.GetValues()[i].GetValue())
		}
		if len(key) < len(a.t.Key) {
			rows = append(rows, pendingRow{Row: Row{Kind: Inserted}})
			continue
		}
		rows = append(rows, pendingRow{Row: Row{Kind: Inserted, now: key}, cells: key})
		old, now = append(old, dbselectv1.RowKey_builder{Cells: key}.Build()), append(now, dbselectv1.RowKey_builder{Cells: key}.Build())
	}
	finds, err := db.Plan(ctx, a.out.Schema, a.out.Name, engine.Changes{Deletes: append(old, now...)})
	if err != nil {
		return err
	}
	at := 0
	start := time.Now()
	deadline, timed := ctx.Deadline()
	for i := range rows {
		if rows[i].cells == nil {
			continue
		}
		// Nothing is written yet. A commit that puts rows back has no other way to run, so it takes the time it has.
		if timed && len(a.out.Rows) == 0 && time.Since(start) > deadline.Sub(start)/5 {
			return errSlow
		}
		if err := a.before(ctx, &rows[i], finds[at], finds[at+len(old)]); err != nil {
			return err
		}
		at++
	}

	if err := a.tx.ForEdit(ctx); err != nil {
		return err
	}
	made := make([][][]byte, len(rows))
	for i, st := range stmts {
		var changed int64
		if rows[i].Kind == Inserted && rows[i].cells == nil {
			key := make([]engine.DataColumn, len(a.t.key))
			for j, k := range a.t.key {
				key[j] = a.t.columns[k]
			}
			if made[i], changed, err = a.tx.InsertRow(ctx, a.t.rel, st, key); err != nil {
				return err
			}
		} else {
			counts, err := a.tx.ExecData(ctx, []engine.DataStatement{{SQL: st.SQL, Args: engine.DataArgs(st)}})
			if err != nil {
				return &refusedError{err}
			}
			changed = counts[0]
		}
		if changed != 1 {
			return &refusedError{fmt.Errorf("%s matched %d rows instead of one, so nothing was changed", st.Display, changed)}
		}
	}
	if err := a.tx.ForData(ctx); err != nil {
		return err
	}
	for i := range rows {
		if err := a.after(ctx, &rows[i], made[i]); err != nil {
			return err
		}
		if err := a.keep(rows[i].Row); err != nil {
			return err
		}
	}
	return nil
}

// before reads a row by the key the client sent, and holds it.
func (a *applier) before(ctx context.Context, r *pendingRow, find, then engine.Statement) error {
	where, err := engine.KeyCondition(a.t.rel, find)
	if err != nil {
		return err
	}
	args := engine.DataArgs(find)
	if r.before, err = a.t.read(ctx, a.tx, where, args, true); err != nil {
		return err
	}
	if r.find, err = engine.KeyCondition(a.t.rel, then); err != nil {
		return err
	}
	r.args = engine.DataArgs(then)
	if r.Kind != Inserted && r.before != nil {
		r.reached, err = a.t.reached(ctx, a.tx, where, args, r.watches)
	}
	return err
}

// watches is a foreign key whose rows the database may change with r's.
func (r *pendingRow) watches(fk engine.ForeignKey) bool {
	if r.Kind == Deleted {
		return takes(fk)
	}
	return slices.ContainsFunc(fk.Referenced, func(c string) bool { return slices.Contains(r.set, c) })
}

// after reads a row as its statement left it, and says whether it can be put back.
func (a *applier) after(ctx context.Context, r *pendingRow, made [][]byte) error {
	t := a.t
	existed := r.before != nil
	var err error
	switch {
	case r.Kind == Deleted:
	case made != nil:
		values := make([][]byte, len(t.columns))
		for i, k := range t.key {
			values[k] = made[i]
		}
		r.after, err = t.readKeyed(ctx, a.tx, values, true)
	case r.find != "":
		r.after, err = t.read(ctx, a.tx, r.find, r.args, true)
	}
	if err != nil {
		return err
	}
	switch {
	case r.before != nil && r.Kind != Inserted:
		r.Label = t.label(r.before)
	case r.after != nil:
		r.Label = t.label(r.after)
	default:
		r.Label = labelCells(t.Key, r.cells)
	}
	switch r.Kind {
	case Deleted:
		var still [][]byte
		if still, err = t.read(ctx, a.tx, r.find, r.args, true); err != nil {
			return err
		}
		switch {
		case r.before == nil:
			r.Why = "could not be read before it was deleted"
		case still != nil:
			r.Why = "is still in the table: a trigger stood in for its delete"
		case t.NoInsert != "":
			r.Why = "cannot be inserted again: " + t.NoInsert
		case len(t.unread) > 0:
			r.Why = "held a value dbSelect cannot read, in " + t.unread[0]
		case len(r.reached) > 0:
			r.Why = "took rows of " + tables(r.reached) + " along or changed them, through a foreign key"
		default:
			r.Why = t.unwritable(r.before, nil)
		}
	case Inserted:
		switch {
		case existed:
			r.Why = "cannot be told from the row that had its key before"
		case r.after == nil:
			r.Why = "was added under a key that dbSelect cannot know for certain"
			if r.Label == "" {
				r.Label = "A new row"
			}
		}
		r.before = nil
	case Updated:
		if r.before == nil || r.after == nil {
			r.Why = "could not be read by its key around the change"
			return nil
		}
		if err := a.updated(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

// unwritable says which of a row's values, of the columns set where that is not nil, the database would not take back as
// it was.
func (t *table) unwritable(values [][]byte, set []bool) string {
	for i, c := range t.columns {
		if c.Refuse == nil || values[i] == nil || c.Computed != "" || set != nil && !set[i] {
			continue
		}
		if c.Refuse(written(c, values[i])) != nil {
			return "held a value dbSelect cannot write back, in " + c.Name
		}
	}
	return ""
}

// updated finds what an undo of an update sets: the columns the customer set, and on a table without a trigger those
// the database changed with them, as MySQL's ON UPDATE does. What a trigger changed it would change again.
func (a *applier) updated(ctx context.Context, r *pendingRow) error {
	t := a.t
	r.back = make([]bool, len(t.columns))
	for i, c := range t.columns {
		set := slices.Contains(r.set, c.Name)
		if !set && (len(t.Triggers) > 0 || c.Computed != "" || c.Fixed != "") {
			continue
		}
		r.back[i] = set || c.Always || !sameValue(r.before[i], r.after[i])
	}
	for _, name := range r.set {
		if slices.Contains(t.unread, name) {
			r.Why = "held a value dbSelect cannot read, in " + name
		}
	}
	r.Why = cmp.Or(r.Why, t.unwritable(r.before, r.back))
	reached, err := t.reached(ctx, a.tx, r.find, r.args, r.watches)
	if err == nil && !maps.Equal(reached, r.reached) {
		for k, n := range reached {
			if r.reached[k] == n {
				delete(r.reached, k)
			}
		}
		r.Why = "changed rows of " + tables(r.reached) + ", through a foreign key"
	}
	return err
}

// keep adds a row to what the commit changed, one that this commit also put back as one row with it: both are found by
// the key it has now.
func (a *applier) keep(r Row) error {
	if r.Kind == Updated && r.before != nil && r.after != nil {
		for i := range a.out.Rows {
			first := &a.out.Rows[i]
			if first.after == nil || !same(first.after, r.before) {
				continue
			}
			first.after, first.now, first.Why = r.after, r.now, cmp.Or(first.Why, r.Why)
			for j, back := range r.back {
				if first.back != nil {
					first.back[j] = first.back[j] || back
				}
			}
			return nil
		}
	}
	return a.add(r)
}
