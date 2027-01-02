package datacompare

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// looseBytes bounds the keys that are kept to look for those that changed, and apartBytes the rows of such keys that
	// wait for their other half.
	looseBytes = 128 << 20
	apartBytes = 64 << 20
	// askedKeys is how many keys one statement asks for, fewer where each is of several columns, and toldKeys how many
	// where it also says which of them each row is of.
	askedKeys = 500
	toldKeys  = 50
	// askedText is the longest text a key is asked for by. No engine's index holds a longer one.
	askedText = 4000
	// refusedAsks is how many statements the database may refuse before the rest of the keys are left as they are.
	refusedAsks = 20
)

// rekeyed are rows that each side has under a key the target's database takes for the other's: apple and APPLE, where a
// key does not tell their case. The target can hold one of them alone, so the two are one row, whose key changed. The
// target's collation alone decides it, since it is the target that is written: what the source's takes for one, the
// target may hold as two.
type rekeyed struct {
	// targets are the target's keys by the source's, and sources the source's by the target's, each as keyName has it.
	targets, sources map[string]string
}

// keyName is a key in the one form its kinds have.
func (t *Table) keyName(source bool, row [][]byte) string {
	var out []byte
	for _, k := range t.keys {
		conv := &t.column(k).key.target
		if source {
			conv = &t.column(k).key.source
		}
		v, _, _ := conv.convert(nil, row[k])
		out = append(binary.AppendUvarint(out, uint64(len(v))), v...)
	}
	return string(out)
}

// loose are the keys one side alone has, kept while a pair is merged.
type loose struct {
	t       *Table
	inserts []looseKey
	// deletes are the names of the target's keys, near the forms that loosely gives them, and far is that one of them has
	// none.
	deletes, near map[string]bool
	far           bool
	bytes         int
	over          bool
}

// looseKey is a key that the source alone has.
type looseKey struct {
	values     [][]byte
	name, near string
	far        bool
}

// likely are the inserts that the target could take for one of its own.
func (l *loose) likely() []looseKey {
	if l.far {
		return l.inserts
	}
	return slices.DeleteFunc(l.inserts, func(k looseKey) bool { return !k.far && !l.near[k.near] })
}

// folds are the letters that a collation of some language takes for another: v for w in Swedish, i for y in Lithuanian,
// and i for j and u for v in MySQL's Roman one.
var folds = strings.NewReplacer("w", "v", "u", "v", "y", "i", "j", "i")

// loosely is a key without what collations pass over, so that two keys any of them takes for one have one form: case,
// spaces, signs, and the zeros of a number. far is a key with a character past ASCII, of which only the database can
// tell.
func (t *Table) loosely(source bool, row [][]byte) (near string, far bool) {
	var out []byte
	for _, k := range t.keys {
		c := t.column(k)
		conv := &c.key.target
		if source {
			conv = &c.key.source
		}
		v, _, _ := conv.convert(nil, row[k])
		if kind := c.Target.Type.Kind; kind != engine.KindText && kind != engine.KindOwn {
			out = append(append(out, v...), 0)
			continue
		}
		kept := make([]byte, 0, len(v))
		for _, b := range v {
			switch {
			case b >= utf8.RuneSelf:
				return "", true
			case 'A' <= b && b <= 'Z':
				kept = append(kept, b+'a'-'A')
			case 'a' <= b && b <= 'z', '1' <= b && b <= '9':
				kept = append(kept, b)
			}
		}
		out = append(append(out, folds.Replace(string(kept))...), 0)
	}
	return string(out), false
}

// looseKeys is nil for a pair whose key the target's database can't take for another.
func (t *Table) looseKeys() *loose {
	if t.whole || t.Exported != nil || !slices.ContainsFunc(t.keys, func(k int) bool {
		kind := t.column(k).Target.Type.Kind
		return kind == engine.KindText || kind == engine.KindOwn
	}) {
		return nil
	}
	return &loose{t: t, deletes: map[string]bool{}, near: map[string]bool{}}
}

func (l *loose) see(d *diff) {
	if l == nil || l.over || d.kind == Update {
		return
	}
	if d.kind == Delete {
		name := l.t.keyName(false, d.target)
		near, far := l.t.loosely(false, d.target)
		l.deletes[name], l.near[near], l.far = true, true, l.far || far
		l.bytes += len(name) + len(near) + 128
	} else if values, ok := l.t.asked(d.source); ok {
		key := looseKey{values: values, name: l.t.keyName(true, d.source)}
		key.near, key.far = l.t.loosely(true, d.source)
		l.inserts = append(l.inserts, key)
		l.bytes += len(key.name) + len(key.near) + 96
		for _, v := range values {
			l.bytes += len(v) + 24
		}
	}
	if l.bytes > looseBytes {
		l.over, l.inserts, l.deletes, l.near = true, nil, nil, nil
	}
}

