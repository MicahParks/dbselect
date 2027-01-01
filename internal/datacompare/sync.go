package datacompare

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"
	"strconv"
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
	// keptBytes is how much of a table's work is kept for its next step: past it, the step reads the table again.
	keptBytes = 8 << 20
	// linkBytes is how much is kept, past keptBytes, of the keys and the links of a table that references itself or
	// waits for another: its second step needs no more, and need not read the table as its first one left it.
	linkBytes = 64 << 20
	// heldBytes bounds what the tables of a sync keep between them.
	heldBytes = 128 << 20
	// lineBytes is about how long a script's line grows before a list goes on in the next: SQL*Plus drops a line past
	// 2,499 characters.
	lineBytes = 1000
	// cascadeDepth is how many foreign keys a count of what a delete takes with it follows, one after another.
	cascadeDepth = 6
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

// Cascade is rows a delete reaches through a foreign key that none of the selected differences names.
type Cascade struct {
	Schema, Table, Constraint string
	// Action is the key's: "cascade", "set null", or "set default".
	Action string
	Rows   uint64
	// More is a chain of keys longer than was followed.
	More bool
}

func (c Cascade) covers(other Cascade) bool {
	return c.Schema == other.Schema && c.Table == other.Table && c.Constraint == other.Constraint && c.Action == other.Action &&
		c.Rows >= other.Rows && (c.More || !other.More)
}

// ErrReadOnly is a sync of a target whose connection was opened read-only.
var ErrReadOnly = errors.New("the target's connection is read-only")

// SelectionError is a selection no sync can write.
type SelectionError struct{ reason string }

func (e *SelectionError) Error() string { return e.reason }

func selectionError(format string, args ...any) error {
	return &SelectionError{reason: fmt.Sprintf(format, args...)}
}

// CascadeError is a sync that kept nothing, since its deletes reach rows no one agreed to.
type CascadeError struct{ Cascades []Cascade }

