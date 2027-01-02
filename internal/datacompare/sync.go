package datacompare

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// lockRows is how many rows one statement locks, or deletes where the engine finds a refused one by savepoint,
	// and flushBytes how much of their values waits to be written.
	lockRows   = 100
	flushBytes = 4 << 20
	// scriptRows is how many rows an insert of a script holds.
	scriptRows = 100
)

// TableSelection is what a sync writes of one pair, by its place in the plan.
type TableSelection struct {
	Table int
	Picks [kinds]Pick
}

// Pick is differences of one kind: every one but those of IDs, or those alone.
type Pick struct {
	All bool
	IDs []ID
	// Rows is how many the customer was shown that they are. A sync of any other number is refused.
	Rows uint64
}

type Selection struct {
	Tables []TableSelection
	// Sequences moves the sequences behind the target's identities past the numbers inserted.
	Sequences bool
	// Cascades are the rows the customer has agreed to lose or have changed beside those selected.
	Cascades []Cascade
}

// ErrReadOnly is a sync of a target whose connection was opened read-only.
var ErrReadOnly = errors.New("the target's connection is read-only")

// SelectionError is a selection no sync can write.
type SelectionError struct{ reason string }

func (e *SelectionError) Error() string { return e.reason }

func selectionError(format string, args ...any) error {
	return &SelectionError{reason: fmt.Sprintf(format, args...)}
}

// ChangedError is a sync that kept nothing, since rows are not as they were when they were compared.
type ChangedError struct {
	Table string
	Kind  Kind
	Rows  uint64
}

func (e *ChangedError) Error() string {
	if e.Rows == 0 {
		return fmt.Sprintf("the rows to %s in %s have changed since they were compared", e.Kind, e.Table)
	}
	if e.Rows == 1 {
		return fmt.Sprintf("a row to %s in %s has changed since it was compared", e.Kind, e.Table)
	}
	return fmt.Sprintf("%d rows to %s in %s have changed since they were compared", e.Rows, e.Kind, e.Table)
}

// RefusedError is a sync that kept nothing, since the database refused a row or would have kept it as another.
type RefusedError struct {
	Table string
	Kind  Kind
	// Key is the row's, a column and its value each, and empty where the row is not known.
	Key []string
	Err error
}

func (e *RefusedError) Error() string {
	if len(e.Key) == 0 {
		return fmt.Sprintf("could not %s in %s: %s", e.Kind, e.Table, e.Err)
	}
	return fmt.Sprintf("could not %s the row %s in %s: %s", e.Kind, strings.Join(e.Key, ", "), e.Table, e.Err)
}

func (e *RefusedError) Unwrap() error { return e.Err }

// Synced is what a sync wrote, all of it or none.
type Synced struct {
	Tables []SyncedTable
	Moved  []engine.MovedSequence
	// MoveErr says why a sequence was not moved, the rows kept all the same.
	MoveErr error
}

type SyncedTable struct {
	Table   int
	Written [kinds]uint64
	// New are the differences of the kinds chosen that were not there when the tables were compared, left alone.
	New uint64
	// Altered are the rows a trigger of the target's changed as they were written.
	Altered uint64
}

type syncer struct {
	res            *Result
	d              engine.DataDialect
	source, target engine.DataReader
	// writer is nil where a script is written, to script.
	writer engine.DataWriter
	script io.Writer
	// rows reads the target's rows by their keys: the writer, or a script's own reader where a table's key is not sure.
	rows interface {
		ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func(values [][]byte) error) error
	}
	// held is how much the works keep.
	held     int
	works    []*work
	cascades []Cascade
	progress func(table int, written uint64)
}