// asked is a source's key as the target is asked for it, and false for one that the target can't hold.
func (t *Table) asked(row [][]byte) ([][]byte, bool) {
	key := make([][]byte, len(t.keys))
	for i, k := range t.keys {
		c := t.column(k)
		v := bytes.Clone(c.pair.written(row[k]))
		if v == nil || len(v) > askedText || c.Target.Type.Kind != engine.KindBytes && (bytes.IndexByte(v, 0) >= 0 || !utf8.Valid(v)) {
			return nil, false
		}
		if c.Target.Refuse != nil && c.Target.Refuse(v) != nil {
			return nil, false
		}
		if c.Target.Arg != nil {
			if _, err := c.Target.Arg(v); err != nil {
				return nil, false
			}
		}
		key[i] = v
	}
	return key, true
}

// rekeyed asks the target which of the rows that it alone has are named by a key that the source alone has. It is nil
// where none are, or where the target does not say.
func (t *Table) rekeyed(ctx context.Context, p *Plan, l *loose) *rekeyed {
	if l == nil || len(l.inserts) == 0 || len(l.deletes) == 0 {
		return nil
	}
	a := &asker{t: t, p: p, d: p.Target.database().DataDialect(), inserts: l.likely(), deletes: l.deletes, found: map[int][]string{}}
	defer a.close()
	size := askedKeys
	if len(t.keys) > 1 {
		size = lockRows
	}
	size = max(1, min(size, a.d.MaxParams/len(t.keys)))
	for from := 0; from < len(a.inserts) && a.refused < refusedAsks; from += size {
		a.ask(ctx, from, min(from+size, len(a.inserts)), false)
		if ctx.Err() != nil {
			return nil
		}
	}
	// A row that two keys name, or a key that names two rows, is no change of one.
	named := map[string]int{}
	for _, targets := range a.found {
		for _, target := range targets {
			named[target]++
		}
	}
	out := &rekeyed{targets: map[string]string{}, sources: map[string]string{}}
	for i, targets := range a.found {
		if len(targets) != 1 || named[targets[0]] != 1 || !l.deletes[targets[0]] {
			continue
		}
		source := a.inserts[i].name
		if source != targets[0] && t.movable(source, targets[0]) {
			out.targets[source], out.sources[targets[0]] = targets[0], source
		}
	}
	if len(out.targets) == 0 || t.carried(ctx, p) {
		return nil
	}
	return out
}

// movable reports two keys that differ only in columns an update may set.
func (t *Table) movable(source, target string) bool {
	next := func(name string) (string, string) {
		size, n := binary.Uvarint([]byte(name))
		return name[n : n+int(size)], name[n+int(size):]
	}
	for _, k := range t.keys {
		var a, b string
		a, source = next(source)
		b, target = next(target)
		if a != b && t.column(k).Target.Fixed != "" {
			return false
		}
	}
	return true
}

// carried reports a foreign key that would write a changed key's rows in another table: none of those was selected.
func (t *Table) carried(ctx context.Context, p *Plan) bool {
	keys, err := p.Target.database().Referencing(ctx, t.Target.Schema, t.Target.Name)
	if err != nil {
		return true
	}
	for _, fk := range keys {
		r, err := p.Target.DB.Relation(ctx, fk.Schema, fk.Table)
		if err != nil {
			return true
		}
		for _, c := range r.GetConstraints() {
			if c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY || !slices.Equal(c.GetColumns(), fk.Columns) {
				continue
			}
			switch strings.ToLower(c.GetOnUpdate()) {
			case "", "no action", "restrict":
			default:
				return true
			}
		}
	}
	return false
}

// asker asks the target for its rows of keys, on a connection of its own: a statement the database refuses would end
// the compare's transaction.
type asker struct {
	t       *Table
	p       *Plan
	d       engine.DataDialect
	inserts []looseKey
	deletes map[string]bool
	reader  engine.DataReader
	// found are the names of the target's keys that each of the inserts names.
	found   map[int][]string
	refused int
}

func (a *asker) close() {
	if a.reader != nil {
		a.reader.Close()
		a.reader = nil
	}
}

// ask looks for the inserts of a range, and again in parts where the database refuses a value among them. Where the
// target alone has one of the rows, or told, it says which insert each row is of.
func (a *asker) ask(ctx context.Context, from, to int, told bool) {
	if a.reader == nil {
		var err error
		if a.reader, err = a.p.Target.DB.DataReader(ctx, false); err != nil {
			a.refused = refusedAsks
			return
		}
	}
	st, columns := a.statement(from, to, told)
	hit := false
	found := map[int][]string{}
	err := a.reader.ReadData(ctx, st, columns, func(values [][]byte) error {
		of := from
		if told {
			at, err := strconv.Atoi(string(values[0]))
			if err != nil {
				return err
			}
			of, values = from+at, values[1:]
		}
		row := make([][]byte, len(a.t.compared))
		for i, k := range a.t.keys {
			row[k] = values[i]
		}
		name := a.t.keyName(false, row)
		hit = hit || a.deletes[name]
		found[of] = append(found[of], name)
		return nil
	})
	switch {
	case ctx.Err() != nil:
	case err != nil:
		a.close()
		if a.refused++; to-from > 1 && a.refused < refusedAsks {
			half := from + (to-from)/2
			a.ask(ctx, from, half, told)
			a.ask(ctx, half, to, told)
		}
	case told || to-from == 1:
		for of, names := range found {
			a.found[of] = names
		}
	case hit:
		for ; from < to && a.refused < refusedAsks && ctx.Err() == nil; from += toldKeys {
			a.ask(ctx, from, min(from+toldKeys, to), true)
		}
	}
}