func (e *CascadeError) Error() string {
	parts := make([]string, len(e.Cascades))
	for i, c := range e.Cascades {
		parts[i] = fmt.Sprintf("%d of %s (%s, on delete %s)", c.Rows, c.Table, c.Constraint, c.Action)
	}
	return "the deletes reach rows that were not selected: " + strings.Join(parts, ", ")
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

// op is a difference to write, its values its own.
type op struct {
	kind           Kind
	source, target [][]byte
	changed        []int
}

func (o *op) size() int {
	n := 64
	for _, row := range [][][]byte{o.source, o.target} {
		for _, v := range row {
			n += len(v) + 24
		}
	}
	return n
}

func opOf(d *diff) *op {
	own := func(row [][]byte) [][]byte {
		if row == nil {
			return nil
		}
		n := 0
		for _, v := range row {
			n += len(v)
		}
		out, buf := make([][]byte, len(row)), make([]byte, 0, n)
		for i, v := range row {
			if v != nil {
				start := len(buf)
				buf = append(buf, v...)
				out[i] = buf[start:len(buf):len(buf)]
			}
		}
		return out
	}
	return &op{kind: d.kind, source: own(d.source), target: own(d.target), changed: slices.Clone(d.changed)}
}

// work is one table of a sync.
type work struct {
	r     *TableResult
	t     *Table
	place int
	// kinds are those with a row picked, ids and all their Picks', and rows how many each comes to.
	kinds [kinds]bool
	ids   [kinds]map[ID]bool
	all   [kinds]bool
	rows  [kinds]uint64
	// rel is the table a row is inserted into, and from what its own rows are read and changed in.
	rel, from string
	// sure is a key the target itself keeps unique.
	sure bool
	// still are the columns left out that MySQL would change with every update, each set to itself.
	still []string
	// lateIn are the places of the columns that reference a row a later insert may bring: they are set once every
	// row is there. lateOut reference one a delete takes first: they are set to NULL before any delete.
	lateIn, lateOut []int
	// parent is the place of the one column that references the table's own key, or below zero.
	parent int
	// own writes a target's key value back as the target reads it.
	own []valuePair

	kept   []*op
	bytes  int
	merged bool
	whole  bool
	// links are kept's rows with their keys and late columns alone, and linked whether they are every one.
	links      []*op
	linksBytes int
	linked     bool
	touched    [kinds]bool
	out        SyncedTable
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

// works checks the selection against what was compared, and puts its tables in the order their rows are inserted.
func (r *Result) works(sel Selection) ([]*work, error) {
	var works []*work
	seen := map[int]bool{}
	for _, chosen := range sel.Tables {
		if chosen.Table < 0 || chosen.Table >= len(r.Tables) || seen[chosen.Table] {
			return nil, selectionError("no table %d was compared", chosen.Table)
		}
		seen[chosen.Table] = true
		tr := r.Tables[chosen.Table]
		t := tr.Table
		if t.Why != "" || tr.Err != nil {
			return nil, selectionError("a table that was not compared cannot be synced")
		}
		name := t.Target.Name
		if t.Target.NoSync != "" {
			return nil, selectionError("%s cannot be synced: %s", name, t.Target.NoSync)
		}
		if why := tr.NoSync(); why != "" {
			return nil, selectionError("%s cannot be synced: %s", name, why)
		}
		w := &work{r: tr, t: t, place: chosen.Table, rel: r.Plan.Target.relation(name), from: r.Plan.Target.from(t.Target), parent: -1, out: SyncedTable{Table: chosen.Table}}
		for k, pick := range chosen.Picks {
			w.all[k], w.ids[k] = pick.All, make(map[ID]bool, len(pick.IDs))
			for _, id := range pick.IDs {
				w.ids[k][id] = true
			}
			count, named := tr.found[k].count, uint64(len(w.ids[k]))
			if w.rows[k] = named; pick.All {
				w.rows[k] = count - min(count, named)
			}
			if named > count || w.rows[k] != pick.Rows {
				return nil, selectionError("%d rows to %s in %s were checked, and the sync was asked for %d of its %d", pick.Rows, Kind(k), name, w.rows[k], count)
			}
			w.kinds[k] = w.rows[k] > 0
		}
		if w.kinds[Insert] && t.Target.NoInsert != "" {
			return nil, selectionError("%s takes no insert: %s", name, t.Target.NoInsert)
		}
		if w.kinds == [kinds]bool{} {
			continue
		}
		for _, k := range t.keys {
			c := t.column(k).Target
			w.own = append(w.own, pairOf(c.Type, c.Type))
		}
		w.sure = slices.Equal(slices.Sorted(slices.Values(t.KeyNames())), slices.Sorted(slices.Values(t.Target.Key)))
		for _, c := range t.Columns {
			if c.Left && c.Target.Always {
				column := r.Plan.Target.database().DataDialect().Quote(c.Target.Name)
				w.still = append(w.still, column+" = "+column)
			}
		}
		works = append(works, w)
	}
	if len(works) == 0 {
		return nil, selectionError("nothing is selected")
	}
	return order(works), nil
}

// order puts each table after those its foreign keys reference, and has the columns that reference what comes later
// written late.
func order(works []*work) []*work {
	tables := make([]*engine.DataTable, len(works))
	for i, w := range works {
		tables[i] = w.t.Target
	}
	places := engine.KeyOrder(tables)
	keys := engine.LateKeys(tables, places)
	out := make([]*work, len(works))
	for i, place := range places {
		w := works[place]
		out[i] = w
		for _, fk := range keys[place] {
			to := works[slices.IndexFunc(tables, func(t *engine.DataTable) bool { return t.Schema == fk.RefSchema && t.Name == fk.RefTable })]
			var late []int
			for _, name := range fk.Columns {
				i := slices.IndexFunc(w.t.compared, func(c int) bool { return w.t.Columns[c].Target.Name == name })
				if i >= 0 && w.t.column(i).Target.Nullable && !w.t.isKey(i) {
					late = append(late, i)
				}
			}
			if to.kinds[Insert] {
				w.lateIn = union(w.lateIn, late)
			}
			if to.kinds[Delete] {
				w.lateOut = union(w.lateOut, late)
			}
			if to == w && len(late) == 1 && len(fk.Columns) == 1 && slices.Equal(fk.RefColumns, w.t.KeyNames()) &&
				w.t.column(late[0]).Target.Type.Kind == w.t.column(w.t.keys[0]).Target.Type.Kind {
				w.parent = late[0]
			}
		}
		w.linked = len(w.lateIn)+len(w.lateOut) > 0
	}
	return out
}

func union(a, b []int) []int {
	for _, i := range b {
		if !slices.Contains(a, i) {
			a = append(a, i)
		}
	}
	return a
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

// link is the op with its key, its late columns, and the columns every update sets, and no more.
func (w *work) link(o *op) *op {
	out := &op{kind: o.kind, changed: o.changed}
	of := func(row [][]byte) [][]byte {
		if row == nil {
			return nil
		}
		some := make([][]byte, len(row))
		for i := range row {
			if w.t.isKey(i) || w.t.column(i).Target.Always || slices.Contains(w.lateIn, i) || slices.Contains(w.lateOut, i) {
				some[i] = bytes.Clone(row[i])
			}
		}
		return some
	}
	out.source, out.target = of(o.source), of(o.target)
	return out
}

// each hands on the table's selected differences of the kinds wanted. The first time it reads both sides again, and
// refuses the sync unless every difference that was compared is there as it was. links is a step that needs no more
// of a row than its link.
func (s *syncer) each(ctx context.Context, w *work, want [kinds]bool, links bool, fn func(o *op) error) error {
	if w.whole || (links && w.merged && w.linked) {
		kept := w.kept
		if !w.whole {
			kept = w.links
		}
		for _, o := range kept {
			if want[o.kind] {
				if err := fn(o); err != nil {
					return err
				}
			}
		}
		return nil
	}
	check, first := want, !w.merged
	if first {
		check = w.kinds
	}
	for k := range check {
		check[k] = check[k] && w.kinds[k]
		if check[k] && w.touched[k] && s.target.Moves() != "" {
			return fmt.Errorf("%s has too many rows to %s for a database without snapshot isolation, since its rows reference each other: sync it alone, or allow snapshot isolation", w.t.Target.Name, Kind(k))
		}
	}
	var matched, picked [kinds]uint64
	var digests [kinds]hash.Hash
	for k := range digests {
		digests[k] = sha256.New()
	}
	keep := first
	_, err := w.t.merge(ctx, s.res.Plan, s.source, s.target, nil, nil, func(d *diff) error {
		if !check[d.kind] {
			return nil
		}
		id := idOf(d)
		found := &w.r.found[d.kind]
		switch {
		case found.over:
			digests[d.kind].Write(id[:])
		case !found.has(id):
			if first {
				w.out.New++
			}
			return nil
		}
		matched[d.kind]++
		if w.ids[d.kind][id] == w.all[d.kind] {
			return nil
		}
		picked[d.kind]++
		if !keep && !want[d.kind] && (!first || !w.linked) {
			return nil
		}
		o := opOf(d)
		if first && w.linked {
			link := w.link(o)
			w.linksBytes += link.size()
			if s.held += link.size(); w.linksBytes > linkBytes || s.held > heldBytes {
				s.held -= w.linksBytes
				w.linked, w.links = false, nil
			} else {
				w.links = append(w.links, link)
			}
		}
		if keep {
			w.bytes += o.size()
			if s.held += o.size(); w.bytes > keptBytes || s.held > heldBytes {
				s.held -= w.bytes
				keep, w.kept = false, nil
			} else {
				w.kept = append(w.kept, o)
			}
		}
		if !want[d.kind] {
			return nil
		}
		return fn(o)
	})
	if err != nil {
		return err
	}
	for k := range check {
		if !check[k] {
			continue
		}
		found := &w.r.found[k]
		if found.over && !bytes.Equal(digests[k].Sum(nil), found.digest.Sum(nil)) {
			return &ChangedError{Table: w.t.Target.Name, Kind: Kind(k)}
		}
		if matched[k] != found.count {
			return &ChangedError{Table: w.t.Target.Name, Kind: Kind(k), Rows: found.count - matched[k]}
		}
		if picked[k] != w.rows[k] {
			return selectionError("%d of the rows to %s in %s that were checked are none that were compared", w.rows[k]-min(w.rows[k], picked[k]), Kind(k), w.t.Target.Name)
		}
	}
	if w.merged, w.whole = true, keep; keep && w.links != nil {
		s.held -= w.linksBytes
		w.links = nil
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

// deferred are the columns of a row to insert or update that wait for the row they reference.
func (w *work) deferred(o *op) []int {
	var out []int
	for _, i := range w.lateIn {
		switch {
		case o.kind == Insert && w.t.column(i).pair.null(o.source[i]),
			o.kind == Update && !slices.Contains(o.changed, i),
			i == w.parent && o.kind == Insert && w.parentFirst(o):
			continue
		}
		out = append(out, i)
	}
	return out
}

// parentFirst is a row that references its own table's row before it in the key's order, which is there by then.
func (w *work) parentFirst(o *op) bool {
	key := w.t.column(w.t.keys[0])
	parent, _, ok := w.t.column(w.parent).key.source.convert(nil, o.source[w.parent])
	own, _, ownOK := key.key.source.convert(nil, o.source[w.t.keys[0]])
	return ok && ownOK && key.compareKeys(parent, own) <= 0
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

// leaves are the columns that the row leaves to their defaults.
func (w *work) leaves(o *op) []int {
	var out []int
	for i := range w.t.compared {
		if w.t.leaves(o.source, i) {
			out = append(out, i)
		}
	}
	return out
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
		wanted := w.byName(ops)
		st, columns := s.selectRows(w, ops, true)
		err := s.rows.ReadData(ctx, st, columns, func(row [][]byte) error {
			if wanted[w.rowKey(row)] == nil {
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
	per := len(ops)
	if s.script == nil && s.d.InsertBatch == 1 {
		per = 1
	}
	if err := s.run(ctx, w, Insert, ops, per, build); err != nil {
		return err
	}
	return s.confirm(ctx, w, Insert, ops, func(o *op, i int) ([]byte, bool) {
		if slices.Contains(w.deferred(o), i) {
			return nil, true
		}
		return o.source[i], !slices.Contains(left, i)
	})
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
		per := len(ops)
		if s.script == nil && s.d.InsertBatch == 1 {
			per = 1
		}
		err := s.run(ctx, w, Delete, ops, per, func(ops []*op) (engine.DataStatement, error) {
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

func keysOf(ops []*op, key func(o *op) [][]byte) [][][]byte {
	out := make([][][]byte, len(ops))
	for i, o := range ops {
		out[i] = key(o)
	}
	return out
}

// targetKey is the key of the target's row as a parameter takes it. A value goes back as it was read: a CHAR is matched
// with its padding, which Oracle compares, and a time of SQLite's as the text it was stored as. A boolean alone may be
// read in a form its column is not written in.
func (w *work) targetKey(o *op) [][]byte {
	out := make([][]byte, len(w.t.keys))
	for i, k := range w.t.keys {
		if out[i] = o.target[k]; w.t.column(k).Target.Type.Kind == engine.KindBool {
			out[i] = w.own[i].written(o.target[k])
		}
	}
	return out
}

// key is the key of the target's row, or of the row to insert, as a parameter takes it.
func (w *work) key(o *op) [][]byte {
	if o.target != nil {
		return w.targetKey(o)
	}
	return w.sourceKey(o)
}

func (w *work) sourceKey(o *op) [][]byte {
	out := make([][]byte, len(w.t.keys))
	for i, k := range w.t.keys {
		out[i] = w.t.column(k).pair.written(o.source[k])
	}
	return out
}

// rowKey is the target's row's key in the one form its kind has.
func (w *work) rowKey(row [][]byte) string {
	var out []byte
	for _, k := range w.t.keys {
		v, _, _ := w.t.column(k).key.target.convert(nil, row[k])
		out = append(binary.AppendUvarint(out, uint64(len(v))), v...)
	}
	return string(out)
}

// byName are the ops by the key of the row each writes, in the form rowKey gives it.
func (w *work) byName(ops []*op) map[string]*op {
	out := make(map[string]*op, len(ops))
	for _, o := range ops {
		out[w.nameOf(o)] = o
	}
	return out
}

func (w *work) nameOf(o *op) string {
	if o.target != nil {
		return w.rowKey(o.target)
	}
	var out []byte
	for _, k := range w.t.keys {
		v, _, _ := w.t.column(k).key.source.convert(nil, o.source[k])
		out = append(binary.AppendUvarint(out, uint64(len(v))), v...)
	}
	return string(out)
}

func (w *work) ambiguous() error {
	return fmt.Errorf("%s does not name one row of %s: its database takes two of the values for the same", strings.Join(w.t.KeyNames(), ", "), w.t.Target.Name)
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
	wanted := w.byName(ops)
	st, columns := s.selectRows(w, ops, true)
	var changed uint64
	err := s.rows.ReadData(ctx, st, columns, func(row [][]byte) error {
		key := w.rowKey(row)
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
	wanted := w.byName(ops)
	st, columns := s.selectRows(w, ops, false)
	var a, b []byte
	err := s.writer.ReadData(ctx, st, columns, func(row [][]byte) error {
		key := w.rowKey(row)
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
		if _, lost := wanted[w.nameOf(o)]; lost {
			return &RefusedError{Table: w.t.Target.Name, Kind: kind, Key: w.shown(o), Err: errors.New("it is not there once it is written, so a trigger stands in its way")}
		}
	}
	return nil
}

func quoted(c *engine.DataColumn, v []byte) string {
	if v == nil {
		return "NULL"
	}
	return strconv.Quote(cut(showText(c, v, 80), 80))
}

func spreads(fk engine.ForeignKey) bool {
	return fk.OnDelete == "cascade" || fk.OnDelete == "set null" || fk.OnDelete == "set default"
}

// reach counts the rows still there that deleting ops takes or changes through a foreign key.
func (s *syncer) reach(ctx context.Context, w *work, ops []*op, keys []engine.ForeignKey) error {
	if len(keys) == 0 {
		return nil
	}
	db, q := s.res.Plan.Target.database(), s.d.Quote
	type step struct {
		fk    engine.ForeignKey
		outer *step
		depth int
	}
	// where is the rows of the step's table, named c and its depth, that reference a row the one before it holds.
	var where func(at *step, st *statement) string
	where = func(at *step, st *statement) string {
		if at == nil {
			return st.whereOf(w, "c0", keysOf(ops, w.targetKey))
		}
		from := w.from
		if at.outer != nil {
			from = q(at.outer.fk.Schema, at.outer.fk.Table)
		}
		eq := make([]string, len(at.fk.Columns))
		for i, c := range at.fk.Columns {
			eq[i] = fmt.Sprintf("c%d.%s = c%d.%s", at.depth-1, q(at.fk.Referenced[i]), at.depth, q(c))
		}
		return fmt.Sprintf("EXISTS (SELECT 1 FROM %s c%d WHERE %s AND (%s))", from, at.depth-1, strings.Join(eq, " AND "), where(at.outer, st))
	}
	steps := make([]*step, len(keys))
	for i, fk := range keys {
		steps[i] = &step{fk: fk, depth: 1}
	}
	for len(steps) > 0 {
		at := steps[0]
		steps = steps[1:]
		st := &statement{d: s.d}
		count, err := st.done(fmt.Sprintf("SELECT COUNT(*) FROM %s c%d WHERE %s", q(at.fk.Schema, at.fk.Table), at.depth, where(at, st)))
		if err != nil {
			return err
		}
		var rows uint64
		err = s.writer.ReadData(ctx, count, []engine.DataColumn{{Type: engine.DataType{Kind: engine.KindNumber}}}, func(row [][]byte) error {
			_, err := fmt.Sscan(string(row[0]), &rows)
			return err
		})
		if err != nil {
			return fmt.Errorf("failed to count the rows of %s a delete reaches: %w", at.fk.Table, err)
		}
		if rows == 0 {
			continue
		}
		more := at.fk.OnDelete == "cascade" && at.depth == cascadeDepth
		s.found(Cascade{Schema: at.fk.Schema, Table: at.fk.Table, Constraint: at.fk.Name, Action: at.fk.OnDelete, Rows: rows, More: more})
		if at.fk.OnDelete != "cascade" || more {
			continue
		}
		next, err := db.Referencing(ctx, at.fk.Schema, at.fk.Table)
		if err != nil {
			return err
		}
		for _, fk := range next {
			if spreads(fk) {
				steps = append(steps, &step{fk: fk, outer: at, depth: at.depth + 1})
			}
		}
	}
	return nil
}

func (s *syncer) found(c Cascade) {
	for i := range s.cascades {
		at := &s.cascades[i]
		if at.Schema == c.Schema && at.Table == c.Table && at.Constraint == c.Constraint && at.Action == c.Action {
			at.Rows, at.More = at.Rows+c.Rows, at.More || c.More
			return
		}
	}
	s.cascades = append(s.cascades, c)
}

// uncovered are the rows reached that no one has agreed to.
func (s *syncer) uncovered(agreed []Cascade) []Cascade {
	return slices.DeleteFunc(slices.Clone(s.cascades), func(c Cascade) bool {
		return slices.ContainsFunc(agreed, func(a Cascade) bool { return a.covers(c) })
	})
}

// statement is one being written, its values parameters, or literals in a script.
type statement struct {
	d      engine.DataDialect
	script bool
	args   []any
	err    error
}

// given is what the target is given of a row's value at place i. It is an error where the target would keep another
// and say nothing, but for what a trigger may see to.
func (st *statement) given(w *work, o *op, i int) []byte {
	c := w.t.column(i)
	v := c.pair.written(o.source[i])
	switch {
	case v == nil && !c.Target.Nullable && len(w.t.Target.Triggers) == 0:
		st.err = errors.Join(st.err, fmt.Errorf("%s is NOT NULL, and would be NULL", c.Target.Name))
	case v != nil && c.Target.Refuse != nil:
		if err := c.Target.Refuse(v); err != nil {
			st.err = errors.Join(st.err, fmt.Errorf("%s cannot hold %s: %w", c.Target.Name, quoted(c.Target, v), err))
		}
	}
	return v
}

// list joins parts, in a script over as many lines as keep each short.
func (st *statement) list(parts []string, sep string) string {
	if !st.script {
		return strings.Join(parts, sep)
	}
	var b strings.Builder
	line := 0
	for i, part := range parts {
		if i > 0 {
			if b.WriteString(sep); line+len(part) > lineBytes {
				b.WriteByte('\n')
				line = 0
			}
		}
		b.WriteString(part)
		if at := strings.LastIndexByte(part, '\n'); at >= 0 {
			line = len(part) - at
		} else {
			line += len(part)
		}
	}
	return b.String()
}

// matched is a value a column is compared with.
func (st *statement) matched(c *engine.DataColumn, v []byte) string {
	if c.Match == nil {
		return st.value(c, v)
	}
	bare := *c
	bare.Write = nil
	return c.Match(st.value(&bare, v))
}

func (st *statement) value(c *engine.DataColumn, v []byte) string {
	if st.script {
		if v == nil {
			return "NULL"
		}
		literal, err := st.d.Literal(*c, v)
		st.err = errors.Join(st.err, err)
		return literal
	}
	switch {
	case v == nil && (c.Write != nil || st.d.InsertBatch > 1):
		// A parameter of no type is not every type's NULL.
		return "NULL"
	case v == nil:
		st.args = append(st.args, nil)
	case c.Arg != nil:
		arg, err := c.Arg(v)
		st.err = errors.Join(st.err, err)
		st.args = append(st.args, arg)
	case c.Type.Kind == engine.KindBytes:
		st.args = append(st.args, v)
	default:
		st.args = append(st.args, string(v))
	}
	return render(c.Write, st.d.Param(len(st.args)))
}

func (st *statement) where(w *work, keys [][][]byte) string { return st.whereOf(w, "", keys) }

// whereOf matches the rows of the keys, in the table or as alias names it.
func (st *statement) whereOf(w *work, alias string, keys [][][]byte) string {
	columns := make([]*engine.DataColumn, len(w.t.keys))
	names := make([]string, len(w.t.keys))
	for i, k := range w.t.keys {
		columns[i] = w.t.column(k).Target
		if names[i] = st.d.Quote(columns[i].Name); alias != "" {
			names[i] = alias + "." + names[i]
		}
	}
	if len(columns) == 1 {
		values := make([]string, len(keys))
		for i, key := range keys {
			values[i] = st.matched(columns[0], key[0])
		}
		if len(values) == 1 {
			return names[0] + " = " + values[0]
		}
		return names[0] + " IN (" + st.list(values, ", ") + ")"
	}
	rows := make([]string, len(keys))
	for i, key := range keys {
		eq := make([]string, len(key))
		for n, v := range key {
			eq[n] = names[n] + " = " + st.matched(columns[n], v)
		}
		rows[i] = strings.Join(eq, " AND ")
	}
	if len(rows) == 1 {
		return rows[0]
	}
	return "(" + st.list(rows, ") OR (") + ")"
}

func (st *statement) done(sql string) (engine.DataStatement, error) {
	return engine.DataStatement{SQL: sql, Args: st.args}, st.err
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

// shown is a row's key, a column and its value each.
func (w *work) shown(o *op) []string {
	out := make([]string, len(w.t.keys))
	for i, k := range w.t.keys {
		c := w.t.column(k)
		if o.target != nil {
			out[i] = c.Target.Name + " = " + cut(showText(c.Target, o.target[k], 80), 80)
		} else {
			out[i] = c.Target.Name + " = " + cut(showText(c.Source, o.source[k], 80), 80)
		}
	}
	return out
}

// numbered are the columns a sequence may number of a table that rows were inserted into.
func (w *work) numbered() []string {
	if !w.touched[Insert] {
		return nil
	}
	var columns []string
	for i := range w.t.compared {
		if c := w.t.column(i).Target; c.Type.Kind == engine.KindNumber && (c.Identity || w.t.isKey(i)) {
			columns = append(columns, c.Name)
		}
	}
	return columns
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