// Sync writes the selected differences to the target in one transaction, and only as they were when compared: the
// rows are read again, and each is locked and looked at before it is changed.
func (r *Result) Sync(ctx context.Context, sel Selection, progress func(table int, written uint64)) (*Synced, error) {
	if r.Plan.Target.DB.Info().ReadOnly {
		return nil, ErrReadOnly
	}
	works, err := r.works(sel)
	if err != nil {
		return nil, err
	}
	// The target's own snapshot is taken before the writer holds the database.
	source, target, err := r.Plan.readers(ctx, true)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	defer target.Close()
	writer, err := r.Plan.Target.database().DataWriter(ctx)
	if err != nil {
		return nil, err
	}
	defer writer.Rollback()
	s := &syncer{res: r, d: r.Plan.Target.database().DataDialect(), source: source, target: target, writer: writer, rows: writer, works: works, progress: progress}
	if err := s.write(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if uncovered := s.uncovered(sel.Cascades); len(uncovered) > 0 {
		return nil, &CascadeError{Cascades: s.cascades}
	}
	out := &Synced{}
	mover, moves := r.Plan.Target.DB.(engine.SequenceMover)
	moves = moves && sel.Sequences
	if moves {
		out.Moved, out.MoveErr = s.move(ctx, mover, writer)
	}
	// SQLite commits once nothing else reads the file.
	source.Close()
	target.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := writer.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit: %w", err)
	}
	if moves {
		moved, err := s.move(ctx, mover, nil)
		out.Moved, out.MoveErr = append(out.Moved, moved...), errors.Join(out.MoveErr, err)
	}
	for _, w := range works {
		out.Tables = append(out.Tables, w.out)
	}
	return out, nil
}

