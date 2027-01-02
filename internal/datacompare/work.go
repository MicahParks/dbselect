package datacompare

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// keptBytes is how much of a table's work is kept for its next step: past it, the step reads the table again.
	keptBytes = 8 << 20
	// linkBytes is how much is kept, past keptBytes, of the keys and the links of a table that references itself or
	// waits for another: its second step needs no more, and need not read the table as its first one left it.
	linkBytes = 64 << 20
	// heldBytes bounds what the tables of a sync keep between them.
	heldBytes = 128 << 20
)

// op is a difference to write, its values its own.
type op struct {
	kind           Kind
	source, target [][]byte
	changed        []int
	rekeyed        bool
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
	return &op{kind: d.kind, source: own(d.source), target: own(d.target), changed: slices.Clone(d.changed), rekeyed: d.rekeyed}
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

// link is the op with its key, its late columns, and the columns every update sets, and no more.
func (w *work) link(o *op) *op {
	out := &op{kind: o.kind, changed: o.changed, rekeyed: o.rekeyed}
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
	_, err := w.t.mergeKeys(ctx, s.res.Plan, w.r.rekeyed, s.source, s.target, nil, nil, func(d *diff) error {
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

// byName are the ops by the key of the row each writes, in the form keyName gives it.
func byName(ops []*op, name func(o *op) string) map[string]*op {
	out := make(map[string]*op, len(ops))
	for _, o := range ops {
		out[name(o)] = o
	}
	return out
}

// keptAs is the key a row has once it is written.
func (w *work) keptAs(o *op) string {
	if o.rekeyed {
		return w.t.keyName(true, o.source)
	}
	return w.t.nameOf(o)
}

func (w *work) ambiguous() error {
	return fmt.Errorf("%s does not name one row of %s: its database takes two of the values for the same", strings.Join(w.t.KeyNames(), ", "), w.t.Target.Name)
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