func (a *asker) statement(from, to int, told bool) (engine.DataStatement, []engine.DataColumn) {
	st := &statement{d: a.d}
	columns := make([]engine.DataColumn, len(a.t.keys))
	selected, names := make([]string, len(columns)), make([]string, len(columns))
	for i, k := range a.t.keys {
		columns[i] = *a.t.column(k).Target
		names[i] = a.d.Quote(columns[i].Name)
		selected[i] = render(columns[i].Read, names[i])
	}
	equal := func(i int, v []byte) string {
		c := columns[i]
		if c.Seek != nil {
			c.Match = c.Seek
		}
		return st.matched(&c, v)
	}
	read := func(at, where string) string {
		return "SELECT " + at + strings.Join(selected, ", ") + " FROM " + a.p.Target.from(a.t.Target) + " WHERE " + where
	}
	where := make([]string, to-from)
	for n := range where {
		key := a.inserts[from+n].values
		if len(key) == 1 && !told {
			where[n] = equal(0, key[0])
			continue
		}
		parts := make([]string, len(key))
		for i, v := range key {
			parts[i] = names[i] + " = " + equal(i, v)
		}
		where[n] = strings.Join(parts, " AND ")
		if told {
			where[n] = read(strconv.Itoa(n)+", ", where[n])
		}
	}
	var sql string
	switch {
	case told:
		columns = append([]engine.DataColumn{{Type: engine.DataType{Kind: engine.KindNumber}}}, columns...)
		sql = strings.Join(where, " UNION ALL ")
	case len(names) == 1:
		sql = read("", names[0]+" IN ("+strings.Join(where, ", ")+")")
	default:
		sql = read("", "("+strings.Join(where, ") OR (")+")")
	}
	return engine.DataStatement{SQL: sql, Args: st.args}, columns
}

// apart is half of a row whose key changed, until the other comes.
type apart struct {
	*op
	number uint64
	// plain is a row whose halves are left apart, for want of room to keep the first.
	plain bool
}

// mergeKeys is merge, where the two halves of a row whose key changed come as one difference, in the place of the later.
func (t *Table) mergeKeys(ctx context.Context, p *Plan, of *rekeyed, source, target engine.DataReader, progress func(source, target uint64), aside *asides, on func(d *diff) error) (merged, error) {
	if of == nil {
		return t.merge(ctx, p, source, target, progress, aside, on)
	}
	held, size := map[string]*apart{}, 0
	var a, b []byte
	m, err := t.merge(ctx, p, source, target, progress, aside, func(d *diff) error {
		name, ok := "", false
		switch d.kind {
		case Insert:
			name = t.keyName(true, d.source)
			_, ok = of.targets[name]
		case Delete:
			name, ok = of.sources[t.keyName(false, d.target)]
		}
		if !ok {
			return on(d)
		}
		other := held[name]
		if other == nil {
			half := &apart{op: opOf(d), number: d.number}
			if size += half.size(); size > apartBytes {
				size -= half.size()
				half = &apart{plain: true}
			}
			if held[name] = half; half.plain {
				return on(d)
			}
			return nil
		}
		if other.plain || other.kind == d.kind {
			return on(d)
		}
		delete(held, name)
		size -= other.size()
		both := &diff{kind: Update, source: d.source, number: d.number, target: other.target, rekeyed: true}
		if d.kind == Delete {
			both.source, both.number, both.target = other.source, other.number, d.target
		}
		for i := range t.compared {
			same, _ := t.column(i).pair.same(both.source[i], both.target[i], &a, &b)
			if !same && t.byExcel(i, both.source[i], both.target[i]) {
				both.source[i], same = asWritten(t.column(i).Target, both.target[i]), true
			}
			if !same && (t.isKey(i) || !t.column(i).alike(t.rules[i], both.source[i], both.target[i], &a, &b)) {
				both.changed = append(both.changed, i)
			}
		}
		return on(both)
	})
	if err != nil {
		return m, err
	}
	// The rows changed since the keys were asked for.
	var left []*apart
	for _, half := range held {
		if !half.plain {
			left = append(left, half)
		}
	}
	slices.SortFunc(left, func(x, y *apart) int {
		return cmp.Or(cmp.Compare(x.kind, y.kind), cmp.Compare(t.nameOf(x.op), t.nameOf(y.op)))
	})
	for _, half := range left {
		if err := on(&diff{kind: half.kind, source: half.source, target: half.target, number: half.number}); err != nil {
			return m, err
		}
	}
	return m, nil
}

// nameOf is the key of the target's row, or of the row to insert.
func (t *Table) nameOf(o *op) string {
	if o.target != nil {
		return t.keyName(false, o.target)
	}
	return t.keyName(true, o.source)
}