// Script writes the selected differences as the target's SQL, each line of header a comment at its head.
func (r *Result) Script(ctx context.Context, sel Selection, header []string, to io.Writer, progress func(table int, written uint64)) (*Synced, error) {
	works, err := r.works(sel)
	if err != nil {
		return nil, err
	}
	source, target, err := r.Plan.readers(ctx, false)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	defer target.Close()
	s := &syncer{res: r, d: r.Plan.Target.database().DataDialect(), source: source, target: target, script: to, works: works, progress: progress}
	if slices.ContainsFunc(works, func(w *work) bool { return !w.sure }) {
		rows, err := r.Plan.Target.DB.DataReader(ctx, false)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		s.rows = rows
	}
	if note := s.d.Script.Note; note != "" {
		header = append(slices.Clone(header), note)
	}
	for _, line := range header {
		if err := s.comment(line); err != nil {
			return nil, err
		}
	}
	for _, w := range works {
		if !w.kinds[Delete] {
			continue
		}
		keys, err := r.Plan.Target.database().Referencing(ctx, w.t.Target.Schema, w.t.Target.Name)
		if err != nil {
			return nil, err
		}
		for _, fk := range keys {
			if spreads(fk) {
				if err := s.comment(fmt.Sprintf("A delete from %s reaches the rows of %s that reference it: %s, on delete %s.", w.t.Target.Name, fk.Table, fk.Name, fk.OnDelete)); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := s.statements(append([]string{""}, s.d.Script.Begin...)); err != nil {
		return nil, err
	}
	if err := s.write(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	before, after := "", ""
	if mover, ok := r.Plan.Target.DB.(engine.SequenceMover); ok && sel.Sequences {
		before, after = s.sequenceScript(mover)
	}
	if _, err := io.WriteString(to, before); err != nil {
		return nil, err
	}
	if err := s.statements(append([]string{""}, s.d.Script.End...)); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(to, after); err != nil {
		return nil, err
	}
	out := &Synced{}
	for _, w := range works {
		out.Tables = append(out.Tables, w.out)
	}
	return out, nil
}

func (s *syncer) comment(line string) error {
	// A line break in a name would end the comment.
	_, err := io.WriteString(s.script, "-- "+strings.Join(strings.Fields(line), " ")+"\n")
	return err
}

func (s *syncer) statements(statements []string) error {
	for _, statement := range statements {
		if statement != "" {
			statement += ";"
		}
		if _, err := io.WriteString(s.script, statement+"\n"); err != nil {
			return err
		}
	}
	return nil
}

// write inserts and updates, a referenced table before those that reference it, then deletes the other way round.
func (s *syncer) write(ctx context.Context) error {
	first := map[*work]bool{}
	for _, w := range s.works {
		// A new row may take a unique value a row to delete still holds, which no key keeps from going first.
		if w.kinds[Delete] && w.kinds[Insert] && w.t.Target.Unique && len(w.lateOut) == 0 {
			keys, err := s.res.Plan.Target.database().Referencing(ctx, w.t.Target.Schema, w.t.Target.Name)
			if err != nil {
				return err
			}
			first[w] = len(keys) == 0
		}
		if first[w] {
			if err := s.deletes(ctx, w, true); err != nil {
				return err
			}
		}
		if err := s.insertsAndUpdates(ctx, w); err != nil {
			return err
		}
	}
	for _, w := range s.works {
		if err := s.late(ctx, w); err != nil {
			return err
		}
	}
	for _, w := range s.works {
		if w.kinds[Delete] && len(w.lateOut) > 0 {
			if err := s.unlink(ctx, w); err != nil {
				return err
			}
		}
	}
	for _, w := range slices.Backward(s.works) {
		if w.kinds[Delete] && !first[w] {
			if err := s.deletes(ctx, w, len(w.lateOut) == 0); err != nil {
				return err
			}
		}
	}
	return nil
}

// queue gathers differences until there are enough to write.
type queue struct {
	ops   []*op
	bytes int
	limit int
	flush func(ops []*op) error
}

func (q *queue) add(o *op) error {
	q.ops = append(q.ops, o)
	if q.bytes += o.size(); len(q.ops) < q.limit && q.bytes < flushBytes {
		return nil
	}
	return q.end()
}

func (q *queue) end() error {
	if len(q.ops) == 0 {
		return nil
	}
	err := q.flush(q.ops)
	q.ops, q.bytes = q.ops[:0], 0
	return err
}

func (s *syncer) insertsAndUpdates(ctx context.Context, w *work) error {
	updates := &queue{limit: lockRows, flush: func(ops []*op) error { return s.updates(ctx, w, ops) }}
	inserts := &queue{limit: s.insertRows(w), flush: func(ops []*op) error { return s.inserts(ctx, w, ops) }}
	switch {
	case !w.kinds[Insert] && !w.kinds[Update]:
		return nil
	case w.kinds[Insert] && w.kinds[Update] && w.t.Target.Unique:
		// An update gives up the unique value an insert takes.
		if err := s.each(ctx, w, [kinds]bool{Update: true}, false, updates.add); err != nil {
			return err
		}
		if err := updates.end(); err != nil {
			return err
		}
		if err := s.each(ctx, w, [kinds]bool{Insert: true}, false, inserts.add); err != nil {
			return err
		}
	default:
		err := s.each(ctx, w, [kinds]bool{Insert: true, Update: true}, false, func(o *op) error {
			if o.kind == Insert {
				return inserts.add(o)
			}
			return updates.add(o)
		})
		if err != nil {
			return err
		}
	}
	if err := updates.end(); err != nil {
		return err
	}
	if err := inserts.end(); err != nil {
		return err
	}
	if w.touched[Insert] && s.identity(w) && s.d.IdentityInsert != nil {
		return s.plain(ctx, s.d.IdentityInsert(w.rel, false))
	}
	return nil
}

// insertRows is how many rows of the table one insert holds.
func (s *syncer) insertRows(w *work) int {
	n := s.d.InsertBatch
	if s.script != nil {
		n = scriptRows
	} else if n == 1 {
		// They go to the server together all the same.
		return lockRows
	}
	for i := range w.t.compared {
		if w.t.column(i).Target.Alone {
			return 1
		}
	}
	return max(1, min(n, s.d.MaxParams/len(w.t.compared)))
}

func (s *syncer) identity(w *work) bool {
	for i := range w.t.compared {
		if w.t.column(i).Target.Identity {
			return true
		}
	}
	return false
}

// inserts writes new rows. Those that leave the same columns to the table's defaults go together, since only a column
// that a statement does not name gets one.
func (s *syncer) inserts(ctx context.Context, w *work, ops []*op) error {
	if w.t.Exported == nil {
		return s.insert(ctx, w, ops, nil)
	}
	for len(ops) > 0 {
		left, n := w.leaves(ops[0]), 1
		for n < len(ops) && slices.Equal(left, w.leaves(ops[n])) {
			n++
		}
		if err := s.insert(ctx, w, ops[:n], left); err != nil {
			return err
		}
		ops = ops[n:]
	}
	return nil
}

func (s *syncer) insert(ctx context.Context, w *work, ops []*op, left []int) error {
	if !w.touched[Insert] && s.identity(w) && s.d.IdentityInsert != nil {
		if err := s.plain(ctx, s.d.IdentityInsert(w.rel, true)); err != nil {
			return err
		}
	}
	w.touched[Insert] = true
	if !w.sure {
		// No unique key of the target's stops a row another session has inserted since, or one its database takes for
		// the same.
		wanted := byName(ops, w.t.nameOf)
		st, columns := s.selectRows(w, ops, true)
		err := s.rows.ReadData(ctx, st, columns, func(row [][]byte) error {
			if wanted[w.t.keyName(false, row)] == nil {
				return w.ambiguous()
			}
			return &ChangedError{Table: w.t.Target.Name, Kind: Insert}
		})
		if err != nil {
			return err
		}
	}
	var places []int
	var columns []string
	for i := range w.t.compared {
		if !slices.Contains(left, i) {
			places, columns = append(places, i), append(columns, s.d.Quote(w.t.column(i).Target.Name))
		}
	}
	into := "INSERT INTO " + w.rel + " (" + strings.Join(columns, ", ") + ")"
	if s.identity(w) {
		into += s.d.Overriding
	}
	build := func(ops []*op) (engine.DataStatement, error) {
		st := &statement{d: s.d, script: s.script != nil}
		rows := make([][]string, len(ops))
		for n, o := range ops {
			late := w.deferred(o)
			rows[n] = make([]string, len(places))
			for at, i := range places {
				c := w.t.column(i)
				var v []byte
				if !slices.Contains(late, i) {
					v = st.given(w, o, i)
				}
				rows[n][at] = st.value(c.Target, v)
			}
			if st.script && s.d.InsertRows != nil {
				rows[n][0] = "\n" + rows[n][0]
			}
		}
		if len(rows) > 1 && s.d.InsertRows != nil {
			return st.done(into + s.d.InsertRows(rows))
		}
		tuples := make([]string, len(rows))
		for n, row := range rows {
			tuples[n] = "(" + st.list(row, ", ") + ")"
		}
		return st.done(into + " VALUES " + st.list(tuples, ", "))
	}
	if err := s.run(ctx, w, Insert, ops, s.together(ops), build); err != nil {
		return err
	}
	return s.confirm(ctx, w, Insert, ops, func(o *op, i int) ([]byte, bool) {
		if slices.Contains(w.deferred(o), i) {
			return nil, true
		}
		return o.source[i], !slices.Contains(left, i)
	})
}

// together is how many of the rows one statement holds: every one, but for an engine that takes them one at a time.
func (s *syncer) together(ops []*op) int {
	if s.script == nil && s.d.InsertBatch == 1 {
		return 1
	}
	return len(ops)
}

func (s *syncer) updates(ctx context.Context, w *work, ops []*op) error {
	w.touched[Update] = true
	if err := s.lock(ctx, w, ops); err != nil {
		return err
	}
	// A row whose late columns alone differ is written once they are.
	var now []*op
	for _, o := range ops {
		if len(w.deferred(o)) < len(o.changed) {
			now = append(now, o)
		} else {
			s.wrote(w, Update, 1)
		}
	}
	if len(now) == 0 {
		return nil
	}
	set := func(o *op, i int) bool {
		return !slices.Contains(w.deferred(o), i) && (slices.Contains(o.changed, i) || w.t.column(i).Target.Always)
	}
	err := s.run(ctx, w, Update, now, 1, func(ops []*op) (engine.DataStatement, error) { return s.update(w, ops[0], set) })
	if err != nil {
		return err
	}
	return s.confirm(ctx, w, Update, now, func(o *op, i int) ([]byte, bool) { return o.source[i], set(o, i) })
}

// update sets the columns chosen to the source's values.
func (s *syncer) update(w *work, o *op, set func(o *op, i int) bool) (engine.DataStatement, error) {
	st := &statement{d: s.d, script: s.script != nil}
	sets := slices.Clone(w.still)
	for i := range w.t.compared {
		if set(o, i) {
			c := w.t.column(i)
			sets = append(sets, s.d.Quote(c.Target.Name)+" = "+st.value(c.Target, st.given(w, o, i)))
		}
	}
	where := st.where(w, [][][]byte{w.key(o)})
	return st.done("UPDATE " + w.from + " SET " + st.list(sets, ", ") + " WHERE " + where)
}

// late sets the columns that waited for the rows they reference.
func (s *syncer) late(ctx context.Context, w *work) error {
	if len(w.lateIn) == 0 || (!w.kinds[Insert] && !w.kinds[Update]) {
		return nil
	}
	set := func(o *op, i int) bool { return slices.Contains(w.deferred(o), i) || w.t.column(i).Target.Always }
	q := &queue{limit: lockRows, flush: func(ops []*op) error {
		err := s.runUncounted(ctx, w, Update, ops, func(ops []*op) (engine.DataStatement, error) { return s.update(w, ops[0], set) })
		if err != nil {
			return err
		}
		return s.confirm(ctx, w, Update, ops, func(o *op, i int) ([]byte, bool) { return o.source[i], set(o, i) })
	}}
	err := s.each(ctx, w, [kinds]bool{Insert: true, Update: true}, true, func(o *op) error {
		if len(w.deferred(o)) == 0 {
			return nil
		}
		return q.add(o)
	})
	if err != nil {
		return err
	}
	return q.end()
}

// unlink sets the columns that reference rows deleted first to NULL, in the rows to delete.
func (s *syncer) unlink(ctx context.Context, w *work) error {
	q := &queue{limit: lockRows, flush: func(ops []*op) error {
		w.touched[Delete] = true
		if err := s.lock(ctx, w, ops); err != nil {
			return err
		}
		linked := slices.DeleteFunc(slices.Clone(ops), func(o *op) bool {
			return !slices.ContainsFunc(w.lateOut, func(i int) bool { return o.target[i] != nil })
		})
		if len(linked) == 0 {
			return nil
		}
		return s.runUncounted(ctx, w, Delete, linked, func(ops []*op) (engine.DataStatement, error) {
			st := &statement{d: s.d, script: s.script != nil}
			var sets []string
			for i := range w.t.compared {
				switch name := s.d.Quote(w.t.column(i).Target.Name); {
				case slices.Contains(w.lateOut, i):
					sets = append(sets, name+" = NULL")
				case w.t.column(i).Target.Always:
					// As it is: the delete that follows finds the row by it where it is of the key.
					sets = append(sets, name+" = "+name)
				}
			}
			where := st.where(w, [][][]byte{w.targetKey(ops[0])})
			return st.done("UPDATE " + w.from + " SET " + strings.Join(sets, ", ") + " WHERE " + where)
		})
	}}
	if err := s.each(ctx, w, [kinds]bool{Delete: true}, false, q.add); err != nil {
		return err
	}
	return q.end()
}

func (s *syncer) deletes(ctx context.Context, w *work, lock bool) error {
	var spreading []engine.ForeignKey
	if s.writer != nil {
		keys, err := s.res.Plan.Target.database().Referencing(ctx, w.t.Target.Schema, w.t.Target.Name)
		if err != nil {
			return err
		}
		spreading = slices.DeleteFunc(keys, func(fk engine.ForeignKey) bool { return !spreads(fk) })
	}
	q := &queue{limit: lockRows, flush: func(ops []*op) error {
		w.touched[Delete] = true
		if lock {
			if err := s.lock(ctx, w, ops); err != nil {
				return err
			}
		}
		if err := s.reach(ctx, w, ops, spreading); err != nil {
			return err
		}
		err := s.run(ctx, w, Delete, ops, s.together(ops), func(ops []*op) (engine.DataStatement, error) {
			st := &statement{d: s.d, script: s.script != nil}
			where := st.where(w, keysOf(ops, w.key))
			return st.done("DELETE FROM " + w.from + " WHERE " + where)
		})
		if err != nil || s.writer == nil || len(w.t.Target.Triggers) == 0 {
			return err
		}
		if gone, err := s.gone(ctx, w, ops); gone || err != nil {
			return err
		}
		return &RefusedError{Table: w.t.Target.Name, Kind: Delete, Err: errors.New("the rows are there after they are deleted, so a trigger stands in the way")}
	}}
	if err := s.each(ctx, w, [kinds]bool{Delete: true}, !lock, q.add); err != nil {
		return err
	}
	return q.end()
}

// selectRows reads the target's rows of the ops' keys, and with hold keeps them as they are until the sync ends.
func (s *syncer) selectRows(w *work, ops []*op, hold bool) (engine.DataStatement, []engine.DataColumn) {
	st := &statement{d: s.d}
	columns := make([]engine.DataColumn, len(w.t.compared))
	selected := make([]string, len(w.t.compared))
	for i := range w.t.compared {
		columns[i] = *w.t.column(i).Target
		selected[i] = render(columns[i].Read, s.d.Quote(columns[i].Name))
	}
	hint, clause := "", ""
	if hold && s.writer != nil {
		hint, clause = s.d.LockHint, s.d.LockClause
	}
	where := st.where(w, keysOf(ops, w.key))
	out, _ := st.done("SELECT " + strings.Join(selected, ", ") + " FROM " + w.from + hint + " WHERE " + where + clause)
	return out, columns
}

// lock holds the target's rows, and refuses the sync unless each is as it was compared. A script holds nothing, and
// needs no look at a row its key alone can name.
func (s *syncer) lock(ctx context.Context, w *work, ops []*op) error {
	if s.writer == nil && w.sure {
		return nil
	}
	wanted := byName(ops, w.t.nameOf)
	st, columns := s.selectRows(w, ops, true)
	var changed uint64
	err := s.rows.ReadData(ctx, st, columns, func(row [][]byte) error {
		key := w.t.keyName(false, row)
		o := wanted[key]
		if o == nil {
			return w.ambiguous()
		}
		delete(wanted, key)
		for i, v := range row {
			if (v == nil) != (o.target[i] == nil) || !bytes.Equal(v, o.target[i]) {
				changed++
				break
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if changed += uint64(len(wanted)); changed > 0 {
		return &ChangedError{Table: w.t.Target.Name, Kind: ops[0].kind, Rows: changed}
	}
	return nil
}

// confirm reads back the rows just written, and refuses the sync unless each holds what it was given. A database may
// cut a value to fit, put its own in place of a NULL, or run a trigger in place of the statement, and count the row as
// written all the same. A trigger may mean to change a row, so what it changed is counted instead. set is the source's
// value a column was given, where it was given one.
func (s *syncer) confirm(ctx context.Context, w *work, kind Kind, ops []*op, set func(o *op, i int) (value []byte, given bool)) error {
	if s.writer == nil {
		return nil
	}
	wanted := byName(ops, w.keptAs)
	st, columns := s.selectRows(w, ops, false)
	var a, b []byte
	err := s.writer.ReadData(ctx, st, columns, func(row [][]byte) error {
		key := w.t.keyName(false, row)
		o := wanted[key]
		delete(wanted, key)
		for i := range row {
			if o == nil {
				break
			}
			v, given := set(o, i)
			if !given {
				continue
			}
			c := w.t.column(i)
			if same, _ := c.pair.same(v, row[i], &a, &b); same {
				continue
			}
			if len(w.t.Target.Triggers) > 0 {
				w.out.Altered++
				break
			}
			return &RefusedError{Table: w.t.Target.Name, Kind: kind, Key: w.shown(o), Err: fmt.Errorf("%s would be kept as %s, where the source has %s", c.Target.Name, quoted(c.Target, row[i]), quoted(c.Source, v))}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, o := range ops {
		if len(wanted) == 0 {
			break
		}
		if _, lost := wanted[w.keptAs(o)]; lost {
			return &RefusedError{Table: w.t.Target.Name, Kind: kind, Key: w.shown(o), Err: errors.New("it is not there once it is written, so a trigger stands in its way")}
		}
	}
	return nil
}

// plain runs a statement of no row's.
func (s *syncer) plain(ctx context.Context, sql string) error {
	if s.script != nil {
		return s.statements([]string{sql})
	}
	_, err := s.writer.ExecData(ctx, []engine.DataStatement{{SQL: sql}})
	return err
}

func (s *syncer) wrote(w *work, kind Kind, rows int) {
	w.out.Written[kind] += uint64(rows)
	if s.progress != nil {
		var total uint64
		for _, n := range w.out.Written {
			total += n
		}
		s.progress(w.place, total)
	}
}

func (s *syncer) run(ctx context.Context, w *work, kind Kind, ops []*op, per int, build func(ops []*op) (engine.DataStatement, error)) error {
	if err := s.exec(ctx, w, kind, ops, per, build); err != nil {
		return err
	}
	s.wrote(w, kind, len(ops))
	return nil
}

// runUncounted runs a statement a row that is one step of a difference counted at another.
func (s *syncer) runUncounted(ctx context.Context, w *work, kind Kind, ops []*op, build func(ops []*op) (engine.DataStatement, error)) error {
	return s.exec(ctx, w, kind, ops, 1, build)
}

// exec runs a statement for each per of the ops, and names the row the database refused.
func (s *syncer) exec(ctx context.Context, w *work, kind Kind, ops []*op, per int, build func(ops []*op) (engine.DataStatement, error)) error {
	var stmts []engine.DataStatement
	var parts [][]*op
	for part := range slices.Chunk(ops, per) {
		st, err := build(part)
		if err != nil && len(part) > 1 {
			// Built one at a time, the row at fault is named.
			return s.exec(ctx, w, kind, ops, 1, build)
		}
		if err != nil {
			return &RefusedError{Table: w.t.Target.Name, Kind: kind, Key: w.shown(part[0]), Err: err}
		}
		stmts, parts = append(stmts, st), append(parts, part)
	}
	if s.script != nil {
		for _, st := range stmts {
			if err := s.statements([]string{st.SQL}); err != nil {
				return err
			}
		}
		return nil
	}
	if per > 1 {
		if err := s.plain(ctx, s.d.Savepoints.Set); err != nil {
			return err
		}
	}
	changed, err := s.writer.ExecData(ctx, stmts)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		refused := &RefusedError{Table: w.t.Target.Name, Kind: kind, Err: err}
		if len(changed) < len(parts) && len(parts[len(changed)]) == 1 {
			refused.Key = w.shown(parts[len(changed)][0])
			return refused
		}
		// The database may have ended the transaction with the statement, and then has no savepoint to return to.
		if per == 1 || s.plain(ctx, s.d.Savepoints.RollbackTo) != nil {
			return refused
		}
		return s.exec(ctx, w, kind, ops, 1, build)
	}
	if per > 1 && s.d.Savepoints.Release != "" {
		if err := s.plain(ctx, s.d.Savepoints.Release); err != nil {
			return err
		}
	}
	for i, part := range parts {
		if changed[i] == int64(len(part)) {
			continue
		}
		if kind == Delete && changed[i] < int64(len(part)) {
			// A row that references another to delete went with it.
			gone, err := s.gone(ctx, w, part)
			if err != nil {
				return err
			}
			if gone {
				continue
			}
		}
		refused := &RefusedError{Table: w.t.Target.Name, Kind: kind, Err: fmt.Errorf("the statement changed %d rows and not %d, so a trigger or a rule stands in its way", changed[i], len(part))}
		if len(part) == 1 {
			refused.Key = w.shown(part[0])
		}
		return refused
	}
	return nil
}

func (s *syncer) gone(ctx context.Context, w *work, ops []*op) (bool, error) {
	st, columns := s.selectRows(w, ops, false)
	gone := true
	err := s.writer.ReadData(ctx, st, columns, func([][]byte) error { gone = false; return nil })
	return gone, err
}

// sequenceScript is what moves the sequences in a script: before its transaction ends, and after it.
func (s *syncer) sequenceScript(mover engine.SequenceMover) (before, after string) {
	for _, w := range s.works {
		columns := w.numbered()
		if len(columns) == 0 {
			continue
		}
		text, late := mover.SequenceScript(w.t.Target.Schema, w.t.Target.Name, columns)
		if late {
			after += "\n" + text
		} else {
			before += "\n" + text
		}
	}
	return before, after
}

// move moves the sequences behind the numbers inserted.
func (s *syncer) move(ctx context.Context, mover engine.SequenceMover, writer engine.DataWriter) ([]engine.MovedSequence, error) {
	var out []engine.MovedSequence
	for _, w := range s.works {
		columns := w.numbered()
		if len(columns) == 0 {
			continue
		}
		moved, err := mover.MoveSequences(ctx, writer, w.t.Target.Schema, w.t.Target.Name, columns)
		out = append(out, moved...)
		if err != nil {
			return out, fmt.Errorf("failed to move the sequence of %s: %w", w.t.Target.Name, err)
		}
	}
	return out, nil
}
